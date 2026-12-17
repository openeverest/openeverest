// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import type {
  SelfAccessReviewAnswer,
  SelfAccessReviewItem,
} from 'api/self-access-reviews';
import type {
  OperationReviewRequest,
  SelfAccessReviewClientOptions,
  SelfAccessReviewResult,
} from './self-access-reviews.types';
import {
  isSelfAccessReviewAnswerError,
  parseSelfAccessReviewResponse,
  stableSelfAccessReviewKey,
} from './self-access-reviews.contract';
import {
  SelfAccessReviewAnswerError,
  SelfAccessReviewContractError,
  SelfAccessReviewSessionError,
} from './self-access-reviews.errors';
import {
  sendSelfAccessReviewWithRetry,
  waitForSelfAccessReview,
} from './self-access-reviews.transport';

const DEFAULT_MAX_ITEMS = 256;
const DEFAULT_MAX_EXPANDS = 4;
const DEFAULT_REQUEST_TIMEOUT_MS = 15_000;

interface QueuedReview {
  item: SelfAccessReviewItem;
  waiters: {
    resolve: (result: SelfAccessReviewResult) => void;
    reject: (error: unknown) => void;
  }[];
}

// Collects the questions asked in one task into review requests. Each request
// is answered on its own and carries its own revision (spec 013 §4.10), so
// requests never wait for each other and nothing here tracks revisions:
// TanStack Query keeps the answers and the revalidation decides when to ask
// again.
export class SelfAccessReviewClient {
  private readonly transport: SelfAccessReviewClientOptions['transport'];
  private readonly getSessionGeneration: SelfAccessReviewClientOptions['getSessionGeneration'];
  private readonly trackRevision: SelfAccessReviewClientOptions['trackRevision'];
  private readonly maxItems: number;
  private readonly maxExpands: number;
  private readonly requestTimeoutMs: number;
  private readonly wait: (milliseconds: number) => Promise<void>;
  private queue = new Map<string, QueuedReview>();
  private queueSession: number | undefined;
  private flushScheduled = false;
  private id = 0;

  constructor(options: SelfAccessReviewClientOptions) {
    this.transport = options.transport;
    this.getSessionGeneration = options.getSessionGeneration;
    this.trackRevision = options.trackRevision;
    this.maxItems = options.maxItems ?? DEFAULT_MAX_ITEMS;
    this.maxExpands = options.maxExpands ?? DEFAULT_MAX_EXPANDS;
    this.requestTimeoutMs =
      options.requestTimeoutMs ?? DEFAULT_REQUEST_TIMEOUT_MS;
    this.wait = options.wait ?? waitForSelfAccessReview;
  }

  review = (
    request: OperationReviewRequest,
    session: number = this.getSessionGeneration()
  ): Promise<SelfAccessReviewResult> => {
    if (session !== this.getSessionGeneration()) {
      return Promise.reject(new SelfAccessReviewSessionError());
    }
    if (this.queueSession !== session) {
      this.rejectQueue(new SelfAccessReviewSessionError());
      this.queueSession = session;
    }
    return new Promise((resolve, reject) => {
      const key = stableSelfAccessReviewKey(request);
      const queued: QueuedReview = this.queue.get(key) ?? {
        item: {
          id: `review-${++this.id}`,
          operation: request.operation,
          params: request.params,
          expand: request.expand,
        },
        waiters: [],
      };
      queued.waiters.push({ resolve, reject });
      this.queue.set(key, queued);
      this.scheduleFlush();
    });
  };

  private scheduleFlush = () => {
    if (this.flushScheduled) {
      return;
    }
    this.flushScheduled = true;
    queueMicrotask(this.flush);
  };

  private flush = () => {
    this.flushScheduled = false;
    const session = this.queueSession;
    const queued = Array.from(this.queue.values());
    this.queue = new Map();
    if (queued.length === 0 || session === undefined) {
      return;
    }
    if (session !== this.getSessionGeneration()) {
      rejectAll(queued, new SelfAccessReviewSessionError());
      return;
    }
    this.partition(queued).forEach((chunk) => {
      void this.send(chunk, session);
    });
  };

  private partition = (queued: QueuedReview[]) => {
    const chunks: QueuedReview[][] = [];
    let chunk: QueuedReview[] = [];
    let expands = 0;
    for (const review of queued) {
      const itemExpands = review.item.expand === undefined ? 0 : 1;
      if (
        chunk.length > 0 &&
        (chunk.length >= this.maxItems ||
          expands + itemExpands > this.maxExpands)
      ) {
        chunks.push(chunk);
        chunk = [];
        expands = 0;
      }
      chunk.push(review);
      expands += itemExpands;
    }
    if (chunk.length > 0) {
      chunks.push(chunk);
    }
    return chunks;
  };

  private send = async (chunk: QueuedReview[], session: number) => {
    const publishRevision = this.trackRevision?.();
    try {
      const rawResponse = await sendSelfAccessReviewWithRetry(
        this.transport,
        this.wait,
        { items: chunk.map(({ item }) => item) },
        new AbortController().signal,
        this.requestTimeoutMs
      );
      // The one session fence: an answer, and the revision it carries,
      // belong to the subject that asked.
      if (session !== this.getSessionGeneration()) {
        throw new SelfAccessReviewSessionError();
      }
      const expected = new Set(chunk.map(({ item }) => item.id));
      const response = parseSelfAccessReviewResponse(rawResponse, expected);
      if (expected.size > 0) {
        throw new SelfAccessReviewContractError(
          `Missing access review answer for ${Array.from(expected).join(', ')}`
        );
      }
      publishRevision?.(response.revision);
      const answers = new Map<string, SelfAccessReviewAnswer>(
        response.items.map((answer) => [answer.id, answer])
      );
      chunk.forEach(({ item, waiters }) => {
        const answer = answers.get(item.id);
        waiters.forEach(({ resolve, reject }) => {
          if (answer === undefined) {
            reject(
              new SelfAccessReviewContractError(
                `Missing access review answer for "${item.id}"`
              )
            );
          } else if (isSelfAccessReviewAnswerError(answer)) {
            reject(new SelfAccessReviewAnswerError(answer));
          } else {
            resolve({ answer, revision: response.revision });
          }
        });
      });
    } catch (error) {
      rejectAll(chunk, error);
    }
  };

  private rejectQueue = (error: Error) => {
    rejectAll(Array.from(this.queue.values()), error);
    this.queue = new Map();
  };
}

const rejectAll = (queued: QueuedReview[], error: unknown) => {
  queued.forEach(({ waiters }) =>
    waiters.forEach(({ reject }) => reject(error))
  );
};

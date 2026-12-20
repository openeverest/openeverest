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
  OperationReviewRequest,
  SelfAccessReviewItem,
} from 'api/self-access-reviews';
import type {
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
import { readSelfAccessReviewClock } from './self-access-review-clock';
import {
  sendSelfAccessReviewWithRetry,
  waitForSelfAccessReview,
} from './self-access-reviews.transport';

const DEFAULT_MAX_ITEMS = 256;
const DEFAULT_REQUEST_TIMEOUT_MS = 15_000;

interface ReviewWaiter {
  askedAt: number;
  signal?: AbortSignal;
  settle: (error: unknown, result?: SelfAccessReviewResult) => void;
  settled: boolean;
}

interface QueuedReview {
  item: SelfAccessReviewItem;
  waiters: ReviewWaiter[];
  controller?: AbortController;
}

// Collects the questions asked in one task into review requests. Each request
// is answered on its own and carries its own revision (spec 013 §4.10), so
// requests never wait for each other and nothing here tracks revisions:
// TanStack Query keeps the answers and the coordinator decides when to ask
// again.
export class SelfAccessReviewClient {
  private readonly transport: SelfAccessReviewClientOptions['transport'];
  private readonly getSessionGeneration: SelfAccessReviewClientOptions['getSessionGeneration'];
  private readonly trackRevision: SelfAccessReviewClientOptions['trackRevision'];
  private readonly getRevision: SelfAccessReviewClientOptions['getRevision'];
  private readonly maxItems: number;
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
    this.getRevision = options.getRevision;
    this.maxItems = options.maxItems ?? DEFAULT_MAX_ITEMS;
    this.requestTimeoutMs =
      options.requestTimeoutMs ?? DEFAULT_REQUEST_TIMEOUT_MS;
    this.wait = options.wait ?? waitForSelfAccessReview;
  }

  review = (
    request: OperationReviewRequest,
    session: number = this.getSessionGeneration(),
    askedAt = readSelfAccessReviewClock(),
    signal?: AbortSignal
  ): Promise<SelfAccessReviewResult> => {
    if (session !== this.getSessionGeneration()) {
      return Promise.reject(new SelfAccessReviewSessionError());
    }
    if (signal?.aborted) {
      return Promise.reject(signal.reason);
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
        },
        waiters: [],
      };
      const waiter: ReviewWaiter = {
        askedAt,
        signal,
        settled: false,
        settle: (error, result) => {
          if (waiter.settled) {
            return;
          }
          waiter.settled = true;
          if (error !== undefined) {
            reject(error);
            return;
          }
          if (result === undefined) {
            reject(new SelfAccessReviewContractError('Missing review result'));
            return;
          }
          resolve(result);
        },
      };
      const handleAbort = () => {
        waiter.settle(signal?.reason);
        if (queued.waiters.every(({ settled }) => settled)) {
          queued.controller?.abort(signal?.reason);
        }
      };
      signal?.addEventListener('abort', handleAbort, { once: true });
      queued.waiters.push(waiter);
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
    const queued = Array.from(this.queue.values()).filter(({ waiters }) =>
      waiters.some(({ settled }) => !settled)
    );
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
    for (let index = 0; index < queued.length; index += this.maxItems) {
      chunks.push(queued.slice(index, index + this.maxItems));
    }
    return chunks;
  };

  private send = async (chunk: QueuedReview[], session: number) => {
    const publishRevision = this.trackRevision?.();
    const askedRevision = this.getRevision?.();
    const controller = new AbortController();
    chunk.forEach((review) => {
      review.controller = controller;
      review.waiters.forEach((waiter) => {
        waiter.signal?.addEventListener(
          'abort',
          () => {
            waiter.settle(waiter.signal?.reason);
            if (
              chunk.every(({ waiters }) =>
                waiters.every(({ settled }) => settled)
              )
            ) {
              controller.abort(waiter.signal?.reason);
            }
          },
          { once: true }
        );
      });
    });
    try {
      const rawResponse = await sendSelfAccessReviewWithRetry(
        this.transport,
        this.wait,
        { items: chunk.map(({ item }) => item) },
        controller.signal,
        this.requestTimeoutMs
      );
      if (session !== this.getSessionGeneration()) {
        throw new SelfAccessReviewSessionError();
      }
      const { revision, answers } = parseSelfAccessReviewResponse(
        rawResponse,
        chunk.map(({ item }) => item.id)
      );
      publishRevision?.(revision);
      chunk.forEach(({ item, waiters }) => {
        const answer = answers.get(item.id);
        waiters.forEach((waiter) => {
          if (answer === undefined || answer instanceof Error) {
            waiter.settle(
              answer ??
                new SelfAccessReviewContractError(
                  `Missing access review answer for "${item.id}"`
                )
            );
          } else if (isSelfAccessReviewAnswerError(answer)) {
            waiter.settle(
              new SelfAccessReviewAnswerError(answer, revision ?? askedRevision)
            );
          } else {
            waiter.settle(undefined, {
              answer,
              revision,
              askedAt: waiter.askedAt,
            });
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
    waiters.forEach((waiter) => waiter.settle(error))
  );
};

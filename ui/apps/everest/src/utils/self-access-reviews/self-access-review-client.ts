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
  SelfAccessReviewRequest,
  SelfAccessReviewResponse,
} from 'api/self-access-reviews';
import type { AuthorizationRevisionSnapshot } from 'api/authorization-revision-source';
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
  SelfAccessReviewConvergenceError,
  SelfAccessReviewContractError,
  SelfAccessReviewSessionError,
} from './self-access-reviews.errors';
import {
  sendSelfAccessReviewWithRetry,
  waitForSelfAccessReview,
  waitForSelfAccessReviewRetry,
} from './self-access-reviews.transport';

const DEFAULT_MAX_ITEMS = 256;
const DEFAULT_MAX_EXPANDS = 4;
const RECHECK_BACKOFF_MAX_MS = 30_000;
const RECHECK_BACKOFF_MS = 1_000;
const DEFAULT_MAX_RECHECKS = 5;
const DEFAULT_REQUEST_TIMEOUT_MS = 15_000;

interface PendingReview {
  request: OperationReviewRequest;
  resolve: (result: SelfAccessReviewResult) => void;
  reject: (error: unknown) => void;
  promise: Promise<SelfAccessReviewResult>;
}

interface QueuedReview extends PendingReview {
  key: string;
  item: SelfAccessReviewItem;
}

interface SentReviewBatch {
  batch: QueuedReview[];
  response: SelfAccessReviewResponse;
  answers: Map<string, SelfAccessReviewAnswer>;
}

interface StableReviewResults {
  results: SentReviewBatch[];
  lifecycleVersion: number;
  revision?: string;
}

export class SelfAccessReviewClient {
  private readonly transport: SelfAccessReviewClientOptions['transport'];
  private readonly getSessionGeneration: SelfAccessReviewClientOptions['getSessionGeneration'];
  private readonly publishAuthorizationRevision: SelfAccessReviewClientOptions['publishAuthorizationRevision'];
  private readonly maxItems: number;
  private readonly maxExpands: number;
  private readonly maxRechecks: number;
  private readonly requestTimeoutMs: number;
  private readonly wait: (milliseconds: number) => Promise<void>;
  private readonly queued = new Map<string, PendingReview>();
  private readonly inFlight = new Map<
    string,
    Promise<SelfAccessReviewResult>
  >();
  private readonly active = new Map<AbortController, QueuedReview[]>();
  private readonly sessionSubscribers = new Set<() => void>();
  private readonly revisionSubscribers = new Set<() => void>();
  private drainScheduled = false;
  private draining = false;
  private id = 0;
  private authorizationRevisionSnapshot: AuthorizationRevisionSnapshot = {
    version: 0,
    kind: 'unknown',
  };
  private authorizationRevisionVersion: number | undefined;
  private sessionGeneration: number | undefined;
  private sessionVersion = 0;
  private revisionVersion = 0;
  private lifecycleVersion = 0;
  private dirty = false;

  constructor(options: SelfAccessReviewClientOptions) {
    this.transport = options.transport;
    this.getSessionGeneration = options.getSessionGeneration;
    this.publishAuthorizationRevision = options.publishAuthorizationRevision;
    this.maxItems = options.maxItems ?? DEFAULT_MAX_ITEMS;
    this.maxExpands = options.maxExpands ?? DEFAULT_MAX_EXPANDS;
    this.maxRechecks = options.maxRechecks ?? DEFAULT_MAX_RECHECKS;
    this.requestTimeoutMs =
      options.requestTimeoutMs ?? DEFAULT_REQUEST_TIMEOUT_MS;
    this.wait = options.wait ?? waitForSelfAccessReview;
  }

  getSessionVersion = () => this.sessionVersion;

  getRevisionVersion = () => this.revisionVersion;

  subscribeSession = (callback: () => void) => {
    this.sessionSubscribers.add(callback);
    return () => {
      this.sessionSubscribers.delete(callback);
    };
  };

  subscribeRevision = (callback: () => void) => {
    this.revisionSubscribers.add(callback);
    return () => {
      this.revisionSubscribers.delete(callback);
    };
  };

  observeAuthorizationRevision = (snapshot: AuthorizationRevisionSnapshot) => {
    if (snapshot.version === this.authorizationRevisionVersion) {
      return;
    }
    const isFirstObservation = this.authorizationRevisionVersion === undefined;
    this.authorizationRevisionVersion = snapshot.version;
    this.authorizationRevisionSnapshot = snapshot;
    if (
      isFirstObservation &&
      snapshot.kind === 'unknown' &&
      snapshot.revision === undefined
    ) {
      return;
    }
    this.markRevisionDirty();
  };

  observeSessionGeneration = (sessionGeneration: number) => {
    this.syncSession(sessionGeneration);
  };

  reviewResult = (request: OperationReviewRequest) => {
    this.syncSession();
    const key = stableSelfAccessReviewKey(request);
    const queued = this.queued.get(key);
    if (queued) {
      return queued.promise;
    }
    const inFlight = this.inFlight.get(key);
    if (inFlight) {
      return inFlight;
    }

    let resolve: PendingReview['resolve'] = () => {};
    let reject: PendingReview['reject'] = () => {};
    const promise = new Promise<SelfAccessReviewResult>(
      (resolvePromise, rejectPromise) => {
        resolve = resolvePromise;
        reject = rejectPromise;
      }
    );
    this.queued.set(key, { request, resolve, reject, promise });
    this.scheduleDrain();
    return promise;
  };

  review = (request: OperationReviewRequest) =>
    this.reviewResult(request).then(({ answer }) => answer);

  invalidate = () => {
    this.invalidateWork(new SelfAccessReviewSessionError());
    this.authorizationRevisionSnapshot = { version: 0, kind: 'unknown' };
    this.authorizationRevisionVersion = undefined;
    this.dirty = false;
    this.sessionGeneration = this.getSessionGeneration();
    this.lifecycleVersion++;
    this.sessionVersion++;
    this.revisionVersion++;
    this.sessionSubscribers.forEach((subscriber) => subscriber());
    this.revisionSubscribers.forEach((subscriber) => subscriber());
  };

  invalidateRevision = () => {
    this.markRevisionDirty();
  };

  private invalidateWork = (error: Error) => {
    this.rejectQueued(error);
    this.abortActive(error);
    this.inFlight.clear();
  };

  private syncSession = (sessionGeneration = this.getSessionGeneration()) => {
    if (this.sessionGeneration === undefined) {
      this.sessionGeneration = sessionGeneration;
      return;
    }
    if (this.sessionGeneration !== sessionGeneration) {
      this.invalidate();
    }
  };

  private scheduleDrain = () => {
    if (this.drainScheduled || this.draining) {
      return;
    }
    this.drainScheduled = true;
    queueMicrotask(() => {
      this.drainScheduled = false;
      void this.drain();
    });
  };

  private drain = async () => {
    if (this.draining || this.queued.size === 0) {
      return;
    }
    this.draining = true;
    const sessionVersion = this.sessionVersion;
    this.dirty = false;
    const queue = Array.from(this.queued, ([key, pending]) => ({
      ...pending,
      key,
      item: {
        id: `review-${++this.id}`,
        operation: pending.request.operation,
        params: pending.request.params,
        expand: pending.request.expand,
      },
    }));
    this.queued.clear();
    queue.forEach(({ key, promise }) => this.inFlight.set(key, promise));

    try {
      const batches = this.partition(queue);
      for (;;) {
        const stableResults = await this.sendLogicalBatch(
          batches,
          sessionVersion
        );
        this.syncSession();
        if (sessionVersion !== this.sessionVersion) {
          throw new SelfAccessReviewSessionError();
        }
        if (stableResults.lifecycleVersion === this.lifecycleVersion) {
          this.syncSession();
          if (sessionVersion !== this.sessionVersion) {
            throw new SelfAccessReviewSessionError();
          }
          this.publishRevision(stableResults.revision);
          this.applyResults(stableResults.results);
          break;
        }
      }
    } catch (error) {
      queue.forEach(({ reject }) => reject(error));
    } finally {
      queue.forEach(({ key, promise }) => {
        if (this.inFlight.get(key) === promise) {
          this.inFlight.delete(key);
        }
      });
      this.draining = false;
      if (this.queued.size > 0) {
        this.scheduleDrain();
      }
    }
  };

  private partition = (queue: QueuedReview[]) => {
    const batches: QueuedReview[][] = [];
    let batch: QueuedReview[] = [];
    let expands = 0;
    for (const item of queue) {
      const itemExpand = item.request.expand === undefined ? 0 : 1;
      if (
        batch.length > 0 &&
        (batch.length >= this.maxItems ||
          expands + itemExpand > this.maxExpands)
      ) {
        batches.push(batch);
        batch = [];
        expands = 0;
      }
      batch.push(item);
      expands += itemExpand;
    }
    if (batch.length > 0) {
      batches.push(batch);
    }
    return batches;
  };

  private sendLogicalBatch = async (
    batches: QueuedReview[][],
    sessionVersion: number
  ): Promise<StableReviewResults> => {
    const controller = new AbortController();
    this.active.set(controller, batches.flat());
    try {
      let recheckAttempt = 0;
      let unconfirmedRevision: string | undefined;
      for (;;) {
        const startedLifecycleVersion = this.lifecycleVersion;
        const startedAuthorizationRevisionVersion =
          this.authorizationRevisionSnapshot.version;
        this.dirty = false;
        const results: SentReviewBatch[] = [];
        let requiresRecheck = false;
        for (const batch of batches) {
          const result = await this.sendBatch(
            batch,
            sessionVersion,
            controller.signal
          );
          results.push(result);
          if (startedLifecycleVersion !== this.lifecycleVersion || this.dirty) {
            requiresRecheck = true;
            break;
          }
        }
        if (!requiresRecheck) {
          const revisions = new Set(
            results.map(({ response }) => response.revision)
          );
          if (
            revisions.size === 1 &&
            startedAuthorizationRevisionVersion ===
              this.authorizationRevisionSnapshot.version
          ) {
            const revision = results[0]?.response.revision;
            const differsFromKnownRevision =
              revision !== undefined &&
              this.authorizationRevisionSnapshot.kind === 'known' &&
              this.authorizationRevisionSnapshot.revision !== revision;
            if (differsFromKnownRevision && unconfirmedRevision !== revision) {
              unconfirmedRevision = revision;
            } else {
              this.dirty = false;
              return {
                results,
                lifecycleVersion: this.lifecycleVersion,
                revision,
              };
            }
          }
        }
        if (recheckAttempt >= this.maxRechecks) {
          throw new SelfAccessReviewConvergenceError();
        }
        this.dirty = true;
        await waitForSelfAccessReviewRetry(
          this.wait,
          Math.min(
            RECHECK_BACKOFF_MS * 2 ** recheckAttempt,
            RECHECK_BACKOFF_MAX_MS
          ),
          controller.signal
        );
        recheckAttempt++;
      }
    } finally {
      this.active.delete(controller);
    }
  };

  private sendBatch = async (
    batch: QueuedReview[],
    sessionVersion: number,
    signal: AbortSignal
  ): Promise<SentReviewBatch> => {
    const request: SelfAccessReviewRequest = {
      items: batch.map(({ item }) => item),
    };
    const rawResponse = await this.sendWithRetry(request, signal);
    if (sessionVersion !== this.sessionVersion) {
      throw new SelfAccessReviewSessionError();
    }
    const expected = new Set(batch.map(({ item }) => item.id));
    const response = parseSelfAccessReviewResponse(rawResponse, expected);
    const answers = new Map<string, SelfAccessReviewAnswer>();
    response.items.forEach((answer) => {
      answers.set(answer.id, answer);
    });
    if (expected.size > 0) {
      throw new SelfAccessReviewContractError(
        `Missing access review answer for ${Array.from(expected).join(', ')}`
      );
    }
    return { answers, batch, response };
  };

  private applyResults = (results: SentReviewBatch[]) => {
    results.forEach(({ answers, batch, response }) => {
      batch.forEach(({ item, reject, resolve }) => {
        const answer = answers.get(item.id);
        if (!answer) {
          throw new SelfAccessReviewContractError(
            `Missing access review answer for "${item.id}"`
          );
        }
        if (isSelfAccessReviewAnswerError(answer)) {
          reject(new SelfAccessReviewAnswerError(answer));
          return;
        }
        resolve({
          answer,
          revision: response.revision,
          revisionVersion: this.revisionVersion,
        });
      });
    });
  };

  private sendWithRetry = async (
    request: SelfAccessReviewRequest,
    signal: AbortSignal
  ) =>
    sendSelfAccessReviewWithRetry(
      this.transport,
      this.wait,
      request,
      signal,
      this.requestTimeoutMs
    );

  private publishRevision = (revision: string | undefined) => {
    if (revision === undefined) {
      return;
    }
    if (
      this.authorizationRevisionSnapshot.kind === 'known' &&
      this.authorizationRevisionSnapshot.revision === revision
    ) {
      return;
    }
    this.publishAuthorizationRevision?.(revision);
  };

  private markRevisionDirty = () => {
    this.lifecycleVersion++;
    this.dirty = this.active.size > 0;
    this.revisionVersion++;
    this.revisionSubscribers.forEach((subscriber) => subscriber());
  };

  private abortActive = (error: Error) => {
    this.active.forEach((batch, controller) => {
      batch.forEach(({ reject }) => reject(error));
      controller.abort(error);
    });
    this.active.clear();
  };

  private rejectQueued = (error: Error) => {
    this.queued.forEach(({ reject }) => reject(error));
    this.queued.clear();
  };
}

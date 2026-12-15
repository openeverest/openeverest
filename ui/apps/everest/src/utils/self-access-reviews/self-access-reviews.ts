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

import { AxiosError } from 'axios';
import {
  subscribeAuthorizationReviewInvalidation,
  subscribeAuthorizationReviewRevision,
} from 'api/authorization-review-events';
import { createSelfAccessReview } from 'api/self-access-reviews';
import {
  getAuthorizationSessionGeneration,
  subscribeAuthorizationSession,
} from 'api/session-token';
import type {
  SelfAccessReviewAnswer,
  SelfAccessReviewItem,
  SelfAccessReviewRequest,
  SelfAccessReviewResponse,
} from 'api/self-access-reviews';
import type {
  CachedSelfAccessReview,
  OperationReviewRequest,
  SelfAccessReviewClientOptions,
} from './self-access-reviews.types';

const DEFAULT_MAX_ITEMS = 256;
const DEFAULT_MAX_EXPANDS = 4;
const DEFAULT_RETRY_AFTER_MS = 1_000;
const RECHECK_BACKOFF_MAX_MS = 30_000;
const RECHECK_BACKOFF_MS = 1_000;

interface PendingReview {
  request: OperationReviewRequest;
  resolve: (answer: SelfAccessReviewAnswer) => void;
  reject: (error: unknown) => void;
  promise: Promise<SelfAccessReviewAnswer>;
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
}

const wait = (milliseconds: number) =>
  new Promise<void>((resolve) => setTimeout(resolve, milliseconds));

const abortError = (signal: AbortSignal) =>
  signal.reason instanceof Error
    ? signal.reason
    : new SelfAccessReviewSessionError();

export class SelfAccessReviewContractError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SelfAccessReviewContractError';
  }
}

export class SelfAccessReviewSessionError extends Error {
  constructor() {
    super('The access review belonged to a previous session');
    this.name = 'SelfAccessReviewSessionError';
  }
}

const stableKey = (request: OperationReviewRequest) =>
  JSON.stringify({
    operation: request.operation,
    params: Object.entries(request.params ?? {}).sort(([left], [right]) =>
      left.localeCompare(right)
    ),
    expand: request.expand,
  });

const isAnswerAnError = (answer: SelfAccessReviewAnswer) =>
  answer.decision === 'error';

type CreateMetadata = NonNullable<
  SelfAccessReviewResponse['items'][number]['create']
>;

const validateCreateMetadata = (id: string, create: CreateMetadata) => {
  if (!['full', 'presetOnly', 'none'].includes(create.mode)) {
    throw new SelfAccessReviewContractError(
      `Unknown create mode for access review answer "${id}"`
    );
  }
  if (create.mode === 'none') {
    if (create.names !== undefined || create.patterns !== undefined) {
      throw new SelfAccessReviewContractError(
        `Create mode "none" for access review answer "${id}" must not contain name rules`
      );
    }
    return;
  }
  if (create.names === undefined) {
    throw new SelfAccessReviewContractError(
      `Create metadata for access review answer "${id}" must contain name availability`
    );
  }
  if (!['any', 'restricted'].includes(create.names)) {
    throw new SelfAccessReviewContractError(
      `Unknown create name availability for access review answer "${id}"`
    );
  }
  if (create.names === 'any' && create.patterns !== undefined) {
    throw new SelfAccessReviewContractError(
      `Create metadata with any name for access review answer "${id}" must not contain patterns`
    );
  }
  if (
    create.names === 'restricted' &&
    (!create.patterns?.length ||
      create.patterns.some((pattern) => pattern.length === 0))
  ) {
    throw new SelfAccessReviewContractError(
      `Restricted create metadata for access review answer "${id}" must contain name patterns`
    );
  }
};

function validateAnswer(
  answer: SelfAccessReviewResponse['items'][number],
  expectedIds: Set<string>
): asserts answer is SelfAccessReviewAnswer {
  if (!expectedIds.delete(answer.id)) {
    throw new SelfAccessReviewContractError(
      `Unexpected or duplicate access review answer "${answer.id}"`
    );
  }
  const hasDecision = answer.decision !== undefined;
  const hasScope = answer.scope !== undefined;
  if (hasDecision === hasScope) {
    throw new SelfAccessReviewContractError(
      `Access review answer "${answer.id}" must contain exactly one of decision or scope`
    );
  }
  if (
    answer.decision !== undefined &&
    !['allowed', 'denied', 'conditional', 'error'].includes(answer.decision)
  ) {
    throw new SelfAccessReviewContractError(
      `Unknown access review decision for "${answer.id}"`
    );
  }
  if (
    answer.scope !== undefined &&
    !['all', 'some', 'none'].includes(answer.scope)
  ) {
    throw new SelfAccessReviewContractError(
      `Unknown access review scope for "${answer.id}"`
    );
  }
  if (
    answer.decision === 'allowed' &&
    (answer.reasons || answer.conditions || answer.create || answer.error)
  ) {
    throw new SelfAccessReviewContractError(
      `Allowed access review answer "${answer.id}" must not contain denial details`
    );
  }
  if (answer.decision === 'denied') {
    if (!answer.reasons?.length) {
      throw new SelfAccessReviewContractError(
        `Denied access review answer "${answer.id}" must contain reasons`
      );
    }
    if (answer.conditions || answer.create || answer.error) {
      throw new SelfAccessReviewContractError(
        `Denied access review answer "${answer.id}" must not contain unrelated details`
      );
    }
  }
  if (answer.decision === 'conditional') {
    if (!answer.conditions?.length) {
      throw new SelfAccessReviewContractError(
        `Conditional access review answer "${answer.id}" must contain conditions`
      );
    }
    if (answer.reasons || answer.create || answer.error) {
      throw new SelfAccessReviewContractError(
        `Conditional access review answer "${answer.id}" must not contain unrelated details`
      );
    }
  }
  if (answer.decision === 'error') {
    if (!answer.error) {
      throw new SelfAccessReviewContractError(
        `Error access review answer "${answer.id}" must contain an error`
      );
    }
    if (answer.reasons || answer.conditions || answer.create) {
      throw new SelfAccessReviewContractError(
        `Error access review answer "${answer.id}" must not contain unrelated details`
      );
    }
  }
  if (answer.scope !== undefined && (answer.reasons || answer.error)) {
    throw new SelfAccessReviewContractError(
      `Scope access review answer "${answer.id}" must not contain decision details`
    );
  }
  if (answer.scope !== undefined && answer.create !== undefined) {
    validateCreateMetadata(answer.id, answer.create);
  }
}

const retryAfterMilliseconds = (error: unknown): number | null => {
  if (!(error instanceof AxiosError) || error.response?.status !== 429) {
    return null;
  }
  const retryAfter = error.response.headers['retry-after'];
  if (typeof retryAfter === 'number') {
    return Math.max(0, retryAfter * 1_000);
  }
  if (typeof retryAfter !== 'string') {
    return DEFAULT_RETRY_AFTER_MS;
  }
  const seconds = Number(retryAfter);
  if (Number.isFinite(seconds)) {
    return Math.max(0, seconds * 1_000);
  }
  const date = Date.parse(retryAfter);
  return Number.isNaN(date)
    ? DEFAULT_RETRY_AFTER_MS
    : Math.max(0, date - Date.now());
};

export class SelfAccessReviewClient {
  private readonly transport: SelfAccessReviewClientOptions['transport'];
  private readonly getSessionGeneration: SelfAccessReviewClientOptions['getSessionGeneration'];
  private readonly maxItems: number;
  private readonly maxExpands: number;
  private readonly wait: (milliseconds: number) => Promise<void>;
  private readonly cache = new Map<string, CachedSelfAccessReview>();
  private readonly queued = new Map<string, PendingReview>();
  private readonly inFlight = new Map<
    string,
    Promise<SelfAccessReviewAnswer>
  >();
  private readonly active = new Map<AbortController, QueuedReview[]>();
  private readonly sessionSubscribers = new Set<() => void>();
  private readonly cacheSubscribers = new Set<() => void>();
  private drainScheduled = false;
  private draining = false;
  private id = 0;
  private revision: string | undefined;
  private sessionGeneration: number | undefined;
  private sessionVersion = 0;
  private cacheVersion = 0;
  private lifecycleVersion = 0;
  private dirty = false;

  constructor(options: SelfAccessReviewClientOptions) {
    this.transport = options.transport;
    this.getSessionGeneration = options.getSessionGeneration;
    this.maxItems = options.maxItems ?? DEFAULT_MAX_ITEMS;
    this.maxExpands = options.maxExpands ?? DEFAULT_MAX_EXPANDS;
    this.wait = options.wait ?? wait;
  }

  getSessionVersion = () => this.sessionVersion;

  getCacheVersion = () => this.cacheVersion;

  subscribeSession = (callback: () => void) => {
    this.sessionSubscribers.add(callback);
    return () => {
      this.sessionSubscribers.delete(callback);
    };
  };

  subscribeCache = (callback: () => void) => {
    this.cacheSubscribers.add(callback);
    return () => {
      this.cacheSubscribers.delete(callback);
    };
  };

  observeRevision = (revision: string) => {
    this.applyRevision(revision);
  };

  observeSessionGeneration = (sessionGeneration: number) => {
    this.syncSession(sessionGeneration);
  };

  review = (request: OperationReviewRequest) => {
    this.syncSession();
    const key = stableKey(request);
    const cached = this.cache.get(key);
    if (cached) {
      return Promise.resolve(cached.answer);
    }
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
    const promise = new Promise<SelfAccessReviewAnswer>(
      (resolvePromise, rejectPromise) => {
        resolve = resolvePromise;
        reject = rejectPromise;
      }
    );
    this.queued.set(key, { request, resolve, reject, promise });
    this.scheduleDrain();
    return promise;
  };

  invalidate = () => {
    this.invalidateWork(new SelfAccessReviewSessionError());
    this.revision = undefined;
    this.dirty = false;
    this.sessionGeneration = this.getSessionGeneration();
    this.lifecycleVersion++;
    this.sessionVersion++;
    this.cacheVersion++;
    this.sessionSubscribers.forEach((subscriber) => subscriber());
    this.cacheSubscribers.forEach((subscriber) => subscriber());
  };

  invalidateCache = () => {
    this.markCacheDirty();
  };

  private invalidateWork = (error: Error) => {
    this.rejectQueued(error);
    this.abortActive(error);
    this.inFlight.clear();
    this.cache.clear();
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
      for (;;) {
        const startedLifecycleVersion = this.lifecycleVersion;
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
          if (result.response.revision !== undefined) {
            if (this.revision === undefined) {
              this.revision = result.response.revision;
            } else if (result.response.revision !== this.revision) {
              this.applyRevision(result.response.revision);
            }
          }
          if (startedLifecycleVersion !== this.lifecycleVersion || this.dirty) {
            requiresRecheck = true;
            break;
          }
        }
        if (!requiresRecheck) {
          const definedRevisions = new Set(
            results.flatMap(({ response }) =>
              response.revision === undefined ? [] : [response.revision]
            )
          );
          if (definedRevisions.size < 2) {
            this.dirty = false;
            return {
              results,
              lifecycleVersion: this.lifecycleVersion,
            };
          }
        }
        this.dirty = true;
        await this.waitForRetry(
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
    const response = await this.sendWithRetry(request, signal);
    if (sessionVersion !== this.sessionVersion) {
      throw new SelfAccessReviewSessionError();
    }
    const expected = new Set(batch.map(({ item }) => item.id));
    const answers = new Map<string, SelfAccessReviewAnswer>();
    response.items.forEach((answer) => {
      validateAnswer(answer, expected);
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
    const revisions = results.map(({ response }) => response.revision);
    const revision =
      revisions.length > 0 && revisions.every((value) => value !== undefined)
        ? revisions[0]
        : undefined;
    if (revision !== undefined && revision !== this.revision) {
      this.revision = revision;
      this.cache.clear();
      this.lifecycleVersion++;
      this.cacheVersion++;
      this.cacheSubscribers.forEach((subscriber) => subscriber());
    }
    results.forEach(({ answers, batch, response }) => {
      batch.forEach(({ item, key, resolve }) => {
        const answer = answers.get(item.id);
        if (!answer) {
          throw new SelfAccessReviewContractError(
            `Missing access review answer for "${item.id}"`
          );
        }
        if (!isAnswerAnError(answer) && response.revision !== undefined) {
          this.cache.set(key, { answer, revision: response.revision });
        }
        resolve(answer);
      });
    });
  };

  private sendWithRetry = async (
    request: SelfAccessReviewRequest,
    signal: AbortSignal
  ) => {
    try {
      return await this.sendTransport(request, signal);
    } catch (error) {
      const retryAfter = retryAfterMilliseconds(error);
      if (retryAfter === null || signal.aborted) {
        throw error;
      }
      await this.waitForRetry(retryAfter, signal);
      if (signal.aborted) {
        throw abortError(signal);
      }
      return this.sendTransport(request, signal);
    }
  };

  private sendTransport = async (
    request: SelfAccessReviewRequest,
    signal: AbortSignal
  ) => {
    if (signal.aborted) {
      throw abortError(signal);
    }
    return new Promise<SelfAccessReviewResponse>((resolve, reject) => {
      const handleAbort = () => reject(abortError(signal));
      signal.addEventListener('abort', handleAbort, { once: true });
      this.transport(request, signal)
        .then(resolve, reject)
        .finally(() => {
          signal.removeEventListener('abort', handleAbort);
        });
    });
  };

  private waitForRetry = async (milliseconds: number, signal: AbortSignal) => {
    if (signal.aborted) {
      throw abortError(signal);
    }
    await new Promise<void>((resolve, reject) => {
      const handleAbort = () => reject(abortError(signal));
      signal.addEventListener('abort', handleAbort, { once: true });
      this.wait(milliseconds)
        .then(resolve, reject)
        .finally(() => {
          signal.removeEventListener('abort', handleAbort);
        });
    });
  };

  private applyRevision = (revision: string | undefined) => {
    if (revision === undefined) {
      return;
    }
    if (revision === this.revision) {
      return;
    }
    this.revision = revision;
    this.markCacheDirty();
  };

  private markCacheDirty = () => {
    this.cache.clear();
    this.lifecycleVersion++;
    this.dirty = this.active.size > 0;
    this.cacheVersion++;
    this.cacheSubscribers.forEach((subscriber) => subscriber());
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

export const selfAccessReviewClient = new SelfAccessReviewClient({
  transport: createSelfAccessReview,
  getSessionGeneration: getAuthorizationSessionGeneration,
});
subscribeAuthorizationReviewInvalidation(
  selfAccessReviewClient.invalidateCache
);
subscribeAuthorizationReviewRevision(selfAccessReviewClient.observeRevision);
subscribeAuthorizationSession(selfAccessReviewClient.observeSessionGeneration);
if (typeof window !== 'undefined') {
  window.addEventListener('focus', selfAccessReviewClient.invalidateCache);
  window.addEventListener('online', selfAccessReviewClient.invalidateCache);
}

export const reviewOperation = (
  request: OperationReviewRequest
): Promise<SelfAccessReviewAnswer> => selfAccessReviewClient.review(request);

export const invalidateSelfAccessReviews = () =>
  selfAccessReviewClient.invalidate();

export const selfAccessReviewSessionVersion =
  selfAccessReviewClient.getSessionVersion;

export const selfAccessReviewCacheVersion =
  selfAccessReviewClient.getCacheVersion;

export const subscribeSelfAccessReviewSession =
  selfAccessReviewClient.subscribeSession;

export const subscribeSelfAccessReviewCache =
  selfAccessReviewClient.subscribeCache;

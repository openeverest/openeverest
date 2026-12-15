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
import type {
  SelfAccessReviewRequest,
  SelfAccessReviewResponse,
} from 'api/self-access-reviews';
import type { SelfAccessReviewTransport } from './self-access-reviews.types';
import { SelfAccessReviewSessionError } from './self-access-reviews.errors';

const DEFAULT_RETRY_AFTER_MS = 1_000;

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

const abortError = (signal: AbortSignal) =>
  signal.reason instanceof Error
    ? signal.reason
    : new SelfAccessReviewSessionError();

export const waitForSelfAccessReview = (milliseconds: number) =>
  new Promise<void>((resolve) => setTimeout(resolve, milliseconds));

export const waitForSelfAccessReviewRetry = async (
  wait: (milliseconds: number) => Promise<void>,
  milliseconds: number,
  signal: AbortSignal
) => {
  if (signal.aborted) {
    throw abortError(signal);
  }
  await new Promise<void>((resolve, reject) => {
    const handleAbort = () => reject(abortError(signal));
    signal.addEventListener('abort', handleAbort, { once: true });
    wait(milliseconds)
      .then(resolve, reject)
      .finally(() => {
        signal.removeEventListener('abort', handleAbort);
      });
  });
};

const sendSelfAccessReview = async (
  transport: SelfAccessReviewTransport,
  request: SelfAccessReviewRequest,
  signal: AbortSignal
) => {
  if (signal.aborted) {
    throw abortError(signal);
  }
  return new Promise<SelfAccessReviewResponse>((resolve, reject) => {
    const handleAbort = () => reject(abortError(signal));
    signal.addEventListener('abort', handleAbort, { once: true });
    transport(request, signal)
      .then(resolve, reject)
      .finally(() => {
        signal.removeEventListener('abort', handleAbort);
      });
  });
};

export const sendSelfAccessReviewWithRetry = async (
  transport: SelfAccessReviewTransport,
  wait: (milliseconds: number) => Promise<void>,
  request: SelfAccessReviewRequest,
  signal: AbortSignal
) => {
  try {
    return await sendSelfAccessReview(transport, request, signal);
  } catch (error) {
    const retryAfter = retryAfterMilliseconds(error);
    if (retryAfter === null || signal.aborted) {
      throw error;
    }
    await waitForSelfAccessReviewRetry(wait, retryAfter, signal);
    if (signal.aborted) {
      throw abortError(signal);
    }
    return sendSelfAccessReview(transport, request, signal);
  }
};

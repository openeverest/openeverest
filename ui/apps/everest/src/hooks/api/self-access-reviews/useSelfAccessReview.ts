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

import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { useCallback, useSyncExternalStore } from 'react';
import type { SelfAccessReviewAnswer } from 'api/self-access-reviews';
import {
  readAuthorizationSessionGeneration,
  subscribeAuthorizationSession,
} from 'api/session-token';
import {
  SelfAccessReviewAnswerError,
  SelfAccessReviewTimeoutError,
} from 'utils/self-access-reviews/self-access-reviews.errors';
import {
  advanceSelfAccessReviewClock,
  readSelfAccessReviewClock,
  recordSelfAccessReviewError,
} from 'utils/self-access-reviews/self-access-review-clock';
import { reviewOperationResult } from 'utils/self-access-reviews/self-access-reviews';
import { isRetryableSelfAccessReviewTransportError } from 'utils/self-access-reviews/self-access-reviews.transport';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';

const MAX_REVIEW_RETRIES = 2;
export const SELF_ACCESS_REVIEWS_QUERY_KEY = 'self-access-reviews';

export type SelfAccessReviewState =
  | { state: 'idle' }
  | { state: 'loading' }
  | {
      state: 'answered';
      answer: SelfAccessReviewAnswer;
      isRevalidating: boolean;
      revalidationError?: Error;
    }
  | { state: 'error'; error: Error };

export const selfAccessReviewQueryOptions = (
  session: number,
  request: OperationReviewRequest
) => ({
  queryKey: [
    SELF_ACCESS_REVIEWS_QUERY_KEY,
    session,
    request.operation,
    Object.entries(request.params ?? {}).sort(([left], [right]) =>
      left.localeCompare(right)
    ),
  ],
  queryFn: async ({ signal }: { signal: AbortSignal }) => {
    const askedAt = readSelfAccessReviewClock();
    try {
      return await reviewOperationResult(request, session, askedAt, signal);
    } catch (error) {
      recordSelfAccessReviewError(error, askedAt);
      throw error;
    }
  },
  staleTime: Infinity,
  retry: (failureCount: number, error: Error) =>
    failureCount < MAX_REVIEW_RETRIES &&
    (error instanceof SelfAccessReviewTimeoutError ||
      isRetryableSelfAccessReviewTransportError(error) ||
      (error instanceof SelfAccessReviewAnswerError && error.retryable)),
});

const useAuthorizationSession = () =>
  useSyncExternalStore(
    subscribeAuthorizationSession,
    readAuthorizationSessionGeneration,
    readAuthorizationSessionGeneration
  );

export const useSelfAccessReview = (
  request: OperationReviewRequest,
  enabled = true
): SelfAccessReviewState => {
  const session = useAuthorizationSession();
  const query = useQuery({
    ...selfAccessReviewQueryOptions(session, request),
    enabled,
  });
  if (!enabled) {
    return { state: 'idle' };
  }
  if (query.data !== undefined) {
    return {
      state: 'answered',
      answer: query.data.answer,
      isRevalidating: query.isFetching,
      revalidationError: query.error ?? undefined,
    };
  }
  if (query.isError) {
    return { state: 'error', error: query.error };
  }
  return { state: 'loading' };
};

export const useSelfAccessReviews = (
  requests: OperationReviewRequest[],
  enabled = true
): SelfAccessReviewState[] => {
  const session = useAuthorizationSession();
  return useQueries({
    queries: requests.map((request) => ({
      ...selfAccessReviewQueryOptions(session, request),
      enabled,
    })),
  }).map((query) => {
    if (!enabled) {
      return { state: 'idle' };
    }
    if (query.data !== undefined) {
      return {
        state: 'answered',
        answer: query.data.answer,
        isRevalidating: query.isFetching,
        revalidationError: query.error ?? undefined,
      };
    }
    if (query.isError) {
      return { state: 'error', error: query.error };
    }
    return { state: 'loading' };
  });
};

// Entering a multi-step flow asks the server again instead of using a kept
// answer (spec 013 §4.10). It cancels a request that left before this call.
export const useFreshSelfAccessReview = () => {
  const queryClient = useQueryClient();
  const session = useAuthorizationSession();
  return useCallback(
    async (request: OperationReviewRequest) => {
      const options = selfAccessReviewQueryOptions(session, request);
      const freshAt = advanceSelfAccessReviewClock();
      await queryClient.cancelQueries({ queryKey: options.queryKey });
      const result = await queryClient.fetchQuery({
        ...options,
        staleTime: 0,
      });
      if (result.askedAt < freshAt) {
        const next = await queryClient.fetchQuery({
          ...options,
          staleTime: 0,
        });
        return next.answer;
      }
      return result.answer;
    },
    [queryClient, session]
  );
};

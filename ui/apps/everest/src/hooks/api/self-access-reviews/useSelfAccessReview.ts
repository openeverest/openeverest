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

import { useQuery } from '@tanstack/react-query';
import { useEffect, useRef, useSyncExternalStore } from 'react';
import {
  reviewOperation,
  selfAccessReviewCacheVersion,
  selfAccessReviewSessionVersion,
  subscribeSelfAccessReviewCache,
  subscribeSelfAccessReviewSession,
} from 'utils/self-access-reviews/self-access-reviews';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import type { SelfAccessReviewAnswer } from 'api/self-access-reviews';

export type SelfAccessReviewState =
  | {
      state: 'idle';
      answer?: never;
      previousAnswer?: never;
      error?: never;
      isFetching: false;
    }
  | {
      state: 'loading';
      answer?: never;
      previousAnswer?: never;
      error?: never;
      isFetching: true;
    }
  | {
      state: 'revalidating';
      answer?: never;
      previousAnswer?: SelfAccessReviewAnswer;
      error?: never;
      isFetching: true;
    }
  | {
      state: 'authoritative';
      answer: SelfAccessReviewAnswer;
      previousAnswer?: never;
      error?: never;
      isFetching: boolean;
    }
  | {
      state: 'error';
      answer?: never;
      previousAnswer?: SelfAccessReviewAnswer;
      error: Error;
      isFetching: false;
    };

export const useSelfAccessReview = (
  request: OperationReviewRequest,
  enabled = true
) => {
  const sessionVersion = useSyncExternalStore(
    subscribeSelfAccessReviewSession,
    selfAccessReviewSessionVersion,
    selfAccessReviewSessionVersion
  );
  const cacheVersion = useSyncExternalStore(
    subscribeSelfAccessReviewCache,
    selfAccessReviewCacheVersion,
    selfAccessReviewCacheVersion
  );
  const params = Object.entries(request.params ?? {}).sort(([left], [right]) =>
    left.localeCompare(right)
  );
  const requestKey = JSON.stringify([
    request.operation,
    params,
    request.expand,
  ]);
  const previousReview = useRef({
    cacheVersion,
    requestKey,
    sessionVersion,
  });
  const preservePreviousAnswer =
    previousReview.current.sessionVersion === sessionVersion &&
    previousReview.current.requestKey === requestKey &&
    previousReview.current.cacheVersion !== cacheVersion;
  useEffect(() => {
    previousReview.current = { cacheVersion, requestKey, sessionVersion };
  }, [cacheVersion, requestKey, sessionVersion]);
  const query = useQuery({
    queryKey: [
      'self-access-reviews',
      sessionVersion,
      cacheVersion,
      request.operation,
      params,
      request.expand,
    ],
    queryFn: () => reviewOperation(request),
    enabled,
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
    placeholderData: preservePreviousAnswer
      ? (previousData) => previousData
      : undefined,
  });
  const previousAnswer = query.isPlaceholderData ? query.data : undefined;
  if (query.isError) {
    return {
      state: 'error',
      previousAnswer,
      error: query.error,
      isFetching: false,
    } satisfies SelfAccessReviewState;
  }
  if (query.data !== undefined && !query.isPlaceholderData) {
    return {
      state: 'authoritative',
      answer: query.data,
      isFetching: query.isFetching,
    } satisfies SelfAccessReviewState;
  }
  if (previousAnswer !== undefined) {
    return {
      state: 'revalidating',
      previousAnswer,
      isFetching: true,
    } satisfies SelfAccessReviewState;
  }
  if (enabled) {
    return {
      state: 'loading',
      isFetching: true,
    } satisfies SelfAccessReviewState;
  }
  return {
    state: 'idle',
    isFetching: false,
  } satisfies SelfAccessReviewState;
};

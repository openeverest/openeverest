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

import {
  useQuery,
  type DefaultError,
  type QueryKey,
  type UseQueryOptions,
} from '@tanstack/react-query';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import {
  isOperationReviewAvailable,
  useOperationReview,
} from './useOperationReview';

interface ReviewOptions {
  // Off while the review's params aren't known yet.
  reviewEnabled?: boolean;
}

// A read gated by its operation's review. The resource is fetched once the
// review makes the operation available, or failed: the endpoint enforces and
// filters on its own, so an unknown answer must not hide what it would serve.
// While the review is pending or denies, no data is returned, not even a
// cached one.
export const useReviewedQuery = <
  TQueryFnData,
  TError = DefaultError,
  TData = TQueryFnData,
  TQueryKey extends QueryKey = QueryKey,
>(
  reviewRequest: OperationReviewRequest,
  options: UseQueryOptions<TQueryFnData, TError, TData, TQueryKey>,
  { reviewEnabled = true }: ReviewOptions = {}
) => {
  const review = useOperationReview(reviewRequest, { enabled: reviewEnabled });
  const readable = isOperationReviewAvailable(review) || review.isError;
  const query = useQuery({
    ...options,
    enabled: readable ? (options.enabled ?? true) : false,
  });

  return {
    ...query,
    data: readable ? query.data : undefined,
    isLoading: query.isLoading || review.isLoading,
    review,
  };
};

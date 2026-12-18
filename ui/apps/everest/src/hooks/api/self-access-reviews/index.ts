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

import type { QueryClient } from '@tanstack/react-query';
import { startSelfAccessReviewRevalidation } from './self-access-review-revalidation';
import { startSessionQueryCacheReset } from './session-query-cache';

export { useNamespaceOperationReviews } from './useNamespaceOperationReviews';
export {
  isOperationCreateAvailable,
  isOperationCreateDenied,
  isOperationCreateUnknown,
  isOperationReviewAvailable,
  useOperationReview,
  useOperationReviews,
} from './useOperationReview';
export type { OperationReview } from './useOperationReview';
export { useFreshSelfAccessReview } from './useSelfAccessReview';
export { useReviewedQuery } from './useReviewedQuery';

export const startAuthorizationRuntime = (queryClient: QueryClient) => {
  const stopReviewRevalidation = startSelfAccessReviewRevalidation(queryClient);
  const stopSessionQueryCacheReset = startSessionQueryCacheReset(queryClient);
  return () => {
    stopReviewRevalidation();
    stopSessionQueryCacheReset();
  };
};

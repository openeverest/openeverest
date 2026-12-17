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
import { subscribeAuthorizationSession } from 'api/session-token';
import { SELF_ACCESS_REVIEWS_QUERY_KEY } from 'hooks/api/self-access-reviews/useSelfAccessReview';

// Cached resources were read with the previous identity's access, so a new
// authorization session must never render them. Removed rather than reset:
// a reset refetches mounted queries, which on logout would run without a
// token. The self-access reviews are kept per session by their revalidation.
export const startSessionQueryCacheReset = (queryClient: QueryClient) => {
  const unsubscribe = subscribeAuthorizationSession(() => {
    queryClient.removeQueries({
      predicate: (query) => query.queryKey[0] !== SELF_ACCESS_REVIEWS_QUERY_KEY,
    });
  });
  return () => {
    unsubscribe();
  };
};

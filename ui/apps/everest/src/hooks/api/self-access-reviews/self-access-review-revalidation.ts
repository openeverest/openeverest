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

import type { Query, QueryClient } from '@tanstack/react-query';
import {
  getAuthorizationRevisionSnapshot,
  subscribeAuthorizationRevision,
  type AuthorizationRevisionSnapshot,
} from 'api/authorization-revision-source';
import {
  readAuthorizationSessionGeneration,
  subscribeAuthorizationSession,
} from 'api/session-token';
import { SELF_ACCESS_REVIEWS_QUERY_KEY } from './useSelfAccessReview';

export const REVISION_REVALIDATION_INTERVAL_MS = 5_000;
export const REVIEW_REFRESH_INTERVAL_MS = 30_000;

// `stale` asks again the answers not held for the current revision, and those
// that failed; `all` asks again every answer.
type RevalidationScope = 'stale' | 'all';

const revisionOf = (data: unknown) =>
  typeof data === 'object' &&
  data !== null &&
  'revision' in data &&
  typeof data.revision === 'string'
    ? data.revision
    : undefined;

const needsRevalidation = (
  query: Query,
  scope: RevalidationScope,
  revision: string | undefined
) => {
  if (query.state.data === undefined) {
    return query.state.status === 'error';
  }
  return (
    scope === 'all' ||
    revision === undefined ||
    revisionOf(query.state.data) !== revision
  );
};

// The one place that decides when authorization answers are asked again
// (spec 013 §4.10). A revision is compared, never ordered: an answer is current
// while it was answered from the current revision, since one revision means
// one set of effective rules.
//
// - A revision change asks the stale answers again, at most once per five
//   seconds; an answer that comes back stale waits for the next round, so
//   replicas that disagree cost one round per interval, never a loop.
// - A 403 asks the stale answers again at once. Answers held for the revision
//   the 403 carries come from the rules that refused it and would be answered
//   alike; with no revision known, every answer is asked again.
// - Every thirty seconds every answer is asked again: what a revision does not
//   cover, such as the presets a create mode reads, changes too, and a failed
//   answer is retried.
// - A hidden tab records what is due and asks it once when visible.
export const startSelfAccessReviewRevalidation = (queryClient: QueryClient) => {
  let due: RevalidationScope | undefined;
  let lastRevalidationAt = Number.NEGATIVE_INFINITY;
  let throttleTimer: ReturnType<typeof setTimeout> | undefined;
  let refreshTimer: ReturnType<typeof setTimeout> | undefined;

  const clearThrottle = () => {
    if (throttleTimer !== undefined) {
      clearTimeout(throttleTimer);
      throttleTimer = undefined;
    }
  };

  const scheduleRefresh = () => {
    if (refreshTimer !== undefined) {
      clearTimeout(refreshTimer);
    }
    refreshTimer = setTimeout(() => {
      refreshTimer = undefined;
      request('all', true);
    }, REVIEW_REFRESH_INTERVAL_MS);
  };

  const revalidate = () => {
    clearThrottle();
    if (due === undefined || document.hidden) {
      return;
    }
    const scope = due;
    due = undefined;
    lastRevalidationAt = Date.now();
    if (scope === 'all') {
      scheduleRefresh();
    }
    const { revision } = getAuthorizationRevisionSnapshot();
    let answerInFlight = false;
    void queryClient.invalidateQueries(
      {
        queryKey: [
          SELF_ACCESS_REVIEWS_QUERY_KEY,
          readAuthorizationSessionGeneration(),
        ],
        predicate: (query) => {
          if (query.state.fetchStatus === 'fetching') {
            answerInFlight = true;
            return false;
          }
          return needsRevalidation(query, scope, revision);
        },
      },
      { cancelRefetch: false }
    );
    void queryClient.invalidateQueries(
      { queryKey: ['whoami'] },
      { cancelRefetch: false }
    );
    // A request in flight may have left before this signal: check what it
    // brings back in the next round instead of restarting it.
    if (answerInFlight) {
      request('stale', false);
    }
  };

  const request = (scope: RevalidationScope, immediate: boolean) => {
    due = due === 'all' || scope === 'all' ? 'all' : 'stale';
    const wait =
      lastRevalidationAt + REVISION_REVALIDATION_INTERVAL_MS - Date.now();
    if (immediate || wait <= 0) {
      revalidate();
    } else if (throttleTimer === undefined) {
      throttleTimer = setTimeout(revalidate, wait);
    }
  };

  let previousKind = getAuthorizationRevisionSnapshot().kind;
  const handleRevision = ({
    kind,
    revision,
  }: AuthorizationRevisionSnapshot) => {
    const learnedFirstRevision = previousKind === 'unknown';
    previousKind = kind;
    if (kind === 'invalidation') {
      request(revision === undefined ? 'all' : 'stale', true);
    } else if (kind === 'known' && !learnedFirstRevision) {
      request('stale', false);
    }
  };

  const handleSession = (session: number) => {
    clearThrottle();
    due = undefined;
    lastRevalidationAt = Number.NEGATIVE_INFINITY;
    queryClient.removeQueries({
      queryKey: [SELF_ACCESS_REVIEWS_QUERY_KEY],
      predicate: (query) => query.queryKey[1] !== session,
    });
  };

  const handleVisibilityChange = () => {
    if (!document.hidden && due !== undefined) {
      request(due, false);
    }
  };

  const unsubscribeRevision = subscribeAuthorizationRevision(handleRevision);
  const unsubscribeSession = subscribeAuthorizationSession(handleSession);
  document.addEventListener('visibilitychange', handleVisibilityChange);
  scheduleRefresh();
  return () => {
    clearThrottle();
    if (refreshTimer !== undefined) {
      clearTimeout(refreshTimer);
    }
    unsubscribeRevision();
    unsubscribeSession();
    document.removeEventListener('visibilitychange', handleVisibilityChange);
  };
};

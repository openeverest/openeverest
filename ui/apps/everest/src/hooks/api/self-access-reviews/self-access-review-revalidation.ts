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

// `stale` asks again the answers held for another revision; `all` asks again
// every answer, after a 403.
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
  return scope === 'all' || revisionOf(query.state.data) !== revision;
};

// The one place that decides when authorization answers are asked again
// (spec 013 §4.10). A revision is compared, never ordered: an answer is current
// while it was answered from the current revision. Each signal asks every
// stale question once; an answer that comes back stale waits for the next
// signal, so replicas that disagree cost one round per signal, never a loop.
export const startSelfAccessReviewRevalidation = (queryClient: QueryClient) => {
  let due: RevalidationScope | undefined;
  let lastRevalidationAt = Number.NEGATIVE_INFINITY;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const clearTimer = () => {
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
  };

  const revalidate = () => {
    clearTimer();
    if (due === undefined || document.hidden) {
      return;
    }
    const scope = due;
    due = undefined;
    lastRevalidationAt = Date.now();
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
      due = 'stale';
      schedule();
    }
  };

  const schedule = () => {
    if (due === 'all') {
      revalidate();
      return;
    }
    const wait =
      lastRevalidationAt + REVISION_REVALIDATION_INTERVAL_MS - Date.now();
    if (wait <= 0) {
      revalidate();
    } else if (timer === undefined) {
      timer = setTimeout(revalidate, wait);
    }
  };

  const request = (scope: RevalidationScope) => {
    due = due === 'all' || scope === 'all' ? 'all' : 'stale';
    schedule();
  };

  let previousKind = getAuthorizationRevisionSnapshot().kind;
  const handleRevision = ({ kind }: AuthorizationRevisionSnapshot) => {
    const learnedFirstRevision = previousKind === 'unknown';
    previousKind = kind;
    if (kind === 'invalidation') {
      request('all');
    } else if (kind === 'known' && !learnedFirstRevision) {
      request('stale');
    }
  };

  const handleSession = (session: number) => {
    clearTimer();
    due = undefined;
    lastRevalidationAt = Number.NEGATIVE_INFINITY;
    queryClient.removeQueries({
      queryKey: [SELF_ACCESS_REVIEWS_QUERY_KEY],
      predicate: (query) => query.queryKey[1] !== session,
    });
  };

  const handleVisibilityChange = () => {
    if (!document.hidden && due !== undefined) {
      schedule();
    }
  };

  const unsubscribeRevision = subscribeAuthorizationRevision(handleRevision);
  const unsubscribeSession = subscribeAuthorizationSession(handleSession);
  document.addEventListener('visibilitychange', handleVisibilityChange);
  return () => {
    clearTimer();
    unsubscribeRevision();
    unsubscribeSession();
    document.removeEventListener('visibilitychange', handleVisibilityChange);
  };
};

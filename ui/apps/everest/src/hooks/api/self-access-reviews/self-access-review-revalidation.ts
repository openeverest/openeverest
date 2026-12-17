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
import { SelfAccessReviewAnswerError } from 'utils/self-access-reviews/self-access-reviews.errors';
import {
  advanceSelfAccessReviewClock,
  selfAccessReviewErrorAskedAt,
} from 'utils/self-access-reviews/self-access-review-clock';
import { SELF_ACCESS_REVIEWS_QUERY_KEY } from './useSelfAccessReview';

export const REVISION_REVALIDATION_INTERVAL_MS = 5_000;
export const SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS = 30_000;
const MAX_RECENT_403_KEYS = 128;

interface ReviewData {
  revision?: string;
  askedAt: number;
}

const reviewData = (value: unknown): ReviewData | undefined => {
  if (
    typeof value !== 'object' ||
    value === null ||
    !('askedAt' in value) ||
    typeof value.askedAt !== 'number'
  ) {
    return undefined;
  }
  return {
    askedAt: value.askedAt,
    revision:
      'revision' in value && typeof value.revision === 'string'
        ? value.revision
        : undefined,
  };
};

export const needsSelfAccessReview = (
  query: Query,
  {
    currentRevision,
    forcedAt,
    periodic,
  }: {
    currentRevision?: string;
    forcedAt: number;
    periodic: boolean;
  }
) => {
  if (query.state.fetchStatus === 'fetching') {
    return false;
  }
  if (query.state.error !== null) {
    const permanent =
      query.state.error instanceof SelfAccessReviewAnswerError &&
      !query.state.error.retryable;
    if (permanent && !periodic) {
      return false;
    }
    return (selfAccessReviewErrorAskedAt(query.state.error) ?? -1) < forcedAt;
  }
  const data = reviewData(query.state.data);
  if (data === undefined) {
    return false;
  }
  return (
    data.askedAt < forcedAt ||
    (currentRevision !== undefined && data.revision !== currentRevision)
  );
};

// Events only wake this coordinator; it derives the action from the state in
// TanStack Query. A successful or failed query update wakes it too, so a stale
// answer that lands outside a round cannot be missed (spec 013 §4.10).
export const startSelfAccessReviewRevalidation = (queryClient: QueryClient) => {
  let forcedAt = 0;
  let pending = false;
  let pendingPeriodic = false;
  let pendingForcedCancellation = false;
  let lastRunAt = Number.NEGATIVE_INFINITY;
  let knownRevision = getAuthorizationRevisionSnapshot().revision;
  const recent403Keys = new Set<string>();
  let timer: ReturnType<typeof setTimeout> | undefined;
  let lastRefreshAt = Date.now();
  let refreshTimer: ReturnType<typeof setTimeout> | undefined;

  const clearTimer = () => {
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
  };

  const clearRefreshTimer = () => {
    if (refreshTimer !== undefined) {
      clearTimeout(refreshTimer);
      refreshTimer = undefined;
    }
  };

  const refreshIdentity = () =>
    void queryClient.invalidateQueries(
      { queryKey: ['whoami'] },
      { cancelRefetch: false }
    );

  const run = () => {
    clearTimer();
    if (!pending || document.hidden) {
      return;
    }
    pending = false;
    const periodic = pendingPeriodic;
    pendingPeriodic = false;
    const cancelRefetch = pendingForcedCancellation;
    pendingForcedCancellation = false;
    const { revision } = getAuthorizationRevisionSnapshot();
    const filters = {
      queryKey: [
        SELF_ACCESS_REVIEWS_QUERY_KEY,
        readAuthorizationSessionGeneration(),
      ],
    } as const;
    const hasStaleAnswers = queryClient
      .getQueryCache()
      .findAll(filters)
      .some(
        (query) =>
          query.getObserversCount() > 0 &&
          ((cancelRefetch && query.state.fetchStatus === 'fetching') ||
            needsSelfAccessReview(query, {
              currentRevision: revision,
              forcedAt,
              periodic,
            }))
      );
    if (!hasStaleAnswers) {
      return;
    }
    lastRunAt = Date.now();
    void queryClient.invalidateQueries(
      {
        ...filters,
        predicate: (query) =>
          (cancelRefetch && query.state.fetchStatus === 'fetching') ||
          needsSelfAccessReview(query, {
            currentRevision: revision,
            forcedAt,
            periodic,
          }),
      },
      { cancelRefetch }
    );
  };

  const schedule = (immediate: boolean) => {
    pending = true;
    if (document.hidden) {
      return;
    }
    const wait = lastRunAt + REVISION_REVALIDATION_INTERVAL_MS - Date.now();
    if (immediate || wait <= 0) {
      run();
    } else if (timer === undefined) {
      timer = setTimeout(run, wait);
    }
  };

  const force = (periodic: boolean) => {
    forcedAt = advanceSelfAccessReviewClock();
    pendingPeriodic ||= periodic;
    pendingForcedCancellation = true;
    schedule(true);
  };

  const remember403 = (key: string | undefined) => {
    if (key === undefined || recent403Keys.has(key)) {
      return key === undefined;
    }
    if (recent403Keys.size >= MAX_RECENT_403_KEYS) {
      const oldest = recent403Keys.values().next().value;
      if (oldest !== undefined) {
        recent403Keys.delete(oldest);
      }
    }
    recent403Keys.add(key);
    return true;
  };

  // The refresh runs on its own deadline: a revision header says nothing about
  // presets or namespaces, so ongoing traffic must not postpone it.
  const scheduleRefresh = () => {
    clearRefreshTimer();
    if (document.hidden) {
      return;
    }
    refreshTimer = setTimeout(
      refresh,
      Math.max(
        0,
        lastRefreshAt + SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS - Date.now()
      )
    );
  };

  function refresh() {
    lastRefreshAt = Date.now();
    recent403Keys.clear();
    refreshIdentity();
    force(true);
    scheduleRefresh();
  }

  const handleRevision = (snapshot: AuthorizationRevisionSnapshot) => {
    refreshIdentity();
    if (snapshot.kind === 'unknown') {
      knownRevision = undefined;
      return;
    }
    if (snapshot.kind === 'invalidation') {
      if (
        snapshot.source === 'http-403' &&
        !remember403(snapshot.invalidationKey)
      ) {
        return;
      }
      force(false);
      return;
    }
    recent403Keys.clear();
    const isFirstKnownRevision = knownRevision === undefined;
    knownRevision = snapshot.revision;
    // A review publishes the revision of its own answer. Its cache update is
    // enough to reconcile that answer. Other signals are clocked as a forced
    // revision change. Learning the first revision is not a change: answers
    // held for it are already current, and any others differ by revision.
    if (snapshot.source !== 'review' && !isFirstKnownRevision) {
      forcedAt = advanceSelfAccessReviewClock();
    }
    schedule(false);
  };

  const unsubscribeQueryCache = queryClient
    .getQueryCache()
    .subscribe(({ query }) => {
      if (query.queryKey[0] === SELF_ACCESS_REVIEWS_QUERY_KEY) {
        schedule(false);
      }
    });
  const unsubscribeRevision = subscribeAuthorizationRevision(handleRevision);
  const unsubscribeSession = subscribeAuthorizationSession((session) => {
    clearTimer();
    pending = false;
    pendingPeriodic = false;
    pendingForcedCancellation = false;
    forcedAt = advanceSelfAccessReviewClock();
    knownRevision = undefined;
    recent403Keys.clear();
    lastRefreshAt = Date.now();
    scheduleRefresh();
    queryClient.removeQueries({
      queryKey: [SELF_ACCESS_REVIEWS_QUERY_KEY],
      predicate: (query) => query.queryKey[1] !== session,
    });
  });
  const handleVisibilityChange = () => {
    if (document.hidden) {
      clearRefreshTimer();
      return;
    }
    if (Date.now() - lastRefreshAt >= SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS) {
      refresh();
      return;
    }
    scheduleRefresh();
    if (pending) {
      schedule(false);
    }
  };
  document.addEventListener('visibilitychange', handleVisibilityChange);
  scheduleRefresh();
  return () => {
    clearTimer();
    clearRefreshTimer();
    unsubscribeQueryCache();
    unsubscribeRevision();
    unsubscribeSession();
    document.removeEventListener('visibilitychange', handleVisibilityChange);
  };
};

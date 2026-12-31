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

import React from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  AxiosError,
  AxiosHeaders,
  type AxiosResponse,
  type InternalAxiosRequestConfig,
} from 'axios';
import {
  addApiAuthInterceptor,
  addApiErrorInterceptor,
  api,
  removeApiAuthInterceptor,
  removeApiErrorInterceptor,
} from 'api/api';
import {
  getAuthorizationRevisionSnapshot,
  resetAuthorizationRevision,
} from 'api/authorization-revision-source';
import type {
  SelfAccessReviewAnswer,
  SelfAccessReviewItem,
  SelfAccessReviewRequest,
} from 'api/self-access-reviews';
import {
  beginAuthorizationSession,
  clearAuthorizationSession,
  commitAccessToken,
  getAuthorizationLifecycleVersion,
} from 'api/session-token';
import type { OperationReviewRequest } from 'api/self-access-reviews';
import {
  REVISION_REVALIDATION_INTERVAL_MS,
  SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS,
  startSelfAccessReviewRevalidation,
} from './self-access-review-revalidation';
import {
  SELF_ACCESS_REVIEWS_QUERY_KEY,
  useFreshSelfAccessReview,
  useSelfAccessReview,
  useSelfAccessReviews,
} from './useSelfAccessReview';

vi.mock('notistack', () => ({ enqueueSnackbar: vi.fn() }));

// These tests state spec 013 §4.10 at the boundary a consumer sees: the hook
// on one side, a fake server behind the axios adapter on the other. The API
// client, its interceptors and everything up to the hook are real.

type Decision = 'allowed' | 'denied';

interface HeldResponse {
  release: () => void;
  fail: (error: Error) => void;
}

const server = {
  revision: 'revision-a',
  decision: 'allowed' as Decision,
  held: [] as HeldResponse[],
  holding: false,
  // Lets a test play replicas that report different revisions.
  nextRevisions: [] as string[],
  itemError: undefined as { reason: string; message: string } | undefined,
  // A server that computes no revision answers reviews without one.
  reviewRevision: true,
  requests: 0,
};

const answerFor = (
  item: SelfAccessReviewItem,
  decision: Decision
): SelfAccessReviewAnswer =>
  decision === 'allowed'
    ? { id: item.id, decision: 'allowed' }
    : { id: item.id, decision: 'denied', reasons: [{ reason: 'Forbidden' }] };

const isReviewRequest = (value: unknown): value is SelfAccessReviewRequest =>
  typeof value === 'object' &&
  value !== null &&
  'items' in value &&
  Array.isArray(value.items);

const reviewData = (body: SelfAccessReviewRequest) => {
  server.requests++;
  // A response is answered from one snapshot: the decision and revision of
  // the moment the server answered it.
  const revision = server.reviewRevision
    ? (server.nextRevisions.shift() ?? server.revision)
    : undefined;
  const { decision, itemError } = server;
  return {
    revision,
    items: body.items.map((item) =>
      itemError === undefined
        ? answerFor(item, decision)
        : { id: item.id, decision: 'error', error: itemError }
    ),
  };
};

const respond = (
  config: InternalAxiosRequestConfig,
  status: number,
  data: unknown,
  revision: string | undefined
): Promise<AxiosResponse> => {
  const response: AxiosResponse = {
    data,
    status,
    statusText: String(status),
    headers: new AxiosHeaders(
      revision === undefined ? {} : { 'openeverest-authz-revision': revision }
    ),
    config,
  };
  return status < 400
    ? Promise.resolve(response)
    : Promise.reject(
        new AxiosError('failed', 'ERR_BAD_REQUEST', config, null, response)
      );
};

// The fake server: the review endpoint, an ordinary endpoint whose response
// carries the revision, and an endpoint that refuses with 403.
const adapter = (config: InternalAxiosRequestConfig) => {
  if (config.url === '/self-access-reviews') {
    const body: unknown = JSON.parse(String(config.data));
    if (!isReviewRequest(body)) {
      throw new Error('Expected a self-access review request');
    }
    const data = reviewData(body);
    if (!server.holding) {
      return respond(config, 201, data, data.revision);
    }
    return new Promise<AxiosResponse>((resolve, reject) => {
      server.held.push({
        release: () => resolve(respond(config, 201, data, data.revision)),
        fail: reject,
      });
    });
  }
  if (config.url?.startsWith('/forbidden')) {
    return respond(config, 403, { message: 'Forbidden' }, server.revision);
  }
  return respond(config, 200, {}, server.revision);
};

const jwt = (subject: string) =>
  `${btoa(JSON.stringify({ alg: 'none' }))}.${btoa(
    JSON.stringify({ iss: 'openeverest', sub: subject })
  )}.signature`;

const signIn = (subject: string) =>
  commitAccessToken(jwt(subject), 900, getAuthorizationLifecycleVersion());

const request: OperationReviewRequest = {
  operation: 'getInstance',
  params: { cluster: 'main', namespace: 'dev', instance: 'orders' },
};

let stopRevalidation: (() => void) | undefined;

const renderReview = (enabled = true) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retryDelay: 0 } },
  });
  stopRevalidation = startSelfAccessReviewRevalidation(queryClient);
  const hook = renderHook(
    ({ isEnabled }) => ({
      review: useSelfAccessReview(request, isEnabled),
      fresh: useFreshSelfAccessReview(),
    }),
    {
      initialProps: { isEnabled: enabled },
      wrapper: ({ children }: { children: React.ReactNode }) => (
        <QueryClientProvider client={queryClient}>
          {children}
        </QueryClientProvider>
      ),
    }
  );
  return { ...hook, queryClient };
};

const decisionOf = (review: ReturnType<typeof useSelfAccessReview>) =>
  review.state === 'answered' ? review.answer.decision : undefined;

// The server's revision reaches the client as the header of an ordinary
// response, the way it does in the app.
const headerRevision = async (revision: string) => {
  server.revision = revision;
  await act(async () => {
    await api.get('/instances');
  });
};

const forbidden = async (
  url = '/forbidden',
  params?: Record<string, string>
) => {
  await act(async () => {
    await api.get(url, { params }).catch(() => undefined);
  });
};

const passTime = (milliseconds: number) =>
  act(() => vi.advanceTimersByTimeAsync(milliseconds));

describe('useSelfAccessReview', () => {
  beforeEach(async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    Object.assign(server, {
      revision: 'revision-a',
      decision: 'allowed',
      held: [],
      holding: false,
      nextRevisions: [],
      itemError: undefined,
      reviewRevision: true,
      requests: 0,
    });
    api.defaults.adapter = adapter;
    addApiErrorInterceptor();
    addApiAuthInterceptor();
    await clearAuthorizationSession();
    beginAuthorizationSession();
    signIn('alice');
    resetAuthorizationRevision();
  });

  afterEach(() => {
    stopRevalidation?.();
    removeApiErrorInterceptor();
    removeApiAuthInterceptor();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('never presents a pending review as an answer', async () => {
    server.holding = true;
    const { result } = renderReview();

    await waitFor(() => expect(server.held).toHaveLength(1));
    expect(result.current.review.state).toBe('loading');

    await act(async () => server.held[0].release());
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
  });

  it('keeps an answer until the revision changes', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    await headerRevision('revision-a');
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    expect(server.requests).toBe(1);

    Object.assign(server, { revision: 'revision-b', decision: 'denied' });
    await headerRevision('revision-b');
    expect(getAuthorizationRevisionSnapshot().revision).toBe('revision-b');
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
    expect(server.requests).toBe(2);
  });

  it('does not ask again when it first learns the revision', async () => {
    server.holding = true;
    const { result } = renderReview();
    await waitFor(() => expect(server.held).toHaveLength(1));

    // An ordinary response tells the client its revision before the review
    // that is already in flight comes back for that same revision.
    server.holding = false;
    await headerRevision('revision-a');
    await act(async () => server.held[0].release());
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);

    expect(server.requests).toBe(1);
  });

  it('keeps a stale answer in effect while it is revalidated', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    Object.assign(server, {
      revision: 'revision-b',
      decision: 'denied',
      holding: true,
    });
    await headerRevision('revision-b');
    await waitFor(() => expect(server.held).toHaveLength(1));

    expect(result.current.review).toMatchObject({
      state: 'answered',
      answer: { decision: 'allowed' },
      isRevalidating: true,
    });

    await act(async () => server.held[0].release());
    await waitFor(() =>
      expect(result.current.review).toMatchObject({
        state: 'answered',
        answer: { decision: 'denied' },
        isRevalidating: false,
      })
    );
  });

  it('keeps the stale answer and reports the failure when revalidation fails', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    server.holding = true;
    await headerRevision('revision-b');
    await waitFor(() => expect(server.held).toHaveLength(1));
    await act(async () => server.held[0].fail(new Error('unreachable')));

    await waitFor(() =>
      expect(result.current.review).toMatchObject({
        state: 'answered',
        answer: { decision: 'allowed' },
        isRevalidating: false,
        revalidationError: expect.any(Error),
      })
    );
  });

  it('does not mistake an answer that left before a change for a current one', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    server.holding = true;
    await passTime(SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    await waitFor(() => expect(server.held).toHaveLength(1));
    // The policy changes while the refresh is answered from the old one.
    server.holding = false;
    server.decision = 'denied';
    await headerRevision('revision-b');
    await act(async () => server.held[0].release());

    expect(getAuthorizationRevisionSnapshot().revision).toBe('revision-b');
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
  });

  it('treats A, B, A as answers kept for A becoming current again', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    Object.assign(server, {
      revision: 'revision-b',
      decision: 'denied',
      holding: true,
    });
    await headerRevision('revision-b');
    await waitFor(() => expect(server.held).toHaveLength(1));
    Object.assign(server, {
      revision: 'revision-a',
      decision: 'allowed',
      holding: false,
    });
    await headerRevision('revision-a');
    await act(async () => server.held[0].release());

    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
    expect(getAuthorizationRevisionSnapshot().revision).toBe('revision-a');
  });

  it('costs replicas that disagree one round per interval, never a loop', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    // Ordinary responses alternate between two replicas for fifteen seconds.
    for (let tick = 0; tick < 30; tick++) {
      await headerRevision(tick % 2 === 0 ? 'revision-b' : 'revision-a');
      await passTime(500);
    }

    expect(server.requests).toBeLessThanOrEqual(
      1 + (30 * 500) / REVISION_REVALIDATION_INTERVAL_MS + 1
    );
    expect(result.current.review.state).toBe('answered');
  });

  it('asks once after a 403, then deduplicates that same refusal', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    // A page polls an endpoint the caller may not use.
    for (let poll = 0; poll < 5; poll++) {
      await forbidden();
      await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    }

    expect(server.requests).toBe(2);
    expect(result.current.review).toMatchObject({ isRevalidating: false });
  });

  it('deduplicates 403 keys across interleaved refusals', async () => {
    renderReview();
    await waitFor(() => expect(server.requests).toBe(1));

    await forbidden('/forbidden-a');
    await waitFor(() => expect(server.requests).toBe(2));
    await forbidden('/forbidden-b');
    await waitFor(() => expect(server.requests).toBe(3));
    await forbidden('/forbidden-a');

    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    expect(server.requests).toBe(3);
  });

  it('distinguishes 403 URLs with different query params', async () => {
    renderReview();
    await waitFor(() => expect(server.requests).toBe(1));

    await forbidden('/forbidden', { scope: 'team-a' });
    await waitFor(() => expect(server.requests).toBe(2));
    await forbidden('/forbidden', { scope: 'team-b' });
    await waitFor(() => expect(server.requests).toBe(3));
  });

  it('deduplicates 403 only within the current revision and refresh round', async () => {
    renderReview();
    await waitFor(() => expect(server.requests).toBe(1));

    await forbidden();
    await waitFor(() => expect(server.requests).toBe(2));
    await passTime(SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    await waitFor(() => expect(server.requests).toBe(3));
    await forbidden();
    await waitFor(() => expect(server.requests).toBe(4));
  });

  it('clears 403 dedup when the revision changes and returns', async () => {
    renderReview();
    await waitFor(() => expect(server.requests).toBe(1));

    await forbidden();
    await waitFor(() => expect(server.requests).toBe(2));
    await headerRevision('revision-b');
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    await waitFor(() => expect(server.requests).toBe(3));
    await headerRevision('revision-a');
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    await waitFor(() => expect(server.requests).toBe(4));

    await forbidden();
    await waitFor(() => expect(server.requests).toBe(5));
  });

  it('cancels an in-flight review for a forced 403 round', async () => {
    renderReview();
    await waitFor(() => expect(server.requests).toBe(1));

    server.holding = true;
    await passTime(SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    await waitFor(() => expect(server.held).toHaveLength(1));
    await forbidden();
    await waitFor(() => expect(server.held).toHaveLength(2));
    expect(server.requests).toBe(3);

    await act(async () => {
      server.held[0].release();
      server.held[1].release();
    });
  });

  it('does not cancel a normal revision recheck after an earlier 403', async () => {
    const { queryClient, result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    await forbidden();
    await waitFor(() => expect(server.requests).toBe(2));
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries');

    server.decision = 'denied';
    await headerRevision('revision-b');
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );

    const reviewCalls = invalidate.mock.calls.filter(
      ([filters]) => filters?.queryKey?.[0] === SELF_ACCESS_REVIEWS_QUERY_KEY
    );
    expect(reviewCalls[reviewCalls.length - 1]?.[1]).toEqual({
      cancelRefetch: false,
    });
  });

  it('revalidates at once after a 403 that carries a new revision', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
    await headerRevision('revision-b');
    await waitFor(() => expect(server.requests).toBe(2));

    server.decision = 'denied';
    server.revision = 'revision-c';
    await forbidden();

    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
    expect(server.requests).toBe(3);
  });

  it('revalidates a hidden tab once, when it becomes visible', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);

    await headerRevision('revision-b');
    await forbidden();
    await headerRevision('revision-c');
    await passTime(2 * REVISION_REVALIDATION_INTERVAL_MS);
    expect(server.requests).toBe(1);

    hidden.mockReturnValue(false);
    act(() => document.dispatchEvent(new Event('visibilitychange')));

    await waitFor(() => expect(server.requests).toBe(2));
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    expect(server.requests).toBe(2);
  });

  it('refreshes every thirty seconds while responses keep reporting the revision', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    // Presets changed: the revision did not.
    server.decision = 'denied';
    for (let tick = 0; tick < 12; tick++) {
      await headerRevision('revision-a');
      await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    }

    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
    expect(server.requests).toBe(3);
  });

  it('refreshes a tab hidden past the deadline once, when it becomes visible', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
    act(() => document.dispatchEvent(new Event('visibilitychange')));

    await passTime(2 * SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    expect(server.requests).toBe(1);

    hidden.mockReturnValue(false);
    act(() => document.dispatchEvent(new Event('visibilitychange')));

    await waitFor(() => expect(server.requests).toBe(2));
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    expect(server.requests).toBe(2);
  });

  it('never shows an answer, or a revision, of the previous subject', async () => {
    server.revision = 'alice-revision';
    server.holding = true;
    const { result } = renderReview();
    await waitFor(() => expect(server.held).toHaveLength(1));

    server.revision = 'bob-revision';
    server.decision = 'denied';
    act(() => {
      signIn('bob');
    });
    await waitFor(() => expect(server.held).toHaveLength(2));
    await act(async () => server.held[0].release());
    expect(result.current.review.state).toBe('loading');
    expect(getAuthorizationRevisionSnapshot().revision).toBeUndefined();

    await act(async () => server.held[1].release());
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
    expect(getAuthorizationRevisionSnapshot().revision).toBe('bob-revision');
  });

  it('asks the server again when entering a multi-step flow', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    // Presets changed: the revision did not.
    server.decision = 'denied';
    let answer: SelfAccessReviewAnswer | undefined;
    await act(async () => {
      answer = await result.current.fresh(request);
    });

    expect(answer?.decision).toBe('denied');
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
  });

  it('starts a new network question for fresh while an older one is in flight', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    server.holding = true;
    await passTime(SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    await waitFor(() => expect(server.held).toHaveLength(1));

    server.holding = false;
    server.decision = 'denied';
    let answer: SelfAccessReviewAnswer | undefined;
    await act(async () => {
      answer = await result.current.fresh(request);
    });

    expect(answer?.decision).toBe('denied');
    expect(server.requests).toBe(3);
  });

  it('rechecks a chunk whose revision was rejected by compare-and-set', async () => {
    server.nextRevisions = ['revision-a', 'revision-b', 'revision-a'];
    const requests: OperationReviewRequest[] = Array.from(
      { length: 257 },
      (_, index) => ({
        operation: 'getInstance',
        params: {
          cluster: 'main',
          namespace: 'dev',
          instance: `instance-${index}`,
        },
      })
    );
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retryDelay: 0 } },
    });
    stopRevalidation = startSelfAccessReviewRevalidation(queryClient);
    const { result } = renderHook(() => useSelfAccessReviews(requests), {
      wrapper: ({ children }: { children: React.ReactNode }) => (
        <QueryClientProvider client={queryClient}>
          {children}
        </QueryClientProvider>
      ),
    });

    await waitFor(
      () =>
        expect(result.current.every(({ state }) => state === 'answered')).toBe(
          true
        ),
      { timeout: 10_000 }
    );
    expect(server.requests).toBe(3);
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    await waitFor(() => expect(server.requests).toBe(3));
  });

  it('is idle while disabled, even with an answer kept', async () => {
    const { result, rerender } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    rerender({ isEnabled: false });

    expect(result.current.review.state).toBe('idle');
  });

  it('retries a failed answer a bounded number of times, then on the next refresh', async () => {
    server.itemError = { reason: 'Unavailable', message: 'try later' };
    const { result } = renderReview();

    await waitFor(() => expect(result.current.review.state).toBe('error'));
    expect(server.requests).toBe(3);

    server.itemError = undefined;
    await passTime(SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
  });

  it('never retries a request that is invalid for every server version', async () => {
    server.itemError = {
      reason: 'InvalidRequest',
      message: 'a list item cannot bind row parameters',
    };
    const { result } = renderReview();

    await waitFor(() => expect(result.current.review.state).toBe('error'));
    expect(server.requests).toBe(1);

    await forbidden();
    expect(server.requests).toBe(1);

    await passTime(SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    expect(server.requests).toBe(1);
  });

  it('retries NotImplemented only after the authorization revision changes', async () => {
    server.itemError = {
      reason: 'NotImplemented',
      message: 'unknown operation on this server version',
    };
    const { result } = renderReview();

    await waitFor(() => expect(result.current.review.state).toBe('error'));
    expect(server.requests).toBe(1);

    await passTime(SELF_ACCESS_REVIEW_REFRESH_INTERVAL_MS);
    expect(server.requests).toBe(1);

    server.itemError = undefined;
    await headerRevision('revision-b');
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
    expect(server.requests).toBe(2);
  });

  it('holds a revisionless NotImplemented for the revision it was asked under', async () => {
    server.itemError = {
      reason: 'NotImplemented',
      message: 'unknown operation on this server version',
    };
    server.reviewRevision = false;
    await headerRevision('revision-a');
    const { result } = renderReview();

    await waitFor(() => expect(result.current.review.state).toBe('error'));
    await passTime(REVISION_REVALIDATION_INTERVAL_MS * 3);
    expect(server.requests).toBe(1);

    await headerRevision('revision-b');
    await waitFor(() => expect(server.requests).toBe(2));
    await passTime(REVISION_REVALIDATION_INTERVAL_MS * 3);
    expect(server.requests).toBe(2);
  });
});

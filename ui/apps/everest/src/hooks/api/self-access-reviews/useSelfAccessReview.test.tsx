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
import { api } from 'api/api';
import {
  getAuthorizationRevisionSnapshot,
  invalidateAuthorizationReviews,
  resetAuthorizationRevision,
  updateAuthorizationReviewRevision,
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
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import {
  REVISION_REVALIDATION_INTERVAL_MS,
  startSelfAccessReviewRevalidation,
} from './self-access-review-revalidation';
import {
  useFreshSelfAccessReview,
  useSelfAccessReview,
} from './useSelfAccessReview';

vi.mock('api/api', () => ({ api: { post: vi.fn() } }));

// These tests state spec 013 §4.10 at the boundary a consumer sees: the hook
// on one side, the review endpoint on the other. Everything between them is
// real.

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

const answerReview = (body: unknown) => {
  if (!isReviewRequest(body)) {
    throw new Error('Expected a self-access review request');
  }
  server.requests++;
  // A response is answered from one snapshot: the decision and revision of
  // the moment the server answered it.
  const revision = server.nextRevisions.shift() ?? server.revision;
  const decision = server.decision;
  const data = {
    revision,
    items: body.items.map((item) => answerFor(item, decision)),
  };
  if (!server.holding) {
    return Promise.resolve({ data });
  }
  return new Promise((resolve, reject) => {
    server.held.push({ release: () => resolve({ data }), fail: reject });
  });
};

const jwt = (subject: string) =>
  `${btoa(JSON.stringify({ alg: 'none' }))}.${btoa(
    JSON.stringify({ iss: 'everest', sub: subject })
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
  return renderHook(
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
};

const decisionOf = (review: ReturnType<typeof useSelfAccessReview>) =>
  review.state === 'answered' ? review.answer.decision : undefined;

// A revision change arrives as the header of an ordinary API response.
const headerRevision = (revision: string) =>
  act(() => updateAuthorizationReviewRevision(revision, 'http-response'));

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
      requests: 0,
    });
    vi.mocked(api.post).mockReset();
    vi.mocked(api.post).mockImplementation((_url, body) => answerReview(body));
    await clearAuthorizationSession();
    beginAuthorizationSession();
    signIn('alice');
    resetAuthorizationRevision();
  });

  afterEach(() => {
    stopRevalidation?.();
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

    headerRevision('revision-a');
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    expect(server.requests).toBe(1);

    Object.assign(server, { revision: 'revision-b', decision: 'denied' });
    headerRevision('revision-b');
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
    expect(server.requests).toBe(2);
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
    headerRevision('revision-b');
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
    headerRevision('revision-b');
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
    act(() => invalidateAuthorizationReviews());
    await waitFor(() => expect(server.held).toHaveLength(1));
    // The policy changes while the revalidation is answered from the old one.
    server.holding = false;
    Object.assign(server, { revision: 'revision-b', decision: 'denied' });
    headerRevision('revision-b');
    await act(async () => server.held[0].release());

    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('denied')
    );
  });

  it('asks again an answer that was in flight when the revision changed', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    server.holding = true;
    act(() => invalidateAuthorizationReviews());
    await waitFor(() => expect(server.held).toHaveLength(1));
    await passTime(REVISION_REVALIDATION_INTERVAL_MS);
    server.holding = false;
    Object.assign(server, { revision: 'revision-b', decision: 'denied' });
    headerRevision('revision-b');
    await act(async () => server.held[0].release());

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
    headerRevision('revision-b');
    await waitFor(() => expect(server.held).toHaveLength(1));
    Object.assign(server, {
      revision: 'revision-a',
      decision: 'allowed',
      holding: false,
    });
    headerRevision('revision-a');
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
      headerRevision(tick % 2 === 0 ? 'revision-b' : 'revision-a');
      await passTime(500);
    }

    expect(server.requests).toBeLessThanOrEqual(
      1 + (30 * 500) / REVISION_REVALIDATION_INTERVAL_MS + 1
    );
    expect(result.current.review.state).toBe('answered');
  });

  it('revalidates at once after a 403, whatever the revision limit', async () => {
    const { result } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );
    headerRevision('revision-b');
    await waitFor(() => expect(server.requests).toBe(2));

    server.decision = 'denied';
    act(() => invalidateAuthorizationReviews());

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

    headerRevision('revision-b');
    act(() => invalidateAuthorizationReviews());
    headerRevision('revision-c');
    await passTime(2 * REVISION_REVALIDATION_INTERVAL_MS);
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

  it('is idle while disabled, even with an answer kept', async () => {
    const { result, rerender } = renderReview();
    await waitFor(() =>
      expect(decisionOf(result.current.review)).toBe('allowed')
    );

    rerender({ isEnabled: false });

    expect(result.current.review.state).toBe('idle');
  });

  it('retries a retryable item error a bounded number of times', async () => {
    vi.mocked(api.post).mockImplementation((_url, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      server.requests++;
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: body.items.map(({ id }) => ({
            id,
            decision: 'error',
            error: { reason: 'Unavailable', message: 'try later' },
          })),
        },
      });
    });
    const { result } = renderReview();

    await waitFor(() => expect(result.current.review.state).toBe('error'));
    expect(server.requests).toBe(3);
  });

  it('does not retry an invalid question', async () => {
    vi.mocked(api.post).mockImplementation((_url, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      server.requests++;
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: body.items.map(({ id }) => ({
            id,
            decision: 'error',
            error: { reason: 'InvalidRequest', message: 'unknown operation' },
          })),
        },
      });
    });
    const { result } = renderReview();

    await waitFor(() => expect(result.current.review.state).toBe('error'));
    expect(server.requests).toBe(1);
  });
});

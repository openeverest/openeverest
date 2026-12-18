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

import type { ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { api } from 'api/api';
import {
  resetAuthorizationRevision,
  updateAuthorizationReviewRevision,
} from 'api/authorization-revision-source';
import type { SelfAccessReviewRequest } from 'api/self-access-reviews';
import { getAuthorizationLifecycleVersion } from 'api/session-token';
import {
  beginAuthorizationSession,
  clearAuthorizationSession,
  commitAccessToken,
} from 'api/session-token-lifecycle';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import { startSelfAccessReviewRevalidation } from './self-access-review-revalidation';
import {
  isOperationCreateAvailable,
  isOperationCreateDenied,
  isOperationCreateUnknown,
  useOperationReview,
  useOperationReviews,
} from './useOperationReview';
import { scopeReview } from './__mocks__/operation-review.fixtures';

vi.mock('api/api', () => ({ api: { post: vi.fn() } }));

// The facade is driven from the review endpoint, with every layer in between
// real, so these tests state what a consumer can rely on.

const server = {
  answer: { decision: 'allowed' } as Record<string, unknown>,
  holding: false,
  held: [] as (() => void)[],
  requests: 0,
};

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
  const answer = server.answer;
  const data = {
    revision: 'revision-a',
    items: body.items.map(({ id }) => ({ id, ...answer })),
  };
  if (!server.holding) {
    return Promise.resolve({ data });
  }
  return new Promise((resolve) => {
    server.held.push(() => resolve({ data }));
  });
};

const jwt = `${btoa(JSON.stringify({ alg: 'none' }))}.${btoa(
  JSON.stringify({ iss: 'everest', sub: 'alice' })
)}.signature`;

const request: OperationReviewRequest = {
  operation: 'deleteInstance',
  params: { cluster: 'main', namespace: 'team-a', instance: 'orders-db' },
};

let stopRevalidation: (() => void) | undefined;

const renderOperationReview = (enabled = true) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retryDelay: 0 } },
  });
  stopRevalidation = startSelfAccessReviewRevalidation(queryClient);
  return renderHook(() => useOperationReview(request, { enabled }), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    ),
  });
};

const renderOperationReviews = (requests: OperationReviewRequest[]) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retryDelay: 0 } },
  });
  stopRevalidation = startSelfAccessReviewRevalidation(queryClient);
  return renderHook(() => useOperationReviews(requests), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    ),
  });
};

describe('useOperationReview', () => {
  beforeEach(async () => {
    Object.assign(server, {
      answer: { decision: 'allowed' },
      holding: false,
      held: [],
      requests: 0,
    });
    vi.mocked(api.post).mockReset();
    vi.mocked(api.post).mockImplementation((_url, body) => answerReview(body));
    await clearAuthorizationSession();
    beginAuthorizationSession();
    commitAccessToken(jwt, 900, getAuthorizationLifecycleVersion());
    resetAuthorizationRevision();
  });

  afterEach(() => {
    stopRevalidation?.();
  });

  it.each([
    ['allowed', { decision: 'allowed' }, true, true, false],
    [
      'conditional',
      {
        decision: 'conditional',
        conditions: [{ field: 'spec.backup.schedules' }],
      },
      false,
      true,
      false,
    ],
    [
      'denied',
      { decision: 'denied', reasons: [{ reason: 'Forbidden' }] },
      false,
      false,
      true,
    ],
  ])(
    'offers a %s decision',
    async (_name, answer, isAllowed, canOpenForm, isDenied) => {
      server.answer = answer;
      const { result } = renderOperationReview();

      await waitFor(() => expect(result.current.state).toBe('answered'));
      expect(result.current).toMatchObject({
        answerKind: 'decision',
        isAllowed,
        canOpenForm,
        isDenied,
      });
    }
  );

  it('never offers an action while its review is pending', async () => {
    server.holding = true;
    const { result } = renderOperationReview();

    await waitFor(() => expect(server.held).toHaveLength(1));
    expect(result.current).toMatchObject({
      state: 'loading',
      isAllowed: false,
      canOpenForm: false,
      isDenied: false,
    });
  });

  it('maps every operation in a logical batch', async () => {
    const secondRequest: OperationReviewRequest = {
      operation: 'createRestore',
      params: {
        cluster: 'main',
        namespace: 'team-a',
        instance: 'orders-db',
        sourceInstance: 'orders-db',
      },
    };
    const { result } = renderOperationReviews([request, secondRequest]);

    await waitFor(() =>
      expect(result.current.every(({ state }) => state === 'answered')).toBe(
        true
      )
    );
    expect(result.current).toMatchObject([
      {
        answerKind: 'decision',
        isAllowed: true,
        answer: { decision: 'allowed' },
      },
      {
        answerKind: 'decision',
        isAllowed: true,
        answer: { decision: 'allowed' },
      },
    ]);
  });

  it('keeps acting on a stale answer while it is revalidated', async () => {
    const { result } = renderOperationReview();
    await waitFor(() => expect(result.current.isAllowed).toBe(true));

    server.holding = true;
    server.answer = { decision: 'denied', reasons: [{ reason: 'Forbidden' }] };
    act(() => updateAuthorizationReviewRevision('revision-b', 'http-response'));
    await waitFor(() => expect(server.held).toHaveLength(1));

    expect(result.current).toMatchObject({
      isAllowed: true,
      isRevalidating: true,
    });

    await act(async () => server.held[0]());
    await waitFor(() => expect(result.current.isDenied).toBe(true));
    expect(result.current.isAllowed).toBe(false);
  });

  it('asks the server again before a multi-step flow opens', async () => {
    const { result } = renderOperationReview();
    await waitFor(() => expect(result.current.isAllowed).toBe(true));

    server.answer = { decision: 'denied', reasons: [{ reason: 'Forbidden' }] };
    let fresh: unknown;
    await act(async () => {
      fresh = await result.current.ensureFresh();
    });

    expect(fresh).toMatchObject({ decision: 'denied' });
    expect(server.requests).toBe(2);
    await waitFor(() => expect(result.current.isDenied).toBe(true));
  });

  it('does not share a pre-open request with ensureFresh', async () => {
    const { result } = renderOperationReview();
    await waitFor(() => expect(result.current.isAllowed).toBe(true));

    server.holding = true;
    act(() => updateAuthorizationReviewRevision('revision-b', 'http-response'));
    await waitFor(() => expect(server.held).toHaveLength(1));

    server.holding = false;
    server.answer = { decision: 'denied', reasons: [{ reason: 'Forbidden' }] };
    let fresh: unknown;
    await act(async () => {
      fresh = await result.current.ensureFresh();
    });

    expect(fresh).toMatchObject({ decision: 'denied' });
    expect(server.requests).toBe(3);
  });

  it('treats an item error as unknown, not denied', async () => {
    server.answer = {
      decision: 'error',
      error: { reason: 'InvalidRequest', message: 'unknown operation' },
    };
    const { result } = renderOperationReview();

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current).toMatchObject({
      isAllowed: false,
      canOpenForm: false,
      isDenied: false,
      answerError: { reason: 'InvalidRequest' },
    });
  });

  it('exposes a scope without turning it into a decision', async () => {
    server.answer = { scope: 'all' };
    const { result } = renderOperationReview();

    await waitFor(() => expect(result.current.state).toBe('answered'));
    expect(result.current).toMatchObject({
      answerKind: 'scope',
      scope: 'all',
      isAllowed: false,
      canOpenForm: false,
    });
    expect(result.current.decision).toBeUndefined();
  });

  it('does not ask while disabled', async () => {
    const { result } = renderOperationReview(false);

    await act(async () => {});
    expect(result.current.state).toBe('idle');
    expect(server.requests).toBe(0);
  });
});

describe('create availability', () => {
  it('opens a preset-only create flow on a none scope', () => {
    const review = scopeReview('none', { create: { mode: 'presetOnly' } });

    expect(review.createMode).toBe('presetOnly');
    expect(isOperationCreateAvailable(review)).toBe(true);
    expect(isOperationCreateDenied(review)).toBe(false);
  });

  it('denies every create flow for a none create mode', () => {
    const review = scopeReview('some', { create: { mode: 'none' } });

    expect(isOperationCreateAvailable(review)).toBe(false);
    expect(isOperationCreateDenied(review)).toBe(true);
  });

  it('treats a none scope without a create mode as unknown', () => {
    const review = scopeReview('none');

    expect(isOperationCreateAvailable(review)).toBe(false);
    expect(isOperationCreateUnknown(review)).toBe(true);
  });
});

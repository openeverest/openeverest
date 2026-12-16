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
  invalidateAuthorizationReviews,
  updateAuthorizationReviewRevision,
} from 'api/authorization-revision-source';
import type { SelfAccessReviewRequest } from 'api/self-access-reviews';
import { invalidateSelfAccessReviews } from 'utils/self-access-reviews/self-access-reviews';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import { useSelfAccessReview } from './useSelfAccessReview';

vi.mock('api/api', () => ({ api: { post: vi.fn() } }));

const request: OperationReviewRequest = {
  operation: 'createInstance',
  params: { cluster: 'main', namespace: 'dev' },
};

const isReviewRequest = (value: unknown): value is SelfAccessReviewRequest =>
  typeof value === 'object' &&
  value !== null &&
  'items' in value &&
  Array.isArray(value.items);

const wrapperFor = (queryClient: QueryClient) =>
  function Wrapper({ children }: { children: React.ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );
  };

describe('useSelfAccessReview', () => {
  beforeEach(() => {
    invalidateSelfAccessReviews();
    vi.mocked(api.post).mockReset();
  });

  it('uses the session version in the query and refetches after invalidation', async () => {
    vi.mocked(api.post).mockImplementation((_, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: [{ id: body.items[0].id, scope: 'all' }],
        },
      });
    });
    const queryClient = new QueryClient();
    const { result } = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() => expect(result.current.answer?.scope).toBe('all'));
    expect(api.post).toHaveBeenCalledTimes(1);

    act(() => invalidateSelfAccessReviews());
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2));
  });

  it('keeps the previous answer while access is revalidated', async () => {
    let finishRefresh: ((value: unknown) => void) | undefined;
    vi.mocked(api.post)
      .mockImplementationOnce((_, body) => {
        if (!isReviewRequest(body)) {
          throw new Error('Expected a self-access review request');
        }
        return Promise.resolve({
          data: {
            revision: 'revision-a',
            items: [{ id: body.items[0].id, scope: 'all' }],
          },
        });
      })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishRefresh = resolve;
          })
      )
      .mockImplementation((_, body) => {
        if (!isReviewRequest(body)) {
          throw new Error('Expected a self-access review request');
        }
        return Promise.resolve({
          data: {
            revision: 'revision-b',
            items: [{ id: body.items[0].id, scope: 'none' }],
          },
        });
      });
    const queryClient = new QueryClient();
    const { result } = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() => expect(result.current.answer?.scope).toBe('all'));
    act(() => invalidateAuthorizationReviews());

    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2));
    expect(result.current.state).toBe('revalidating');
    expect(result.current.previousAnswer?.scope).toBe('all');
    expect(result.current.answer).toBeUndefined();

    const refreshBody = vi.mocked(api.post).mock.calls[1][1];
    if (!isReviewRequest(refreshBody)) {
      throw new Error('Expected a self-access review request');
    }
    await act(async () => {
      finishRefresh?.({
        data: {
          revision: 'revision-b',
          items: [{ id: refreshBody.items[0].id, scope: 'none' }],
        },
      });
    });
    expect(api.post).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(result.current.answer?.scope).toBe('none'), {
      timeout: 3_000,
    });
  });

  it('coalesces hidden-tab invalidation until the tab becomes visible', async () => {
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
    vi.mocked(api.post).mockImplementation((_, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: [{ id: body.items[0].id, scope: 'all' }],
        },
      });
    });
    const queryClient = new QueryClient();
    const { result } = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() => expect(result.current.answer?.scope).toBe('all'));
    act(() => {
      invalidateAuthorizationReviews();
      invalidateAuthorizationReviews();
    });
    await Promise.resolve();
    expect(api.post).toHaveBeenCalledTimes(1);

    hidden.mockReturnValue(false);
    act(() => document.dispatchEvent(new Event('visibilitychange')));

    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2));
    hidden.mockRestore();
  });

  it('does not keep another session answer during a session reset', async () => {
    vi.mocked(api.post)
      .mockImplementationOnce((_, body) => {
        if (!isReviewRequest(body)) {
          throw new Error('Expected a self-access review request');
        }
        return Promise.resolve({
          data: {
            revision: 'revision-a',
            items: [{ id: body.items[0].id, scope: 'all' }],
          },
        });
      })
      .mockImplementationOnce(() => new Promise(() => {}));
    const queryClient = new QueryClient();
    const { result } = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() => expect(result.current.answer?.scope).toBe('all'));
    act(() => invalidateSelfAccessReviews());

    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2));
    expect(result.current.state).toBe('loading');
    expect(result.current.answer).toBeUndefined();
  });

  it('does not reuse data while a new namespace is pending', async () => {
    vi.mocked(api.post).mockImplementation((_, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      const item = body.items[0];
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: [
            {
              id: item.id,
              ...(item.params?.namespace === 'dev'
                ? { decision: 'allowed' }
                : {
                    decision: 'denied',
                    reasons: [{ reason: 'MissingPermission' }],
                  }),
            },
          ],
        },
      });
    });
    const queryClient = new QueryClient();
    const { result, rerender } = renderHook(
      ({ namespace }) =>
        useSelfAccessReview({
          operation: 'createInstance',
          params: { cluster: 'main', namespace },
        }),
      {
        initialProps: { namespace: 'dev' },
        wrapper: wrapperFor(queryClient),
      }
    );

    await waitFor(() =>
      expect(result.current.answer?.decision).toBe('allowed')
    );
    rerender({ namespace: 'team-a' });

    expect(result.current.state).toBe('loading');
    expect(result.current.answer).toBeUndefined();
    await waitFor(() => expect(result.current.answer?.decision).toBe('denied'));
  });

  it('returns idle while a previously enabled review is disabled', async () => {
    vi.mocked(api.post).mockImplementation((_, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: [{ id: body.items[0].id, decision: 'allowed' }],
        },
      });
    });
    const queryClient = new QueryClient();
    const { result, rerender } = renderHook(
      ({ enabled }) => useSelfAccessReview(request, enabled),
      {
        initialProps: { enabled: true },
        wrapper: wrapperFor(queryClient),
      }
    );

    await waitFor(() =>
      expect(result.current.answer?.decision).toBe('allowed')
    );
    rerender({ enabled: false });

    expect(result.current).toEqual({
      state: 'idle',
      isFetching: false,
    });
  });

  it('retries a recoverable item error without remounting', async () => {
    vi.mocked(api.post)
      .mockImplementationOnce((_, body) => {
        if (!isReviewRequest(body)) {
          throw new Error('Expected a self-access review request');
        }
        return Promise.resolve({
          data: {
            revision: 'revision-a',
            items: [
              {
                id: body.items[0].id,
                decision: 'error',
                error: {
                  reason: 'Unavailable',
                  message: 'policy unavailable',
                },
              },
            ],
          },
        });
      })
      .mockImplementation((_, body) => {
        if (!isReviewRequest(body)) {
          throw new Error('Expected a self-access review request');
        }
        return Promise.resolve({
          data: {
            revision: 'revision-a',
            items: [{ id: body.items[0].id, decision: 'allowed' }],
          },
        });
      });
    const queryClient = new QueryClient();
    const { result } = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(
      () => expect(result.current.answer?.decision).toBe('allowed'),
      { timeout: 3_000 }
    );
    expect(api.post).toHaveBeenCalledTimes(2);
  });

  it('does not retry a permanent item error', async () => {
    vi.mocked(api.post).mockImplementation((_, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: [
            {
              id: body.items[0].id,
              decision: 'error',
              error: {
                reason: 'InvalidRequest',
                message: 'unknown operation',
              },
            },
          ],
        },
      });
    });
    const queryClient = new QueryClient();
    const { result } = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() => expect(result.current.state).toBe('error'));
    expect(result.current.error).toMatchObject({
      name: 'SelfAccessReviewAnswerError',
      retryable: false,
    });
    expect(api.post).toHaveBeenCalledTimes(1);
  });

  it('stops retrying a recoverable item error after a bounded number of attempts', async () => {
    updateAuthorizationReviewRevision('revision-a', 'snapshot');
    vi.mocked(api.post).mockImplementation((_, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      return Promise.resolve({
        data: {
          revision: 'revision-a',
          items: [
            {
              id: body.items[0].id,
              decision: 'error',
              error: {
                reason: 'Unavailable',
                message: 'policy still unavailable',
              },
            },
          ],
        },
      });
    });
    const queryClient = new QueryClient();
    const { result } = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() => expect(result.current.state).toBe('error'), {
      timeout: 5_000,
    });
    expect(api.post).toHaveBeenCalledTimes(3);
  });

  it('refetches a revisionless answer after the last observer unmounts', async () => {
    vi.mocked(api.post).mockImplementation((_, body) => {
      if (!isReviewRequest(body)) {
        throw new Error('Expected a self-access review request');
      }
      return Promise.resolve({
        data: {
          items: [{ id: body.items[0].id, decision: 'allowed' }],
        },
      });
    });
    const queryClient = new QueryClient();
    const first = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() =>
      expect(first.result.current.answer?.decision).toBe('allowed')
    );
    first.unmount();

    const second = renderHook(() => useSelfAccessReview(request), {
      wrapper: wrapperFor(queryClient),
    });
    await waitFor(() =>
      expect(second.result.current.answer?.decision).toBe('allowed')
    );
    expect(api.post).toHaveBeenCalledTimes(2);
  });
});

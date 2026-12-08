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
import type { SelfAccessReviewRequest } from 'api/self-access-reviews';
import { invalidateSelfAccessReviews } from 'utils/self-access-reviews/self-access-reviews';
import { useSelfAccessReview } from './useSelfAccessReview';

vi.mock('api/api', () => ({ api: { post: vi.fn() } }));

const request = {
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

    await waitFor(() => expect(result.current.data?.scope).toBe('all'));
    expect(api.post).toHaveBeenCalledTimes(1);

    act(() => invalidateSelfAccessReviews());
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2));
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
              decision: item.params?.namespace === 'dev' ? 'allowed' : 'denied',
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

    await waitFor(() => expect(result.current.data?.decision).toBe('allowed'));
    rerender({ namespace: 'team-a' });

    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.decision).toBe('denied'));
  });
});

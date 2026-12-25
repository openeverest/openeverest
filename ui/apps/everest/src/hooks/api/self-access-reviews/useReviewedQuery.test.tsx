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
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { OperationReview } from './useOperationReview';
import {
  decisionReview,
  failedReview,
  loadingReview,
  scopeReview,
} from './__mocks__/operation-review.fixtures';
import { useReviewedQuery } from './useReviewedQuery';

const mocks = vi.hoisted(() => {
  const state: { review?: OperationReview } = {};
  return { state, fetch: vi.fn(() => Promise.resolve('fresh')) };
});

vi.mock('./useOperationReview', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./useOperationReview')>()),
  useOperationReview: () => mocks.state.review,
}));

const QUERY_KEY = ['instance', 'team-a', 'orders-db'];

const renderReviewedQuery = (review: OperationReview) => {
  mocks.state.review = review;
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  // What an earlier read left in the cache.
  queryClient.setQueryData(QUERY_KEY, 'cached');
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
  return renderHook(
    () =>
      useReviewedQuery(
        {
          operation: 'getInstance',
          params: {
            cluster: 'main',
            namespace: 'team-a',
            instance: 'orders-db',
          },
        },
        { queryKey: QUERY_KEY, queryFn: mocks.fetch, staleTime: 0 }
      ),
    { wrapper }
  );
};

describe('useReviewedQuery', () => {
  beforeEach(() => {
    mocks.fetch.mockClear();
  });

  const hidden: Array<[string, () => OperationReview]> = [
    ['pending', loadingReview],
    ['denied', () => decisionReview('denied')],
    ['a none scope', () => scopeReview('none')],
  ];
  it.each(hidden)(
    'returns no data, cached or not, while the review is %s',
    (_, review) => {
      const { result } = renderReviewedQuery(review());

      expect(result.current.data).toBeUndefined();
      expect(mocks.fetch).not.toHaveBeenCalled();
    }
  );

  const readable: Array<[string, () => OperationReview]> = [
    ['allowed', () => decisionReview('allowed')],
    ['a some scope', () => scopeReview('some')],
    ['failed, as the endpoint still enforces', failedReview],
  ];
  it.each(readable)('reads when the review is %s', async (_, review) => {
    const { result } = renderReviewedQuery(review());

    await waitFor(() => expect(result.current.data).toBe('fresh'));
    expect(mocks.fetch).toHaveBeenCalledTimes(1);
  });
});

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

import { renderHook } from '@testing-library/react';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import type { OperationReview } from './useOperationReview';
import { useNamespaceOperationReviews } from './useNamespaceOperationReviews';

interface Review {
  isAllowed: boolean;
  scope?: 'all' | 'some' | 'none';
  createMode?: 'full' | 'presetOnly' | 'none';
  state?: OperationReview['state'];
  isDenied?: boolean;
  isLoading: boolean;
  isRevalidating: boolean;
  isError: boolean;
}

const mocks = vi.hoisted(() => {
  const reviews: Review[] = [];
  return {
    namespaces: {
      data: ['team-a', 'team-b'],
      isLoading: false,
      isError: false,
    },
    reviews,
    requests: vi.fn<(requests: OperationReviewRequest[]) => void>(),
  };
});

vi.mock('hooks/api/useClusterName', () => ({ useClusterName: () => 'main' }));
vi.mock('hooks/api/namespaces', () => ({
  useNamespaces: () => mocks.namespaces,
}));
vi.mock('hooks/api/self-access-reviews/useOperationReview', () => ({
  isOperationReviewAvailable: (review: Review) =>
    review.isAllowed || review.scope === 'all' || review.scope === 'some',
  useOperationReviews: (requests: OperationReviewRequest[]) => {
    mocks.requests(requests);
    return mocks.reviews;
  },
}));

const buildRequest = (
  cluster: string,
  namespace: string
): OperationReviewRequest => ({
  operation: 'listInstances',
  params: { cluster, namespace },
});

describe('useNamespaceOperationReviews', () => {
  beforeEach(() => {
    mocks.namespaces = {
      data: ['team-a', 'team-b'],
      isLoading: false,
      isError: false,
    };
    mocks.reviews = [
      {
        isAllowed: true,
        isLoading: false,
        isRevalidating: false,
        isError: false,
      },
      {
        isAllowed: false,
        scope: 'some',
        isLoading: false,
        isRevalidating: false,
        isError: false,
      },
    ];
    mocks.requests.mockReset();
  });

  it('keeps decision and scope-authorized namespaces', () => {
    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );

    expect(result.current.allNamespaces).toEqual(['team-a', 'team-b']);
    expect(result.current.authorizedNamespaces).toEqual(['team-a', 'team-b']);
    expect(mocks.requests).toHaveBeenCalledWith([
      {
        operation: 'listInstances',
        params: { cluster: 'main', namespace: 'team-a' },
      },
      {
        operation: 'listInstances',
        params: { cluster: 'main', namespace: 'team-b' },
      },
    ]);
  });

  it('fails closed for unknown and denied answers', () => {
    mocks.reviews = [
      {
        isAllowed: false,
        scope: 'none',
        isLoading: false,
        isRevalidating: false,
        isError: false,
      },
      {
        isAllowed: false,
        isLoading: false,
        isRevalidating: false,
        isError: true,
      },
    ];

    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );

    expect(result.current.authorizedNamespaces).toEqual([]);
    expect(result.current.isError).toBe(true);
  });

  it('keeps the namespace array reference while the verdicts are unchanged', () => {
    const { result, rerender } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );
    const firstNamespaces = result.current.authorizedNamespaces;

    rerender();

    expect(result.current.authorizedNamespaces).toBe(firstNamespaces);
  });

  it('uses operation-specific availability for create scopes', () => {
    mocks.reviews = [
      {
        isAllowed: false,
        scope: 'none',
        createMode: 'presetOnly',
        state: 'answered',
        isLoading: false,
        isRevalidating: false,
        isError: false,
      },
      {
        isAllowed: false,
        scope: 'none',
        createMode: 'none',
        state: 'answered',
        isLoading: false,
        isRevalidating: false,
        isError: false,
      },
    ];
    const isAvailable = (review: OperationReview) =>
      review.createMode === 'full' || review.createMode === 'presetOnly';

    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest, { isAvailable })
    );

    expect(result.current.authorizedNamespaces).toEqual(['team-a']);
    expect(result.current.deniedNamespaces).toEqual(['team-b']);
    expect(result.current.namespaceReviews).toHaveLength(2);
  });

  it('exposes unknown namespaces separately from denied namespaces', () => {
    mocks.reviews = [
      {
        isAllowed: true,
        isLoading: false,
        isRevalidating: false,
        isError: false,
      },
      {
        isAllowed: false,
        isLoading: false,
        isRevalidating: false,
        isError: true,
      },
    ];

    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );

    expect(result.current.authorizedNamespaces).toEqual(['team-a']);
    expect(result.current.deniedNamespaces).toEqual([]);
    expect(result.current.unknownNamespaces).toEqual(['team-b']);
  });

  it('keeps an operation-specific unknown separate from denied', () => {
    mocks.reviews = [
      {
        isAllowed: false,
        scope: 'none',
        state: 'answered',
        isLoading: false,
        isRevalidating: false,
        isError: false,
      },
    ];
    const isAvailable = () => false;
    const isDenied = () => false;
    const isUnknown = (review: OperationReview) =>
      review.scope === 'none' && review.createMode === undefined;

    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest, {
        isAvailable,
        isDenied,
        isUnknown,
      })
    );

    expect(result.current.deniedNamespaces).toEqual([]);
    expect(result.current.unknownNamespaces).toEqual(['team-a']);
    expect(result.current.isError).toBe(true);
  });
});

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
import {
  isOperationCreateAvailable,
  isOperationCreateDenied,
  isOperationCreateUnknown,
} from './useOperationReview';
import type { OperationReview } from './useOperationReview';
import {
  failedReview,
  loadingReview,
  scopeReview,
} from './__mocks__/operation-review.fixtures';
import { useNamespaceOperationReviews } from './useNamespaceOperationReviews';

const mocks = vi.hoisted(() => {
  const reviews: OperationReview[] = [];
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
vi.mock(
  'hooks/api/self-access-reviews/useOperationReview',
  async (importOriginal) => ({
    ...(await importOriginal<
      typeof import('hooks/api/self-access-reviews/useOperationReview')
    >()),
    useOperationReviews: (requests: OperationReviewRequest[]) => {
      mocks.requests(requests);
      return mocks.reviews;
    },
  })
);
vi.mock('hooks/api/self-access-reviews/useOperationReviewPreflight', () => ({
  useOperationReviewsPreflight: () => ({
    preflight: vi.fn(),
    isPreflighting: false,
    preflightError: null,
  }),
}));

// listInstances with only a namespace leaves the instance unbound, so the
// server answers each namespace with a scope.
const buildRequest = (
  cluster: string,
  namespace: string
): OperationReviewRequest => ({
  operation: 'listInstances',
  params: { cluster, namespace },
});

const createOptions = {
  isAvailable: isOperationCreateAvailable,
  isDenied: isOperationCreateDenied,
  isUnknown: isOperationCreateUnknown,
};

describe('useNamespaceOperationReviews', () => {
  beforeEach(() => {
    mocks.namespaces = {
      data: ['team-a', 'team-b'],
      isLoading: false,
      isError: false,
    };
    mocks.reviews = [scopeReview('all'), scopeReview('some')];
    mocks.requests.mockReset();
  });

  it('authorizes namespaces with an all or some scope', () => {
    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );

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

  it('still reads a namespace whose review failed, but never authorizes it', () => {
    mocks.reviews = [scopeReview('none'), failedReview()];

    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );

    expect(result.current.authorizedNamespaces).toEqual([]);
    expect(result.current.queryableNamespaces).toEqual(['team-b']);
    expect(result.current.deniedNamespaces).toEqual(['team-a']);
    expect(result.current.unknownNamespaces).toEqual(['team-b']);
    expect(result.current.isDenied).toBe(false);
    expect(result.current.isError).toBe(true);
  });

  it('is denied only once every namespace answered none', () => {
    mocks.reviews = [scopeReview('none'), loadingReview()];
    const { result, rerender } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );
    expect(result.current.isDenied).toBe(false);

    mocks.reviews = [scopeReview('none'), scopeReview('none')];
    rerender();

    expect(result.current.isDenied).toBe(true);
  });

  it('keeps the namespace arrays while the verdicts are unchanged', () => {
    const { result, rerender } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest)
    );
    const { authorizedNamespaces, queryableNamespaces } = result.current;

    mocks.reviews = [scopeReview('all'), scopeReview('some')];
    rerender();

    expect(result.current.authorizedNamespaces).toBe(authorizedNamespaces);
    expect(result.current.queryableNamespaces).toBe(queryableNamespaces);
  });

  it('uses createInstance create modes for create scopes', () => {
    mocks.reviews = [
      scopeReview('none', { create: { mode: 'presetOnly' } }),
      scopeReview('some', { create: { mode: 'none' } }),
    ];

    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest, createOptions)
    );

    expect(result.current.authorizedNamespaces).toEqual(['team-a']);
    expect(result.current.deniedNamespaces).toEqual(['team-b']);
  });

  it('keeps a create scope without a create mode unknown, not denied', () => {
    mocks.reviews = [scopeReview('none'), scopeReview('all')];

    const { result } = renderHook(() =>
      useNamespaceOperationReviews(buildRequest, createOptions)
    );

    expect(result.current.deniedNamespaces).toEqual([]);
    expect(result.current.unknownNamespaces).toEqual(['team-a']);
    expect(result.current.isError).toBe(true);
  });
});

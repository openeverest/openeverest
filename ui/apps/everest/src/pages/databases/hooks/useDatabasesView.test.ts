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
import { useDatabasesView } from './useDatabasesView';

const mocks = vi.hoisted(() => {
  const createNamespaces: string[] = [];
  return {
    operations: vi.fn<(request: OperationReviewRequest) => void>(),
    readNamespaces: ['ns-a'],
    createNamespaces,
    reviewLoading: false,
    reviewError: false,
  };
});

vi.mock('hooks/api/self-access-reviews/useNamespaceOperationReviews', () => ({
  useNamespaceOperationReviews: (
    buildRequest: (cluster: string, namespace: string) => OperationReviewRequest
  ) => {
    const request = buildRequest('main', 'ns-a');
    mocks.operations(request);
    return request.operation === 'listInstances'
      ? {
          allNamespaces: ['ns-a'],
          authorizedNamespaces: mocks.readNamespaces,
          isLoading: mocks.reviewLoading,
          isError: mocks.reviewError,
        }
      : {
          allNamespaces: ['ns-a'],
          authorizedNamespaces: mocks.createNamespaces,
          isLoading: mocks.reviewLoading,
          isError: mocks.reviewError,
        };
  },
}));

vi.mock('hooks/api/self-access-reviews/useOperationReview', () => ({
  isOperationCreateAvailable: (review: {
    isAllowed?: boolean;
    scope?: string;
    createMode?: string;
  }) =>
    !!review.isAllowed ||
    review.createMode === 'full' ||
    review.createMode === 'presetOnly' ||
    review.scope === 'all' ||
    review.scope === 'some',
  isOperationCreateDenied: (review: { createMode?: string }) =>
    review.createMode === 'none',
  isOperationCreateUnknown: (review: { scope?: string; createMode?: string }) =>
    review.scope === 'none' && review.createMode === undefined,
  useOperationReview: () => ({
    scope: 'all',
    isLoading: false,
    isError: false,
  }),
}));

vi.mock('hooks/api/providers/useProviders', () => ({
  useProviders: () => ({
    data: [{ metadata: { name: 'psmdb' } }],
    isLoading: false,
  }),
}));

vi.mock('hooks/api/db-instances/useDbInstanceList', () => ({
  useInstancesForNamespaces: () => [],
}));

vi.mock('hooks/api/extension-catalog', () => ({
  useExtensionCatalog: () => ({ isLoading: false }),
}));

describe('useDatabasesView RBAC', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.readNamespaces = ['ns-a'];
    mocks.createNamespaces = [];
    mocks.reviewLoading = false;
    mocks.reviewError = false;
  });

  it('allows creating with a createInstance scope review', () => {
    mocks.createNamespaces = ['ns-a'];

    const { result } = renderHook(() => useDatabasesView());

    expect(mocks.operations).toHaveBeenCalledWith({
      operation: 'createInstance',
      params: { cluster: 'main', namespace: 'ns-a' },
    });
    expect(result.current.hasCreatePermission).toBe(true);
    expect(result.current.canAddCluster).toBe(true);
  });

  it('lists instances only from readable namespaces', () => {
    mocks.readNamespaces = [];

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.namespaces).toEqual([]);
    expect(result.current.state).toEqual({ status: 'empty' });
  });

  it('keeps the page neutral while reviews load', () => {
    mocks.reviewLoading = true;

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'loading' });
  });

  it('keeps known data while only part of the namespace reviews fail', () => {
    mocks.reviewError = true;

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'empty' });
    expect(result.current.hasAuthorizationError).toBe(true);
    expect(result.current.namespaces).toEqual(['ns-a']);
  });
});

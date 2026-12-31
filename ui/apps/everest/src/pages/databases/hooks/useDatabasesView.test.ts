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
import type { OperationReviewRequest } from 'api/self-access-reviews';
import type { OperationReview } from 'hooks/api/self-access-reviews';
import {
  failedReview,
  loadingReview,
  namespaceReviews,
  scopeReview,
} from 'hooks/api/self-access-reviews/__mocks__/operation-review.fixtures';
import { useDatabasesView } from './useDatabasesView';

type NamespaceReviews = ReturnType<typeof namespaceReviews>;

const mocks = vi.hoisted(() => {
  const state: {
    read?: NamespaceReviews;
    create?: NamespaceReviews;
    namespaceVisibility?: OperationReview;
    providerVisibility?: OperationReview;
    fetchedNamespaces: string[];
  } = { fetchedNamespaces: [] };
  return {
    operations: vi.fn<(request: OperationReviewRequest) => void>(),
    state,
  };
});

vi.mock('hooks/api/self-access-reviews', async (importOriginal) => ({
  ...(await importOriginal<typeof import('hooks/api/self-access-reviews')>()),
  useNamespaceOperationReviews: (
    buildRequest: (cluster: string, namespace: string) => OperationReviewRequest
  ) => {
    const request = buildRequest('main', 'ns-a');
    mocks.operations(request);
    return request.operation === 'listInstances'
      ? mocks.state.read
      : mocks.state.create;
  },
}));

vi.mock(
  'hooks/api/self-access-reviews/useOperationReview',
  async (importOriginal) => ({
    ...(await importOriginal<
      typeof import('hooks/api/self-access-reviews/useOperationReview')
    >()),
    useOperationReview: (request: OperationReviewRequest) =>
      request.operation === 'listProviders'
        ? mocks.state.providerVisibility
        : mocks.state.namespaceVisibility,
  })
);

vi.mock('hooks/api/providers/useProviders', () => ({
  useProviders: () => ({
    data: [{ metadata: { name: 'psmdb' } }],
    isLoading: false,
  }),
}));

vi.mock('hooks/api/db-instances/useDbInstanceList', () => ({
  useInstancesForNamespaces: (queries: Array<{ namespace: string }>) => {
    mocks.state.fetchedNamespaces = queries.map(({ namespace }) => namespace);
    return [];
  },
}));

const configure = ({
  read,
  create = namespaceReviews({ denied: ['ns-a'] }),
  namespaceVisibility = scopeReview('all'),
  providerVisibility = scopeReview('all'),
}: {
  read: NamespaceReviews;
  create?: NamespaceReviews;
  namespaceVisibility?: OperationReview;
  providerVisibility?: OperationReview;
}) => {
  mocks.state.read = read;
  mocks.state.create = create;
  mocks.state.namespaceVisibility = namespaceVisibility;
  mocks.state.providerVisibility = providerVisibility;
};

describe('useDatabasesView RBAC', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.state.fetchedNamespaces = [];
  });

  it('allows creating with a createInstance scope review', () => {
    configure({
      read: namespaceReviews({ authorized: ['ns-a'] }),
      create: namespaceReviews({ authorized: ['ns-a'] }),
    });

    const { result } = renderHook(() => useDatabasesView());

    expect(mocks.operations).toHaveBeenCalledWith({
      operation: 'createInstance',
      params: { cluster: 'main', namespace: 'ns-a' },
    });
    expect(result.current.hasCreatePermission).toBe(true);
    expect(result.current.canAddCluster).toBe(true);
  });

  it('shows no access, not an empty list, when every namespace denies listing', () => {
    configure({ read: namespaceReviews({ denied: ['ns-a'] }) });

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'no-access' });
    expect(mocks.state.fetchedNamespaces).toEqual([]);
  });

  it('shows no access when the user may see no namespace', () => {
    configure({
      read: namespaceReviews(),
      namespaceVisibility: scopeReview('none'),
    });

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'no-access' });
  });

  it('still lists a namespace whose review failed, and warns', () => {
    configure({ read: namespaceReviews({ unknown: ['ns-a'] }) });

    const { result } = renderHook(() => useDatabasesView());

    expect(mocks.state.fetchedNamespaces).toEqual(['ns-a']);
    expect(result.current.hasAuthorizationError).toBe(true);
    expect(result.current.state).toEqual({ status: 'empty' });
  });

  it('keeps the page neutral while reviews load', () => {
    configure({
      read: namespaceReviews({ authorized: ['ns-a'], isLoading: true }),
    });

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'loading' });
  });

  it.each([
    ['all', () => scopeReview('all'), true],
    ['some', () => scopeReview('some'), false],
    ['none', () => scopeReview('none'), false],
    ['a failed review', failedReview, false],
  ])(
    'trusts an empty providers list only with listProviders scope %s',
    (_, providerVisibility, complete) => {
      configure({
        read: namespaceReviews({ authorized: ['ns-a'] }),
        providerVisibility: providerVisibility(),
      });

      const { result } = renderHook(() => useDatabasesView());

      expect(result.current.providersListComplete).toBe(complete);
    }
  );

  it('holds the empty state while the listProviders review loads', () => {
    configure({
      read: namespaceReviews({ authorized: ['ns-a'] }),
      providerVisibility: loadingReview(),
    });

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'loading' });
  });
});

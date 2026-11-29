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
import type { DbInstanceForNamespaceResult } from 'hooks/api/db-instances/useDbInstanceList';
import type { Instance } from 'shared-types/api.types';
import type { OperationReviewRequest } from 'api/self-access-reviews';
import type { OperationReview } from 'hooks/api/self-access-reviews';
import {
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
    fetchedNamespaces: string[];
    namespaces: {
      data?: string[];
      isLoading: boolean;
      isError?: boolean;
      isFetching?: boolean;
      refetch?: () => void;
    };
    providers: {
      data?: Array<{ metadata?: { name?: string } }>;
      isLoading: boolean;
    };
    instances: DbInstanceForNamespaceResult[];
    catalog: { isLoading: boolean };
  } = {
    fetchedNamespaces: [],
    namespaces: { data: ['ns-a'], isLoading: false },
    providers: { data: [{ metadata: { name: 'psmdb' } }], isLoading: false },
    instances: [],
    catalog: { isLoading: false },
  };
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
    useOperationReview: () => mocks.state.namespaceVisibility,
  })
);

vi.mock('hooks/api/namespaces/useNamespaces', () => ({
  useNamespaces: () => mocks.state.namespaces,
}));

vi.mock('hooks/api/providers/useProviders', () => ({
  useProviders: () => mocks.state.providers,
}));

vi.mock('hooks/api/db-instances/useDbInstanceList', () => ({
  useInstancesForNamespaces: (queries: Array<{ namespace: string }>) => {
    mocks.state.fetchedNamespaces = queries.map(({ namespace }) => namespace);
    return mocks.state.instances;
  },
}));

vi.mock('hooks/api/extension-catalog', () => ({
  useExtensionCatalog: () => mocks.state.catalog,
}));

const configure = ({
  read,
  create = namespaceReviews({ denied: ['ns-a'] }),
  namespaceVisibility = scopeReview('all'),
}: {
  read: NamespaceReviews;
  create?: NamespaceReviews;
  namespaceVisibility?: OperationReview;
}) => {
  mocks.state.read = read;
  mocks.state.create = create;
  mocks.state.namespaceVisibility = namespaceVisibility;
};

const makeInstance = (name: string, namespace: string): Instance => ({
  apiVersion: 'core.openeverest.io/v1alpha1',
  kind: 'Instance',
  metadata: { name, namespace } as Instance['metadata'],
  spec: {
    providerRef: { name: 'psmdb' },
    topology: { type: 'ha' },
  },
});

const makeInstanceResult = (
  namespace: string,
  overrides: Partial<DbInstanceForNamespaceResult['queryResult']>
): DbInstanceForNamespaceResult => ({
  namespace,
  queryResult: {
    data: undefined,
    isSuccess: false,
    isLoading: false,
    isError: false,
    isFetching: false,
    isFetchedAfterMount: true,
    refetch: vi.fn(),
    ...overrides,
  } as DbInstanceForNamespaceResult['queryResult'],
});

describe('useDatabasesView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.state.fetchedNamespaces = [];
    mocks.state.namespaces = {
      data: ['ns-a'],
      isLoading: false,
      refetch: vi.fn(),
    };
    mocks.state.providers = {
      data: [{ metadata: { name: 'psmdb' } }],
      isLoading: false,
    };
    mocks.state.instances = [];
    mocks.state.catalog = { isLoading: false };
    configure({ read: namespaceReviews({ authorized: ['ns-a'] }) });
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

  it('returns error instead of no-namespaces when namespaces fail and retries namespaces', () => {
    const refetchNamespaces = vi.fn();
    configure({ read: namespaceReviews({ isLoading: true }) });
    mocks.state.namespaces = {
      data: undefined,
      isLoading: false,
      isError: true,
      isFetching: true,
      refetch: refetchNamespaces,
    };

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state.status).toBe('error');
    if (result.current.state.status === 'error') {
      expect(result.current.state.isRetrying).toBe(true);
      result.current.state.retry();
      expect(refetchNamespaces).toHaveBeenCalledTimes(1);
    }
  });

  it('returns error immediately when instances fail without waiting on providers', () => {
    const refetchFailed = vi.fn();
    mocks.state.providers = { data: undefined, isLoading: true };
    mocks.state.catalog = { isLoading: true };
    mocks.state.instances = [
      makeInstanceResult('ns-a', {
        isError: true,
        isFetching: false,
        refetch: refetchFailed,
      }),
    ];

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state.status).toBe('error');
    if (result.current.state.status === 'error') {
      expect(result.current.state.isRetrying).toBe(false);
      result.current.state.retry();
      expect(refetchFailed).toHaveBeenCalledTimes(1);
    }
  });

  it('returns no-namespaces when namespaces succeed with an empty list', () => {
    configure({ read: namespaceReviews(), create: namespaceReviews() });
    mocks.state.namespaces = {
      data: [],
      isLoading: false,
      isError: false,
      isFetching: false,
      refetch: vi.fn(),
    };

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'no-namespaces' });
  });

  it('returns empty when namespaces exist and instances succeed with an empty list', () => {
    mocks.state.instances = [
      makeInstanceResult('ns-a', {
        data: [],
        isSuccess: true,
        isFetchedAfterMount: true,
      }),
    ];

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state).toEqual({ status: 'empty' });
  });

  it('keeps loaded rows and exposes a partial error when another namespace fails without data', () => {
    const refetchHealthy = vi.fn();
    const refetchFailed = vi.fn();
    configure({ read: namespaceReviews({ authorized: ['ns-a', 'ns-b'] }) });
    mocks.state.namespaces = {
      data: ['ns-a', 'ns-b'],
      isLoading: false,
      isError: false,
      isFetching: false,
      refetch: vi.fn(),
    };
    mocks.state.instances = [
      makeInstanceResult('ns-a', {
        data: [makeInstance('db-1', 'ns-a')],
        isSuccess: true,
        refetch: refetchHealthy,
      }),
      makeInstanceResult('ns-b', {
        data: undefined,
        isError: true,
        isFetching: true,
        refetch: refetchFailed,
      }),
    ];

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state.status).toBe('table');
    if (result.current.state.status === 'table') {
      expect(result.current.state.rows).toHaveLength(1);
      expect(result.current.state.error?.kind).toBe('partial');
      expect(result.current.state.error?.isRetrying).toBe(true);
      result.current.state.error?.retry();
      expect(refetchFailed).toHaveBeenCalledTimes(1);
      expect(refetchHealthy).not.toHaveBeenCalled();
    }
  });

  it('keeps cached rows and exposes a refresh error when namespaces refetch fails', () => {
    const refetchNamespaces = vi.fn();
    mocks.state.namespaces = {
      data: ['ns-a'],
      isLoading: false,
      isError: true,
      isFetching: false,
      refetch: refetchNamespaces,
    };
    mocks.state.instances = [
      makeInstanceResult('ns-a', {
        data: [makeInstance('db-1', 'ns-a')],
        isSuccess: true,
      }),
    ];

    const { result } = renderHook(() => useDatabasesView());

    expect(result.current.state.status).toBe('table');
    if (result.current.state.status === 'table') {
      expect(result.current.state.rows).toHaveLength(1);
      expect(result.current.state.error?.kind).toBe('refresh');
      result.current.state.error?.retry();
      expect(refetchNamespaces).toHaveBeenCalledTimes(1);
    }
  });
});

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
import { useDatabasesView } from './useDatabasesView';

type HookState = {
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
  permissions: (resource: string) => {
    canCreate: string[];
    isPermissionsLoading: boolean;
  };
};

const mocks = vi.hoisted(() => {
  const state: HookState = {
    namespaces: { data: ['ns-a'], isLoading: false },
    providers: { data: [{ metadata: { name: 'psmdb' } }], isLoading: false },
    instances: [],
    catalog: { isLoading: false },
    permissions: () => ({ canCreate: [], isPermissionsLoading: false }),
  };
  const useNamespacePermissionsForResource = vi.fn((resource: string) =>
    state.permissions(resource)
  );
  return { state, useNamespacePermissionsForResource };
});

vi.mock('hooks/api/namespaces/useNamespaces', () => ({
  useNamespaces: () => mocks.state.namespaces,
}));

vi.mock('hooks/api/providers/useProviders', () => ({
  useProviders: () => mocks.state.providers,
}));

vi.mock('hooks/api/db-instances/useDbInstanceList', () => ({
  useInstancesForNamespaces: () => mocks.state.instances,
}));

vi.mock('hooks/api/extension-catalog', () => ({
  useExtensionCatalog: () => mocks.state.catalog,
}));

vi.mock('hooks/rbac', () => ({
  useNamespacePermissionsForResource: (resource: string) =>
    mocks.useNamespacePermissionsForResource(resource),
}));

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

const grantOnly = (resources: string[]) => {
  const allowed = { canCreate: ['ns-a'], isPermissionsLoading: false };
  const denied = { canCreate: [], isPermissionsLoading: false };
  mocks.state.permissions = (resource: string) =>
    resources.includes(resource) ? allowed : denied;
};

describe('useDatabasesView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.state.namespaces = {
      data: ['ns-a'],
      isLoading: false,
      isError: false,
      isFetching: false,
      refetch: vi.fn(),
    };
    mocks.state.providers = {
      data: [{ metadata: { name: 'psmdb' } }],
      isLoading: false,
    };
    mocks.state.instances = [];
    mocks.state.catalog = { isLoading: false };
    grantOnly([]);
  });

  it('allows creating with a v2-only policy (instances)', () => {
    grantOnly(['instances']);

    const { result } = renderHook(() => useDatabasesView());

    expect(mocks.useNamespacePermissionsForResource).toHaveBeenCalledWith(
      'instances'
    );
    expect(result.current.hasCreatePermission).toBe(true);
    expect(result.current.canAddCluster).toBe(true);
  });

  it('returns error instead of no-namespaces when namespaces fail and retries namespaces', () => {
    const refetchNamespaces = vi.fn();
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
    const loadingPerms = { canCreate: [], isPermissionsLoading: true };
    mocks.state.permissions = () => loadingPerms;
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

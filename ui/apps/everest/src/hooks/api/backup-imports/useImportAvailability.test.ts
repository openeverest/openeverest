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
import { BackupClass } from 'shared-types/backups.types';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import type { OperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import {
  decisionReview,
  failedReview,
  loadingReview,
  scopeReview,
} from 'hooks/api/self-access-reviews/__mocks__/operation-review.fixtures';
import {
  useImportAvailability,
  useImportNamespaces,
} from './useImportAvailability';

interface NamespacePolicy {
  canCreateImport: boolean;
  canReadImports: boolean;
  canReadBackups: boolean;
  canCreateInstance: boolean;
  canCreateRestore: boolean;
  isLoading?: boolean;
  isRevalidating?: boolean;
}

const IMPORT_CLASS: BackupClass = {
  metadata: { name: 'psmdb-pbm' },
  spec: {
    executionMode: 'ProviderManaged',
    backupStorageClasses: [],
    supportsImport: true,
  },
};

const fullPolicy = (): NamespacePolicy => ({
  canCreateImport: true,
  canReadImports: true,
  canReadBackups: true,
  canCreateInstance: true,
  canCreateRestore: true,
});

const mocks = vi.hoisted(() => {
  const namespaces: {
    data: string[];
    isLoading: boolean;
    isError: boolean;
  } = { data: [], isLoading: false, isError: false };
  const policies: Record<string, NamespacePolicy> = {};
  const classes: { data: BackupClass[]; isLoading: boolean } = {
    data: [],
    isLoading: false,
  };
  return {
    namespaces,
    policies,
    requests: vi.fn<(requests: OperationReviewRequest[]) => void>(),
    classes,
  };
});

vi.mock('hooks/api/useClusterName', () => ({ useClusterName: () => 'main' }));
vi.mock('hooks/api/namespaces', () => ({
  useNamespaces: () => mocks.namespaces,
}));
vi.mock('hooks/api/backup-classes/useBackupClasses', () => ({
  useImportBackupClasses: () => mocks.classes,
}));
// The lists and the creates leave a name unbound, so the server answers them
// with a scope; createBackupImport binds its whole object, so with a decision.
const reviewFor = (request: OperationReviewRequest): OperationReview => {
  const namespace =
    request.params && 'namespace' in request.params
      ? (request.params.namespace ?? '')
      : '';
  const policy = mocks.policies[namespace];
  if (!policy) {
    return failedReview();
  }
  if (policy.isLoading) {
    return loadingReview();
  }
  const scope = (granted: boolean) => scopeReview(granted ? 'some' : 'none');
  const review = (() => {
    switch (request.operation) {
      case 'createBackupImport':
        return decisionReview(policy.canCreateImport ? 'allowed' : 'denied');
      case 'listBackupImports':
        return scope(policy.canReadImports);
      case 'listBackups':
        return scope(policy.canReadBackups);
      case 'createInstance':
        return scope(policy.canCreateInstance);
      case 'createRestore':
        return scope(policy.canCreateRestore);
      default:
        throw new Error(`Unexpected operation review: ${request.operation}`);
    }
  })();
  return policy.isRevalidating ? { ...review, isRevalidating: true } : review;
};

vi.mock(
  'hooks/api/self-access-reviews/useOperationReview',
  async (importOriginal) => ({
    ...(await importOriginal<
      typeof import('hooks/api/self-access-reviews/useOperationReview')
    >()),
    useOperationReviews: (requests: OperationReviewRequest[]) => {
      mocks.requests(requests);
      return requests.map(reviewFor);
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

const configure = ({
  policies,
  classes = [IMPORT_CLASS],
  classesLoading = false,
  namespacesLoading = false,
  namespacesError = false,
}: {
  policies: Record<string, NamespacePolicy>;
  classes?: BackupClass[];
  classesLoading?: boolean;
  namespacesLoading?: boolean;
  namespacesError?: boolean;
}) => {
  mocks.namespaces = {
    data: Object.keys(policies),
    isLoading: namespacesLoading,
    isError: namespacesError,
  };
  mocks.policies = policies;
  mocks.classes = { data: classes, isLoading: classesLoading };
  mocks.requests.mockReset();
};

describe('useImportAvailability', () => {
  it('offers only namespaces with the complete scan-to-instance flow', () => {
    configure({
      policies: {
        'ns-a': fullPolicy(),
        'ns-b': { ...fullPolicy(), canReadBackups: false },
      },
    });
    const namespaceResult = renderHook(useImportNamespaces).result.current;
    const availabilityResult = renderHook(useImportAvailability).result.current;

    expect(availabilityResult).toMatchObject({
      canImport: true,
      isLoading: false,
      isError: false,
    });
    expect(namespaceResult).toMatchObject({
      namespaces: ['ns-a'],
      isLoading: false,
      isError: false,
    });
    expect(mocks.requests.mock.calls[0][0]).toEqual(
      expect.arrayContaining([
        {
          operation: 'createBackupImport',
          params: { cluster: 'main', namespace: 'ns-a' },
        },
        {
          operation: 'createRestore',
          params: { cluster: 'main', namespace: 'ns-b' },
        },
      ])
    );
  });

  const requiredPolicies: Array<
    [
      string,
      (
        | 'canCreateImport'
        | 'canReadImports'
        | 'canReadBackups'
        | 'canCreateInstance'
        | 'canCreateRestore'
      ),
    ]
  > = [
    ['create an import', 'canCreateImport'],
    ['read an import', 'canReadImports'],
    ['read found backups', 'canReadBackups'],
    ['create an instance', 'canCreateInstance'],
    ['create a restore', 'canCreateRestore'],
  ];

  it.each(requiredPolicies)('requires permission to %s', (_, field) => {
    const policy = fullPolicy();
    policy[field] = false;
    configure({ policies: { 'ns-a': policy } });

    expect(renderHook(useImportAvailability).result.current).toMatchObject({
      canImport: false,
      isLoading: false,
      isError: false,
    });
  });

  it('needs an import-capable backup class', () => {
    configure({
      policies: { 'ns-a': fullPolicy() },
      classes: [],
    });

    expect(renderHook(useImportAvailability).result.current).toMatchObject({
      canImport: false,
      isLoading: false,
      isError: false,
    });
  });

  it('is loading while namespaces, reviews or needed classes load', () => {
    configure({
      policies: { 'ns-a': fullPolicy() },
      namespacesLoading: true,
    });
    expect(renderHook(useImportAvailability).result.current.isLoading).toBe(
      true
    );

    configure({
      policies: { 'ns-a': { ...fullPolicy(), isLoading: true } },
    });
    expect(renderHook(useImportAvailability).result.current.isLoading).toBe(
      true
    );

    configure({
      policies: { 'ns-a': fullPolicy() },
      classes: [],
      classesLoading: true,
    });
    expect(renderHook(useImportAvailability).result.current.isLoading).toBe(
      true
    );
  });

  it('keeps offering import while its reviews revalidate', () => {
    configure({
      policies: { 'ns-a': { ...fullPolicy(), isRevalidating: true } },
    });

    expect(renderHook(useImportAvailability).result.current).toMatchObject({
      canImport: true,
      isLoading: false,
      isError: false,
    });
  });

  it("doesn't wait for classes when no namespace is available", () => {
    configure({
      policies: {
        'ns-a': { ...fullPolicy(), canCreateImport: false },
      },
      classes: [],
      classesLoading: true,
    });

    expect(renderHook(useImportAvailability).result.current).toMatchObject({
      canImport: false,
      isLoading: false,
      isError: false,
    });
  });

  it('reports review failures without turning them into denial', () => {
    mocks.namespaces = { data: ['ns-a'], isLoading: false, isError: false };
    mocks.policies = {};
    mocks.classes = { data: [IMPORT_CLASS], isLoading: false };

    expect(renderHook(useImportNamespaces).result.current).toMatchObject({
      namespaces: [],
      isLoading: false,
      isError: true,
    });
  });
});

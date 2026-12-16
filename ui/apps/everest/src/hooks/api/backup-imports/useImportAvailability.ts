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

import { useOperationReviews } from 'hooks/api/self-access-reviews/useOperationReview';
import { useImportBackupClasses } from 'hooks/api/backup-classes/useBackupClasses';
import { useNamespaces } from 'hooks/api/namespaces';
import { useClusterName } from 'hooks/api/useClusterName';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';

interface ImportNamespacePolicy {
  canCreateImport: boolean;
  canReadImports: boolean;
  canReadBackups: boolean;
  canCreateInstance: boolean;
  canCreateRestore: boolean;
}

const IMPORT_OPERATIONS_PER_NAMESPACE = 5;

const permitsScope = (scope?: 'all' | 'some' | 'none') =>
  scope === 'all' || scope === 'some';

// Namespaces where the user may run the complete scan-to-instance flow.
export const useImportNamespaces = () => {
  const cluster = useClusterName();
  const namespaceQuery = useNamespaces();
  const namespaceNames = namespaceQuery.data ?? [];
  const requests = namespaceNames.flatMap<OperationReviewRequest>(
    (namespace) => [
      {
        operation: 'createBackupImport',
        params: { cluster, namespace },
      },
      {
        operation: 'listBackupImports',
        params: { cluster, namespace },
      },
      {
        operation: 'listBackups',
        params: { cluster, namespace },
      },
      {
        operation: 'createInstance',
        params: { cluster, namespace },
      },
      {
        operation: 'createRestore',
        params: { cluster, namespace },
      },
    ]
  );
  const reviews = useOperationReviews(requests, {
    enabled: namespaceNames.length > 0,
  });
  const policies = namespaceNames.map((namespace, namespaceIndex) => {
    const reviewOffset = namespaceIndex * IMPORT_OPERATIONS_PER_NAMESPACE;
    const [
      createImport,
      listImports,
      listBackups,
      createInstance,
      createRestore,
    ] = reviews.slice(
      reviewOffset,
      reviewOffset + IMPORT_OPERATIONS_PER_NAMESPACE
    );

    return {
      namespace,
      policy: {
        canCreateImport: createImport?.isAllowed ?? false,
        canReadImports: listImports?.isAllowed ?? false,
        canReadBackups: listBackups?.isAllowed ?? false,
        canCreateInstance: permitsScope(createInstance?.scope),
        canCreateRestore: permitsScope(createRestore?.scope),
      } satisfies ImportNamespacePolicy,
    };
  });

  const namespaces = policies
    .filter(({ policy }) => Object.values(policy).every(Boolean))
    .map(({ namespace }) => namespace);

  return {
    namespaces,
    isLoading:
      namespaceQuery.isLoading ||
      reviews.some((review) => review.isLoading || review.isRevalidating),
    isError: namespaceQuery.isError || reviews.some((review) => review.isError),
  };
};

export const useImportAvailability = () => {
  const clusterName = useClusterName();
  const {
    namespaces,
    isLoading: isNamespacesLoading,
    isError: isNamespacesError,
  } = useImportNamespaces();
  const { data: importClasses, isLoading: isClassesLoading } =
    useImportBackupClasses(clusterName);
  const hasNamespaces = namespaces.length > 0;

  return {
    canImport: hasNamespaces && importClasses.length > 0,
    // Without a namespace to import into, the classes don't matter.
    isLoading: isNamespacesLoading || (hasNamespaces && isClassesLoading),
    isError: isNamespacesError,
  };
};

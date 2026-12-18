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

import {
  isOperationReviewAvailable,
  useOperationReviews,
} from 'hooks/api/self-access-reviews/useOperationReview';
import type { OperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import { useOperationReviewsPreflight } from 'hooks/api/self-access-reviews/useOperationReviewPreflight';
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

const isAvailable = (review: OperationReview | undefined) =>
  !!review && isOperationReviewAvailable(review);

const hasAvailableNamespace = (
  reviews: OperationReview[],
  namespaceCount: number
) =>
  Array.from({ length: namespaceCount }).some((_, namespaceIndex) => {
    const reviewOffset = namespaceIndex * IMPORT_OPERATIONS_PER_NAMESPACE;
    return reviews
      .slice(reviewOffset, reviewOffset + IMPORT_OPERATIONS_PER_NAMESPACE)
      .every(isAvailable);
  });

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
  const reviewPreflight = useOperationReviewsPreflight(reviews);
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
      // The lists and the creates leave a name unbound, so they are answered
      // with a scope.
      policy: {
        canCreateImport: isAvailable(createImport),
        canReadImports: isAvailable(listImports),
        canReadBackups: isAvailable(listBackups),
        canCreateInstance: isAvailable(createInstance),
        canCreateRestore: isAvailable(createRestore),
      } satisfies ImportNamespacePolicy,
    };
  });

  const namespaces = policies
    .filter(({ policy }) => Object.values(policy).every(Boolean))
    .map(({ namespace }) => namespace);

  return {
    namespaces,
    // A revalidated answer stays in effect, so revalidation is not loading.
    isLoading:
      namespaceQuery.isLoading || reviews.some((review) => review.isLoading),
    isError: namespaceQuery.isError || reviews.some((review) => review.isError),
    preflight: (onAvailable: () => void) =>
      reviewPreflight.preflight((freshReviews) => {
        if (hasAvailableNamespace(freshReviews, namespaceNames.length)) {
          onAvailable();
        }
      }),
    isPreflighting: reviewPreflight.isPreflighting,
    preflightError: reviewPreflight.preflightError,
  };
};

export const useImportAvailability = () => {
  const clusterName = useClusterName();
  const {
    namespaces,
    isLoading: isNamespacesLoading,
    isError: isNamespacesError,
    preflight,
    isPreflighting,
    preflightError,
  } = useImportNamespaces();
  const { data: importClasses, isLoading: isClassesLoading } =
    useImportBackupClasses(clusterName);
  const hasNamespaces = namespaces.length > 0;

  return {
    canImport: hasNamespaces && importClasses.length > 0,
    // Without a namespace to import into, the classes don't matter.
    isLoading: isNamespacesLoading || (hasNamespaces && isClassesLoading),
    isError: isNamespacesError,
    preflight,
    isPreflighting,
    preflightError,
  };
};

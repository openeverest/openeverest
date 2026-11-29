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

import { useCallback, useMemo } from 'react';
import { useNamespaces } from 'hooks/api/namespaces/useNamespaces';
import { useProviders } from 'hooks/api/providers/useProviders';
import { useInstancesForNamespaces } from 'hooks/api/db-instances/useDbInstanceList';
import {
  isOperationCreateAvailable,
  isOperationCreateDenied,
  isOperationCreateUnknown,
  useOperationReview,
  useNamespaceOperationReviews,
} from 'hooks/api/self-access-reviews';
import { useClusterName } from 'hooks/api/useClusterName';
import { useExtensionCatalog } from 'hooks/api/extension-catalog';
import { convertDbInstancesPayloadToTableFormat } from '../DbClusterView.utils';
import { InstanceTableElement } from '../dbClusterView.types';

type QueryStatusSnapshot = {
  data?: unknown;
  isLoading?: boolean;
  isError?: boolean;
  isFetching?: boolean;
  errorUpdateCount?: number;
};

// TanStack Query resets status='pending' and isError=false while retrying a
// query that has no data yet, while errorUpdateCount stays > 0. Keeping the
// query in error state until data arrives avoids flashing back to the page
// skeleton on every retry or background poll.
const isQueryInError = (query: QueryStatusSnapshot) =>
  Boolean(query.isError) ||
  (query.data === undefined && Boolean(query.errorUpdateCount));

const isQueryInitialLoading = (query: QueryStatusSnapshot) =>
  Boolean(query.isLoading) && !isQueryInError(query);

export type DatabasesViewTableError = {
  kind: 'partial' | 'refresh';
  isRetrying: boolean;
  retry: () => void;
};

export type DatabasesViewState =
  | { status: 'loading' }
  | { status: 'error'; isRetrying: boolean; retry: () => void }
  | { status: 'no-namespaces' }
  | { status: 'no-access' }
  | { status: 'empty' }
  | {
      status: 'table';
      rows: InstanceTableElement[];
      error?: DatabasesViewTableError;
    };

export type DatabasesView = {
  state: DatabasesViewState;
  namespaces: string[];
  providersNamesFilter: { text: string; value: string }[];
  hasCreatePermission: boolean;
  canAddCluster: boolean;
  hasAuthorizationError: boolean;
};

// Coordinates the five async sources this page depends on (namespaces,
// instances, providers, plugin-hub catalog, RBAC) into a single readiness +
// decision. The rule: never surface a branch until the data that branch needs
// has settled, so the page transitions straight from a neutral skeleton to its
// final form instead of flashing partial/stale states.
export const useDatabasesView = (): DatabasesView => {
  const namespacesQuery = useNamespaces({ refetchInterval: 10 * 1000 });
  const { refetch: refetchNamespaces } = namespacesQuery;
  const namespacesInError = isQueryInError(namespacesQuery);
  const loadingNamespaces = isQueryInitialLoading(namespacesQuery);
  const cluster = useClusterName();
  const namespaceVisibility = useOperationReview({
    operation: 'listNamespaces',
    params: { cluster },
  });
  const readReview = useNamespaceOperationReviews((cluster, namespace) => ({
    operation: 'listInstances',
    params: { cluster, namespace },
  }));
  const createReview = useNamespaceOperationReviews(
    (cluster, namespace) => ({
      operation: 'createInstance',
      params: { cluster, namespace },
    }),
    {
      isAvailable: isOperationCreateAvailable,
      isDenied: isOperationCreateDenied,
      isUnknown: isOperationCreateUnknown,
    }
  );
  const readableNamespaces = readReview.queryableNamespaces;
  const creatableNamespaces = createReview.authorizedNamespaces;
  const instancesResults = useInstancesForNamespaces(
    readableNamespaces.map((namespace) => ({ namespace }))
  );
  const { data: providers = [], isLoading: loadingProviders } = useProviders();
  const { isLoading: catalogLoading } = useExtensionCatalog();
  const instancesLoading = instancesResults.some((result) =>
    isQueryInitialLoading(result.queryResult)
  );
  const failedInstances = instancesResults.filter((result) =>
    isQueryInError(result.queryResult)
  );
  const hasError = namespacesInError || failedInstances.length > 0;
  // True once every instances query has completed a fetch since this mount.
  // On remount the cache may hold a now-stale empty list (e.g. right after
  // creating a DB in the wizard); waiting for the mount refetch avoids briefly
  // showing the empty state before the freshly created row arrives.
  const instancesFetchedAfterMount = instancesResults.every(
    (result) => result.queryResult.isFetchedAfterMount
  );

  const isRetrying =
    (namespacesInError && Boolean(namespacesQuery.isFetching)) ||
    failedInstances.some((result) => Boolean(result.queryResult.isFetching));

  const retry = useCallback(() => {
    if (namespacesInError) {
      refetchNamespaces?.();
    }
    instancesResults.forEach((result) => {
      if (isQueryInError(result.queryResult)) {
        result.queryResult.refetch?.();
      }
    });
  }, [namespacesInError, refetchNamespaces, instancesResults]);

  const rows = useMemo(
    () => convertDbInstancesPayloadToTableFormat(instancesResults),
    [instancesResults]
  );

  const hasCreatePermission = creatableNamespaces.length > 0;
  const canAddCluster = hasCreatePermission && providers.length > 0;

  const providersNamesFilter = providers.reduce<
    { text: string; value: string }[]
  >((acc, p) => {
    const name = p.metadata?.name;
    if (name) acc.push({ text: name, value: name });
    return acc;
  }, []);

  let state: DatabasesViewState;
  // Data failures must take precedence over authorization loading or empty states.
  if (hasError && rows.length === 0) {
    state = { status: 'error', isRetrying, retry };
  } else if (
    instancesLoading ||
    loadingNamespaces ||
    namespaceVisibility.isLoading ||
    (readReview.isLoading && !namespacesInError) ||
    (createReview.isLoading && !namespacesInError)
  ) {
    state = { status: 'loading' };
  } else if (rows.length > 0) {
    const tableError: DatabasesViewTableError | undefined = hasError
      ? {
          kind: failedInstances.some((result) => !result.queryResult.data)
            ? 'partial'
            : 'refresh',
          isRetrying,
          retry,
        }
      : undefined;
    state = tableError
      ? { status: 'table', rows, error: tableError }
      : { status: 'table', rows };
  } else if (readReview.allNamespaces.length === 0) {
    // No namespace is visible: none exist, or the user may see none.
    state =
      namespaceVisibility.scope === 'none'
        ? { status: 'no-access' }
        : { status: 'no-namespaces' };
  } else if (
    readReview.deniedNamespaces.length === readReview.allNamespaces.length &&
    !hasCreatePermission
  ) {
    state = { status: 'no-access' };
  } else if (
    // Empty databases branch: hold the neutral skeleton until everything the
    // empty state needs to pick its final form (providers list, plugin-hub
    // catalog, RBAC) has resolved and a fresh instances fetch has confirmed the
    // list is genuinely empty rather than a stale pre-create cache.
    !instancesFetchedAfterMount ||
    loadingProviders ||
    catalogLoading
  ) {
    state = { status: 'loading' };
  } else {
    state = { status: 'empty' };
  }

  return {
    state,
    namespaces: readableNamespaces,
    providersNamesFilter,
    hasCreatePermission,
    canAddCluster,
    hasAuthorizationError:
      namespaceVisibility.isError ||
      readReview.unknownNamespaces.length > 0 ||
      createReview.unknownNamespaces.length > 0,
  };
};

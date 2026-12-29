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

import { useMemo } from 'react';
import { useProviders } from 'hooks/api/providers/useProviders';
import { useInstancesForNamespaces } from 'hooks/api/db-instances/useDbInstanceList';
import {
  isOperationCreateAvailable,
  isOperationCreateDenied,
  isOperationCreateUnknown,
  useOperationReview,
} from 'hooks/api/self-access-reviews';
import { useNamespaceOperationReviews } from 'hooks/api/self-access-reviews';
import { useClusterName } from 'hooks/api/useClusterName';
import { convertDbInstancesPayloadToTableFormat } from '../DbClusterView.utils';
import { InstanceTableElement } from '../dbClusterView.types';

export type DatabasesViewState =
  | { status: 'loading' }
  | { status: 'no-namespaces' }
  | { status: 'no-access' }
  | { status: 'error' }
  | { status: 'empty' }
  | { status: 'table'; rows: InstanceTableElement[] };

export type DatabasesView = {
  state: DatabasesViewState;
  namespaces: string[];
  providersNamesFilter: { text: string; value: string }[];
  hasCreatePermission: boolean;
  // Whether the providers list holds every installed provider: the server
  // drops those the user may not read, so an empty list may hide some.
  providersListComplete: boolean;
  canAddCluster: boolean;
  hasAuthorizationError: boolean;
};

// Coordinates the four async sources this page depends on (namespaces,
// instances, providers, RBAC), all served by core, into a single readiness +
// decision. The rule: never surface a branch until the data that branch needs
// has settled, so the page transitions straight from a neutral skeleton to its
// final form instead of flashing partial/stale states.
export const useDatabasesView = (): DatabasesView => {
  const cluster = useClusterName();
  const namespaceVisibility = useOperationReview({
    operation: 'listNamespaces',
    params: { cluster },
  });
  const providerVisibility = useOperationReview({
    operation: 'listProviders',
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
  const instancesLoading = instancesResults.some(
    (result) => result.queryResult.isLoading
  );
  // True once every instances query has completed a fetch since this mount.
  // On remount the cache may hold a now-stale empty list (e.g. right after
  // creating a DB in the wizard); waiting for the mount refetch avoids briefly
  // showing the empty state before the freshly created row arrives.
  const instancesFetchedAfterMount = instancesResults.every(
    (result) => result.queryResult.isFetchedAfterMount
  );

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
  if (
    instancesLoading ||
    namespaceVisibility.isLoading ||
    readReview.isLoading ||
    createReview.isLoading
  ) {
    state = { status: 'loading' };
  } else if (instancesResults.some((result) => result.queryResult.isError)) {
    state = { status: 'error' };
  } else if (rows.length > 0) {
    state = { status: 'table', rows };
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
    // empty state needs to pick its final form (providers list, RBAC) has
    // resolved and a fresh instances fetch has confirmed the list is genuinely
    // empty rather than a stale pre-create cache. It never waits on a plugin.
    !instancesFetchedAfterMount ||
    loadingProviders ||
    providerVisibility.isLoading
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
    providersListComplete: providerVisibility.scope === 'all',
    canAddCluster,
    hasAuthorizationError:
      readReview.isError || createReview.isError || namespaceVisibility.isError,
  };
};

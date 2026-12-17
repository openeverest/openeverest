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

import { useQueries, useQuery } from '@tanstack/react-query';
import {
  getMonitoringDestinationFn,
  getMonitoringDestinationsFn,
} from 'api/monitoring-destinations';
import {
  isOperationReviewAvailable,
  useOperationReview,
} from 'hooks/api/self-access-reviews/useOperationReview';
import { useClusterName } from 'hooks/api/useClusterName';
import {
  MonitoringDestination,
  MonitoringDestinationList,
} from 'shared-types/monitoring-destinations.types';
import { PerconaQueryOptions } from 'shared-types/query.types';

export const MONITORING_DESTINATIONS_QUERY_KEY = 'monitoring-destinations';

export const getMonitoringDestinationsQueryKey = (
  cluster: string,
  namespace: string
) => [MONITORING_DESTINATIONS_QUERY_KEY, cluster, namespace] as const;

export const getMonitoringDestinationQueryKey = (
  cluster: string,
  namespace: string,
  name: string
) => [MONITORING_DESTINATIONS_QUERY_KEY, cluster, namespace, name] as const;

const DESTINATIONS_REFETCH_INTERVAL = 10 * 1000;

export const useMonitoringDestinations = (
  namespace: string,
  options?: PerconaQueryOptions<
    MonitoringDestinationList,
    unknown,
    MonitoringDestination[]
  >
) => {
  const cluster = useClusterName();
  const review = useOperationReview({
    operation: 'listMonitoringDestinations',
    params: { cluster, namespace },
  });
  const canRead = isOperationReviewAvailable(review) || review.isError;

  const query = useQuery<
    MonitoringDestinationList,
    unknown,
    MonitoringDestination[]
  >({
    queryKey: getMonitoringDestinationsQueryKey(cluster, namespace),
    queryFn: () => getMonitoringDestinationsFn(cluster, namespace),
    select: canRead ? ({ items = [] }) => items : () => [],
    ...options,
    enabled: (options?.enabled ?? true) && canRead && !!namespace,
  });
  return {
    ...query,
    data: canRead ? query.data : undefined,
    isLoading: query.isLoading || review.isLoading,
  };
};

// The destinations of each namespace, refreshed to follow their status.
export const useMonitoringDestinationsForNamespaces = (
  namespaces: string[]
) => {
  const cluster = useClusterName();

  return useQueries({
    queries: namespaces.map((namespace) => ({
      queryKey: getMonitoringDestinationsQueryKey(cluster, namespace),
      queryFn: () => getMonitoringDestinationsFn(cluster, namespace),
      select: ({ items = [] }: MonitoringDestinationList) => items,
      refetchInterval: DESTINATIONS_REFETCH_INTERVAL,
    })),
  });
};

export const useMonitoringDestination = (
  namespace: string,
  name: string,
  options?: PerconaQueryOptions<MonitoringDestination>
) => {
  const cluster = useClusterName();
  const review = useOperationReview(
    {
      operation: 'getMonitoringDestination',
      params: { cluster, namespace, name },
    },
    { enabled: Boolean(namespace && name) }
  );
  const canRead = review.isAllowed || review.isError;

  const query = useQuery<MonitoringDestination>({
    queryKey: getMonitoringDestinationQueryKey(cluster, namespace, name),
    queryFn: () => getMonitoringDestinationFn(cluster, namespace, name),
    ...options,
    enabled: (options?.enabled ?? true) && !!namespace && !!name && canRead,
  });
  return {
    ...query,
    data: canRead ? query.data : undefined,
    isLoading: query.isLoading || review.isLoading,
  };
};

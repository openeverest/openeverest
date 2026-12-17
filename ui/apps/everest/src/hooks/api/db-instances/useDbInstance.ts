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

import { getDbInstanceFn } from 'api/instanceApi';
import { useReviewedQuery } from 'hooks/api/self-access-reviews/useReviewedQuery';
import { PerconaQueryOptions } from 'shared-types/query.types';
import { GetDbInstancePayload, Instance } from 'shared-types/api.types';

export const DB_INSTANCE_QUERY_KEY = 'instance';

export const getDbInstanceQueryKey = (
  namespace: string,
  instanceName: string,
  clusterName: string
) => [DB_INSTANCE_QUERY_KEY, namespace, clusterName, instanceName] as const;

export const useDbInstance = (
  namespace: string,
  instanceName: string,
  options?: PerconaQueryOptions<GetDbInstancePayload, unknown, Instance>
) => {
  const clusterName = 'main';
  const query = useReviewedQuery<GetDbInstancePayload, unknown, Instance>(
    {
      operation: 'getInstance',
      params: { cluster: clusterName, namespace, instance: instanceName },
    },
    {
      queryKey: getDbInstanceQueryKey(namespace, instanceName, clusterName),
      queryFn: () => getDbInstanceFn(clusterName, namespace, instanceName),
      ...options,
      enabled: (options?.enabled ?? true) && Boolean(namespace && instanceName),
    },
    { reviewEnabled: Boolean(namespace && instanceName) }
  );

  return {
    ...query,
    authorizationLoading: query.review.isLoading,
    authorizationDenied: query.review.isDenied,
  };
};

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
  QueryClient,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query';
import { patchDbInstanceFn } from 'api/instanceApi';
import { useClusterName } from 'hooks/api/useClusterName';
import { Instance } from 'shared-types/api.types';
import { getDbInstanceQueryKey } from './useDbInstance';
import { getDbInstancesQueryKey } from './useDbInstanceList';

export interface InstanceRef {
  namespace: string;
  instanceName: string;
}

// Called however long the request takes, also once its caller is unmounted.
export interface MaintenanceMutationCallbacks {
  onSuccess?: () => void;
  onError?: (error: Error) => void;
}

export const setMaintenanceApproval = (
  clusterName: string,
  { namespace, instanceName }: InstanceRef,
  approved: string
) =>
  patchDbInstanceFn(clusterName, namespace, instanceName, {
    spec: { maintenance: { approved } },
  });

// The details page reads the patched Instance at once; the list of its
// namespace refetches.
export const storePatchedInstance = (
  queryClient: QueryClient,
  clusterName: string,
  { namespace, instanceName }: InstanceRef,
  instance: Instance
) => {
  queryClient.setQueryData(
    getDbInstanceQueryKey(namespace, instanceName, clusterName),
    instance
  );
  return queryClient.invalidateQueries({
    queryKey: getDbInstancesQueryKey(namespace, clusterName),
  });
};

// Approves one held action by writing its token into
// spec.maintenance.approved.
export const useApproveMaintenance = (
  instance: InstanceRef,
  { onSuccess, onError }: MaintenanceMutationCallbacks = {}
) => {
  const clusterName = useClusterName();
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: (token: string) =>
      setMaintenanceApproval(clusterName, instance, token),
    onSuccess: (patched) => {
      onSuccess?.();
      return storePatchedInstance(queryClient, clusterName, instance, patched);
    },
    onError,
  });
};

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

import { useMutation, useQueryClient } from '@tanstack/react-query';
import { getDbInstanceFn } from 'api/instanceApi';
import { useClusterName } from 'hooks/api/useClusterName';
import { MaintenanceRetryPlan } from 'shared-types/instance-maintenance.types';
import {
  InstanceRef,
  MaintenanceMutationCallbacks,
  setMaintenanceApproval,
  storePatchedInstance,
} from './useApproveMaintenance';

export const OBSERVED_POLL_INTERVAL_MS = 1000;
export const OBSERVED_TIMEOUT_MS = 60 * 1000;

export class MaintenanceRetryTimeoutError extends Error {}

const wait = (ms: number) =>
  new Promise<void>((resolve) => {
    setTimeout(resolve, ms);
  });

const waitUntilObserved = async (
  clusterName: string,
  { namespace, instanceName }: InstanceRef,
  generation: number
) => {
  const deadline = Date.now() + OBSERVED_TIMEOUT_MS;

  while (Date.now() < deadline) {
    const instance = await getDbInstanceFn(
      clusterName,
      namespace,
      instanceName
    );
    if ((instance.status?.observedGeneration ?? 0) >= generation) {
      return;
    }
    await wait(OBSERVED_POLL_INTERVAL_MS);
  }

  throw new MaintenanceRetryTimeoutError();
};

// Re-arms the retries of an action whose retries are exhausted. The runtime
// re-arms them when spec.maintenance.approved changes, as it observes it:
// clearing and re-setting the token in one go could pass unseen. The API has
// no retry signal yet; when it gets one, only this hook changes.
//
// If the second write never happens, the approval stays cleared and the
// action waits for approval again: nothing restarts by surprise.
export const useRetryMaintenance = (
  instance: InstanceRef,
  { onSuccess, onError }: MaintenanceMutationCallbacks = {}
) => {
  const clusterName = useClusterName();
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (plan: MaintenanceRetryPlan) => {
      if (plan.kind === 'reapprove') {
        const cleared = await setMaintenanceApproval(clusterName, instance, '');
        await waitUntilObserved(
          clusterName,
          instance,
          cleared.metadata?.generation ?? 0
        );
      }
      return setMaintenanceApproval(clusterName, instance, plan.token);
    },
    onSuccess: (patched) => {
      onSuccess?.();
      return storePatchedInstance(queryClient, clusterName, instance, patched);
    },
    onError,
  });
};

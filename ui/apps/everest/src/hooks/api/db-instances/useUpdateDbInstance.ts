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

import { AxiosError } from 'axios';
import { useRef } from 'react';
import {
  MutateOptions,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query';
import { enqueueSnackbar } from 'notistack';
import { updateDbInstanceFn } from 'api/instanceApi';
import { Instance } from 'shared-types/api.types';
import { getDbInstanceQueryKey, useDbInstance } from './useDbInstance';

const UPDATE_RETRY_TIMEOUT_MS = 5000;
const UPDATE_RETRY_DELAY_MS = 200;

type UpdateMutationOptions = MutateOptions<
  Instance,
  AxiosError<unknown, unknown>,
  Instance,
  unknown
> & {
  suppressForbiddenNotifications?: boolean;
};

// TODO change to global use of cluster name during implementing multicluster feature
const CLUSTER_NAME = 'main';

export const updateDbInstance = (
  namespace: string,
  instanceName: string,
  data: Instance,
  suppressForbiddenNotifications = false
) =>
  updateDbInstanceFn(CLUSTER_NAME, namespace, instanceName, data, {
    // A 409 here is a resourceVersion conflict this hook retries with a fresh
    // copy, so suppress the interceptor's generic error toast for the transient
    // conflict and let the retry own the UX.
    disableNotifications: (e) => {
      const status = e.response?.status ?? e.status;
      return (
        status === 409 || (suppressForbiddenNotifications && status === 403)
      );
    },
  });
// TODO check cron converter during backups implementation

export const useUpdateDbInstanceWithConflictRetry = (
  oldInstanceData: Instance,
  mutationOptions?: UpdateMutationOptions
) => {
  const {
    onSuccess: ownOnSuccess = () => {},
    onError: ownOnError = () => {},
    suppressForbiddenNotifications = false,
    ...restMutationOptions
  } = mutationOptions || {};

  // Instance metadata is typed as Record<string, never> in the generated types,
  // but at runtime it contains standard Kubernetes fields.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const meta = oldInstanceData.metadata as any;
  const instanceName: string = meta?.name ?? '';
  const namespace: string = meta?.namespace ?? '';

  const queryClient = useQueryClient();
  const watchStartTime = useRef<number | null>(null);
  const dataToBeSent = useRef<Instance | null>(null);

  const { refetch } = useDbInstance(namespace, instanceName, {
    enabled: false,
  });

  const mutationMethods = useMutation<Instance, AxiosError, Instance, unknown>({
    mutationFn: (instance: Instance) => {
      dataToBeSent.current = instance;
      return updateDbInstance(
        namespace,
        instanceName,
        instance,
        suppressForbiddenNotifications
      );
    },
    onError: async (error, vars, ctx) => {
      const status = error.response?.status ?? error.status;

      if (status === 409) {
        if (watchStartTime.current === null) {
          watchStartTime.current = Date.now();
        }

        const timeDiff = Date.now() - watchStartTime.current;

        if (timeDiff > UPDATE_RETRY_TIMEOUT_MS) {
          enqueueSnackbar(
            'There is a conflict with the current object definition.',
            { variant: 'error' }
          );
          ownOnError?.(error, vars, ctx);
          watchStartTime.current = null;
          return;
        }

        return new Promise<void>((resolve) =>
          setTimeout(async () => {
            const { data: freshInstance } = await refetch();

            if (freshInstance) {
              // eslint-disable-next-line @typescript-eslint/no-explicit-any
              const freshMeta = freshInstance.metadata as any;
              const { resourceVersion } = freshMeta;

              resolve();
              mutationMethods.mutate({
                ...dataToBeSent.current!,
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                metadata: { ...freshMeta, resourceVersion } as any,
              });
            } else {
              watchStartTime.current = null;
              ownOnError?.(error, vars, ctx);
              resolve();
            }
          }, UPDATE_RETRY_DELAY_MS)
        );
      }

      ownOnError?.(error, vars, ctx);
      return;
    },
    onSuccess: (data, vars, ctx) => {
      watchStartTime.current = null;
      queryClient.setQueryData<Instance>(
        getDbInstanceQueryKey(namespace, instanceName, CLUSTER_NAME),
        () => data
      );
      ownOnSuccess?.(data, vars, ctx);
    },
    ...restMutationOptions,
  });

  return mutationMethods;
};

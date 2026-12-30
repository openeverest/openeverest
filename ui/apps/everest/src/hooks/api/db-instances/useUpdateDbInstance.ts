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

import { AxiosError, isAxiosError } from 'axios';
import {
  MutateOptions,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query';
import { enqueueSnackbar } from 'notistack';
import {
  getByPath,
  isEmptyFieldValue,
} from 'components/ui-generator/utils/object-path';
import { getDbInstanceFn, updateDbInstanceFn } from 'api/instanceApi';
import { Instance } from 'shared-types/api.types';
import { getUnsizedStorages, withSizes } from 'utils/provisioned-storage';
import { rebaseEdits } from 'utils/rebase-edits/rebase-edits';
import { InstanceConflictError } from './instance-conflict-error';
import { getDbInstanceQueryKey } from './useDbInstance';
import { Messages } from './useUpdateDbInstance.messages';

const UPDATE_RETRY_TIMEOUT_MS = 5000;
const UPDATE_RETRY_DELAY_MS = 200;

interface InstanceEdit {
  base: Instance;
  edited: Instance;
}

type UpdateError = AxiosError | InstanceConflictError;

// For a form that shows the refusal itself.
interface SuppressedNotifications {
  suppressForbiddenNotifications?: boolean;
  suppressInvalidNotifications?: boolean;
}

type UpdateMutationOptions = MutateOptions<
  Instance,
  UpdateError,
  InstanceEdit
> &
  SuppressedNotifications & {
    // For a form that shows the InstanceConflictError itself.
    suppressConflictNotifications?: boolean;
  };

// TODO change to global use of cluster name during implementing multicluster feature
const CLUSTER_NAME = 'main';

export const updateDbInstance = (
  namespace: string,
  instanceName: string,
  data: Instance,
  {
    suppressForbiddenNotifications = false,
    suppressInvalidNotifications = false,
  }: SuppressedNotifications = {}
) =>
  updateDbInstanceFn(CLUSTER_NAME, namespace, instanceName, data, {
    // The retry owns 409. Forms that can render structured 403/422 responses
    // suppress the interceptor's duplicate generic toast.
    disableNotifications: (e) => {
      const status = e.response?.status ?? e.status;
      return (
        status === 409 ||
        (suppressForbiddenNotifications && status === 403) ||
        (suppressInvalidNotifications && status === 422)
      );
    },
  });
// TODO check cron converter during backups implementation

const isConflict = (error: unknown) =>
  isAxiosError(error) && (error.response?.status ?? error.status) === 409;

// A 409 also comes from a status update, so the edit goes again on top of the
// latest Instance. It is refused only where somebody else changed the same value.
const saveInstanceEdit = async (
  { base, edited }: InstanceEdit,
  save: (instance: Instance) => Promise<Instance>,
  getLatest: () => Promise<Instance>
): Promise<Instance> => {
  const deadline = Date.now() + UPDATE_RETRY_TIMEOUT_MS;
  let toSave = edited;
  for (;;) {
    try {
      return await save(toSave);
    } catch (error) {
      if (!isConflict(error) || Date.now() > deadline) {
        throw error;
      }
      await new Promise((resolve) =>
        setTimeout(resolve, UPDATE_RETRY_DELAY_MS)
      );
      const latest = await getLatest();
      const { rebased, conflicts } = rebaseEdits({ base, edited, latest });
      if (conflicts.length > 0) {
        throw new InstanceConflictError(latest, conflicts);
      }
      toSave = rebased;
    }
  }
};

// `instance` is what the edit starts from: only what differs from it is written
// over a newer version. A form that stays open must pass the Instance it was
// opened with, not the polled one its fields no longer match.
// A storage without a size is saved with the size its volumes have, whatever
// the edit is about: the provider would apply none of it otherwise. A size the
// edit removed isn't put back: the API answers for that.
export const useUpdateDbInstanceWithConflictRetry = (
  instance: Instance,
  mutationOptions?: UpdateMutationOptions
) => {
  const {
    onSuccess: ownOnSuccess,
    onError: ownOnError,
    suppressForbiddenNotifications = false,
    suppressInvalidNotifications = false,
    suppressConflictNotifications = false,
    ...restMutationOptions
  } = mutationOptions || {};

  const instanceName = instance.metadata?.name ?? '';
  const namespace = instance.metadata?.namespace ?? '';
  const queryKey = getDbInstanceQueryKey(namespace, instanceName, CLUSTER_NAME);

  const queryClient = useQueryClient();

  const {
    mutate: mutateEdit,
    isPending,
    error,
    reset,
  } = useMutation<Instance, UpdateError, InstanceEdit>({
    mutationFn: (edit) =>
      saveInstanceEdit(
        edit,
        async (toSave) => {
          const unsizedStorages = getUnsizedStorages(toSave).filter(
            ({ path }) => isEmptyFieldValue(getByPath(edit.base, path))
          );
          const saved = await updateDbInstance(
            namespace,
            instanceName,
            withSizes(toSave, unsizedStorages),
            { suppressForbiddenNotifications, suppressInvalidNotifications }
          );
          if (unsizedStorages.length > 0) {
            enqueueSnackbar(Messages.sizesRecorded(unsizedStorages), {
              variant: 'info',
            });
          }
          return saved;
        },
        () => getDbInstanceFn(CLUSTER_NAME, namespace, instanceName)
      ),
    onError: (error, vars, ctx) => {
      const isRefused = error instanceof InstanceConflictError;
      if (isRefused || isConflict(error)) {
        if (!isRefused || !suppressConflictNotifications) {
          enqueueSnackbar(Messages.conflict, { variant: 'error' });
        }
        queryClient.invalidateQueries({ queryKey });
      }
      ownOnError?.(error, vars, ctx);
    },
    onSuccess: (data, vars, ctx) => {
      queryClient.setQueryData<Instance>(queryKey, () => data);
      ownOnSuccess?.(data, vars, ctx);
    },
    ...restMutationOptions,
  });

  const mutate = (
    edited: Instance,
    options?: MutateOptions<Instance, UpdateError, InstanceEdit>
  ) => mutateEdit({ base: instance, edited }, options);

  return { mutate, isPending, error, reset };
};

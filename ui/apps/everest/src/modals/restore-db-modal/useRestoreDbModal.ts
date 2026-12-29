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
import { useNavigate } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import { enqueueSnackbar } from 'notistack';
import { useBackupsList } from 'hooks/api/backups/useBackups';
import { useDbInstance } from 'hooks/api/db-instances';
import {
  getRestoresListQueryKey,
  useCreateInstanceRestore,
} from 'hooks/api/restores/useInstanceRestores';
import {
  isOperationReviewAvailable,
  useOperationReviews,
} from 'hooks/api/self-access-reviews';
import { useClusterName } from 'hooks/api/useClusterName';
import type { OperationReviewRequest } from 'api/self-access-reviews';
import { BackupStatus } from 'shared-types/backups.types';
import {
  defaultValues,
  RestoreDbFields,
  RestoreDbFormData,
  schema,
} from './restore-db-modal-schema';
import { Messages } from './restore-db-modal.messages';
import {
  RestorableBackupOption,
  RestorePitrStorageOption,
} from './restore-db-modal.types';
import {
  getBackupName,
  getMetadataCreationTimestamp,
  getSafeTimeValue,
} from './restore-db-modal.utils';
import { resolvePitrWindow } from 'utils/pitr';
import { resolveRestoreAction } from './resolve-restore-action';
import { buildRestoreNavigationRouteState } from 'pages/database-form/restore-navigation-state';

interface UseRestoreDbModalParams {
  instanceName: string;
  namespace: string;
  isNewClusterMode: boolean;
  preselectedBackupName?: string;
  closeModal: () => void;
}

export const useRestoreDbModal = ({
  instanceName,
  namespace,
  isNewClusterMode,
  preselectedBackupName,
  closeModal,
}: UseRestoreDbModalParams) => {
  const clusterName = useClusterName();
  const queryClient = useQueryClient();
  const navigate = useNavigate();

  const { data: backups = [], isLoading: isBackupsLoading } = useBackupsList(
    clusterName,
    namespace,
    instanceName,
    { enabled: !!instanceName }
  );

  const { data: instance, isLoading: isInstanceLoading } = useDbInstance(
    namespace,
    instanceName,
    {
      enabled: !!instanceName,
    }
  );

  // PITR candidates come from instance status. The backend still authorizes
  // backup-storages:read at restore time (#3310), so the UI must hide storages
  // the caller cannot read before they submit (#3470).
  const pitrCandidateStorages = useMemo(
    () =>
      (instance?.status?.backup?.storages ?? []).filter(
        (storage) => storage.pitr
      ),
    [instance]
  );
  const storageReviews = useOperationReviews(
    pitrCandidateStorages.map<OperationReviewRequest>((storage) => ({
      operation: 'getBackupStorage',
      params: { cluster: clusterName, namespace, name: storage.name },
    }))
  );
  const isPermissionsLoading = storageReviews.some(
    (review) => review.isLoading
  );

  // A failed review is unknown, not denied: the storage stays offered and the
  // backend still enforces the read when the restore is submitted.
  const readableStorageNames = pitrCandidateStorages
    .filter((_, index) => {
      const review = storageReviews[index];
      return review && (isOperationReviewAvailable(review) || review.isError);
    })
    .map((storage) => storage.name);
  // The reviews array is new on every render; keying on the names keeps
  // pitrStorages, and the schema built from it, stable between reviews.
  const readableStorageNamesKey = readableStorageNames.join('\0');

  const pitrStorages = useMemo<RestorePitrStorageOption[]>(() => {
    const readable = new Set(
      readableStorageNamesKey ? readableStorageNamesKey.split('\0') : []
    );
    return pitrCandidateStorages
      .filter((storage) => readable.has(storage.name))
      .map((storage) => ({
        name: storage.name,
        window: resolvePitrWindow(storage.pitr),
      }));
  }, [pitrCandidateStorages, readableStorageNamesKey]);

  // Hide only after permissions settle: while the check catches up to new
  // candidates, pitrStorages is briefly empty and would flash the option away.
  const isPitrHiddenByPermissions =
    !isPermissionsLoading &&
    pitrCandidateStorages.length > 0 &&
    pitrStorages.length === 0;

  const succeededBackups = useMemo<RestorableBackupOption[]>(
    () =>
      backups
        .filter((backup) => backup.status?.state === BackupStatus.SUCCEEDED)
        .map((backup) => ({
          name: getBackupName(backup),
          startedAt:
            backup.status?.startedAt ?? getMetadataCreationTimestamp(backup),
          storageName: backup.spec?.storageRef?.name,
        }))
        .filter((backup) => !!backup.name)
        .sort(
          (a, b) =>
            getSafeTimeValue(b.startedAt) - getSafeTimeValue(a.startedAt)
        ),
    [backups]
  );

  const restoreSchema = useMemo(() => schema(pitrStorages), [pitrStorages]);

  // Preselect the backup the restore was launched from, mirroring V1.
  const formDefaultValues = useMemo(
    () => ({
      ...defaultValues,
      [RestoreDbFields.backupName]: preselectedBackupName ?? '',
    }),
    [preselectedBackupName]
  );

  const { mutate: createRestore, isPending: submitting } =
    useCreateInstanceRestore(clusterName, namespace);

  const onSubmit = (data: RestoreDbFormData) => {
    const action = resolveRestoreAction(data, {
      instanceName,
      isNewClusterMode,
      pitrStorages,
      succeededBackups,
    });

    if (action.kind === 'navigate-new') {
      closeModal();
      navigate('/instances/new', {
        state: buildRestoreNavigationRouteState(
          instanceName,
          namespace,
          action.dataSource
        ),
      });
      return;
    }

    if (action.kind === 'restore') {
      createRestore(action.variables, {
        onSuccess: () => {
          queryClient.invalidateQueries({
            queryKey: getRestoresListQueryKey(
              clusterName,
              namespace,
              instanceName
            ),
          });
          enqueueSnackbar(Messages.restoreStarted, { variant: 'success' });
          closeModal();
        },
      });
    }
  };

  return {
    // Wait for the instance too: from the list view it is often uncached, and
    // painting before it arrives makes hide/show flicker once candidates land.
    isLoading: isBackupsLoading || isInstanceLoading || isPermissionsLoading,
    isPitrHiddenByPermissions,
    succeededBackups,
    pitrStorages,
    submitting,
    restoreSchema,
    formDefaultValues,
    onSubmit,
  };
};

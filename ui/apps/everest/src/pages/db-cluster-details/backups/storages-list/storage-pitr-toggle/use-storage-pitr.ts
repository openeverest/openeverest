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

import { useContext } from 'react';
import {
  useActiveBackupClass,
  useBackupClassUiSchema,
} from 'hooks/api/backup-classes/useBackupClasses';
import { useBackupsList } from 'hooks/api/backups/useBackups';
import { useUpdateDbInstanceWithConflictRetry } from 'hooks/api/db-instances/useUpdateDbInstance';
import { useOperationReview } from 'hooks/api/self-access-reviews';
import { useClusterName } from 'hooks/api/useClusterName';
import { ScheduleModalContext } from '../../backups.context';
import { InstanceBackupStorage } from '../../backups.types';
import {
  isStorageUnusedWithoutPitr,
  withBackupStorages,
} from '../../backups.utils';
import {
  buildPitrPayload,
  countPitrEnabledStorages,
  getPitrBlockReason,
  withStoragePitr,
} from '../../pitr.utils';
import { Messages } from './storage-pitr-toggle.messages';

export const useStoragePitr = (storage: InstanceBackupStorage) => {
  const { instance } = useContext(ScheduleModalContext);
  const activeClass = useActiveBackupClass(instance);
  const providerManaged = activeClass?.spec?.providerManaged;
  const { sections } = useBackupClassUiSchema(activeClass);
  const hasSchema = !!sections?.pitr;

  const cluster = useClusterName();
  const { isAllowed: canUpdate } = useOperationReview(
    {
      operation: 'updateInstance',
      params: {
        cluster,
        namespace: instance.metadata?.namespace,
        instance: instance.metadata?.name,
      },
    },
    { enabled: Boolean(instance.metadata?.name) }
  );

  const storages = instance.spec?.backup?.storages ?? [];
  const enabled = storage.pitr?.enabled ?? false;
  const supported = providerManaged?.supportsPITR ?? false;

  const maxPitrStorages = providerManaged?.limits?.maxPITREnabledStorages;

  // The only hard block on enabling is the per-provider storage limit; a
  // missing update permission blocks both directions. A missing backup is a
  // non-blocking warning surfaced by StoragesList, not a disabled state here.
  const blockReason = getPitrBlockReason({
    enabledCount: countPitrEnabledStorages(storages),
    maxEnabled: maxPitrStorages,
    storageEnabled: enabled,
  });
  const blockedReason =
    blockReason === 'limit-reached' && maxPitrStorages != null
      ? Messages.limitReached(maxPitrStorages)
      : undefined;
  const reason = canUpdate ? blockedReason : Messages.noPermission;

  const { mutate: updateInstance, isPending } =
    useUpdateDbInstanceWithConflictRetry(instance);

  const { data: backups } = useBackupsList(
    cluster,
    instance.metadata?.namespace ?? '',
    instance.metadata?.name ?? ''
  );
  const disablingRemovesStorage = isStorageUnusedWithoutPitr(
    instance,
    storage,
    backups
  );

  const enable = () =>
    updateInstance(
      withStoragePitr(
        instance,
        storage.storageRef.name,
        buildPitrPayload(storage.pitr, { enabled: true })
      )
    );

  const disable = () =>
    updateInstance(
      disablingRemovesStorage
        ? withBackupStorages(
            instance,
            storages.filter(
              ({ storageRef }) => storageRef.name !== storage.storageRef.name
            )
          )
        : withStoragePitr(
            instance,
            storage.storageRef.name,
            buildPitrPayload(storage.pitr, { enabled: false })
          )
    );

  return {
    visible: supported,
    enabled,
    disabled: reason !== undefined || isPending,
    reason,
    showConfig: hasSchema,
    configDisabled: !enabled || !canUpdate,
    activeClass,
    disablingRemovesStorage,
    enable,
    disable,
  };
};

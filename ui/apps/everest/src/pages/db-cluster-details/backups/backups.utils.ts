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

import { FlattenedSchedule } from 'components/schedule-form-dialog/schedule-form-dialog-context/schedule-form-dialog-context.types';
import { Instance } from 'shared-types/api.types';
import { Backup, BackupStatus } from 'shared-types/backups.types';
import { scheduleToApi } from 'utils/backup-schedules';
import { InstanceBackupStorage } from './backups.types';

export const applySchedulesToStorages = (
  instance: Instance,
  schedules: FlattenedSchedule[]
): NonNullable<
  NonNullable<NonNullable<Instance['spec']>['backup']>['storages']
> => {
  const existingStorages = instance.spec?.backup?.storages ?? [];
  return existingStorages.map((storage) => ({
    ...storage,
    schedules: schedules
      .filter((s) => s.storageName === (storage.storageRef.name ?? ''))
      .map(scheduleToApi),
  }));
};

/**
 * Removes storage entries from the instance that have no schedules,
 * no active Backup CRs referencing them, and PITR turned off.
 */
export const removeUnusedStorages = (
  storages: NonNullable<
    NonNullable<NonNullable<Instance['spec']>['backup']>['storages']
  >,
  activeBackups: Backup[]
) =>
  storages.filter((storage) => {
    const hasSchedules = (storage.schedules ?? []).length > 0;
    const hasBackups = activeBackups.some(
      (b) => b.spec?.storageRef?.name === storage.storageRef.name
    );
    const hasPitr = storage.pitr?.enabled ?? false;
    return hasSchedules || hasBackups || hasPitr;
  });

// Backup settings with no storage and no volume snapshots configure nothing,
// so they are dropped along with the last storage.
export const withBackupStorages = (
  instance: Instance,
  storages: InstanceBackupStorage[]
): Instance => {
  const backup = instance.spec?.backup;
  return backup
    ? {
        ...instance,
        spec: {
          ...instance.spec,
          backup:
            storages.length > 0 || backup.volumeSnapshot
              ? { ...backup, storages }
              : undefined,
        },
      }
    : instance;
};

/**
 * Whether turning PITR off leaves the storage unused. False while the backups
 * are unknown (not loaded, or not readable), and for an instance created from
 * a backup, which the API requires to keep its backup settings.
 */
export const isStorageUnusedWithoutPitr = (
  instance: Instance,
  storage: InstanceBackupStorage,
  backups: Backup[] | undefined
): boolean =>
  backups !== undefined &&
  !instance.spec?.dataSource &&
  removeUnusedStorages([{ ...storage, pitr: undefined }], backups).length === 0;

// PITR replays logs on top of a full backup in the same storage, so deleting
// the last successful one leaves PITR on but nothing to restore from.
export const isLastPitrBaseBackup = (
  instance: Instance,
  backups: Backup[],
  backupName: string
): boolean => {
  const succeeded = backups.filter(
    (backup) => backup.status?.state === BackupStatus.SUCCEEDED
  );
  const storageName = succeeded.find(
    (backup) => backup.metadata?.name === backupName
  )?.spec.storageRef?.name;
  const hasPitr = instance.spec?.backup?.storages?.some(
    (storage) =>
      storage.storageRef.name === storageName && storage.pitr?.enabled
  );
  return (
    !!storageName &&
    !!hasPitr &&
    !succeeded.some(
      (backup) =>
        backup.metadata?.name !== backupName &&
        backup.spec.storageRef?.name === storageName
    )
  );
};

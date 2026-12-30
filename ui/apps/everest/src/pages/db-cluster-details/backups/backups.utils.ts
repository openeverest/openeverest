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
import {
  Backup,
  BackupStatus,
  getBackupState,
} from 'shared-types/backups.types';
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
 * Saves the storages and turns backups on. Adding a schedule means the user
 * wants backups, and a provider can leave `enabled: false` behind (PostgreSQL
 * does when it prunes its last storage): copying it would save a schedule that
 * never runs.
 */
export const withBackupStorages = (
  instance: Instance,
  classRefName: string,
  storages: InstanceBackupStorage[]
): Instance => ({
  ...instance,
  spec: {
    ...instance.spec,
    backup: {
      ...instance.spec?.backup,
      classRef: { name: classRefName },
      enabled: true,
      storages,
    },
  },
});

// The deletion timestamp is set first, the state follows.
const isBeingDeleted = (backup: Backup): boolean =>
  !!backup.metadata?.deletionTimestamp ||
  getBackupState(backup) === BackupStatus.DELETING;

// Deleting a backup along with its data needs the storage until the data is
// gone: without it the MongoDB operator never finishes, and the data stays.
const needsStorage = (backup: Backup): boolean =>
  !isBeingDeleted(backup) || backup.spec.deletionPolicy !== 'Retain';

/**
 * Removes storage entries from the instance that have no schedules, no Backup
 * CRs that still need them, and PITR turned off.
 */
export const removeUnusedStorages = (
  storages: InstanceBackupStorage[],
  backups: Backup[]
): InstanceBackupStorage[] =>
  storages.filter((storage) => {
    const hasSchedules = (storage.schedules ?? []).length > 0;
    const hasBackups = backups.some(
      (backup) =>
        backup.spec?.storageRef?.name === storage.storageRef.name &&
        needsStorage(backup)
    );
    const hasPitr = storage.pitr?.enabled ?? false;
    return hasSchedules || hasBackups || hasPitr;
  });

/**
 * Drops the storages nothing uses any more. `removedStorageNames` lets the
 * confirmation dialog name exactly what `updatedInstance` leaves out.
 *
 * Nothing is dropped while the backups are unknown (not loaded, or not
 * readable), nor when that would leave an instance created from a backup with
 * no storage: the API requires it to keep backups turned on, and some providers
 * reject that without a storage.
 */
export const cleanUpStorages = (
  instance: Instance,
  storages: InstanceBackupStorage[],
  backups: Backup[] | undefined
): { updatedInstance: Instance; removedStorageNames: string[] } => {
  const inUse = backups ? removeUnusedStorages(storages, backups) : storages;
  const kept =
    inUse.length === 0 && instance.spec?.dataSource ? storages : inUse;
  const backup = instance.spec?.backup;
  // Backups turned on with no storage are an error for some providers, so the
  // settings go along with the last storage unless volume snapshots use them.
  const updatedBackup =
    backup && (kept.length > 0 || backup.volumeSnapshot)
      ? { ...backup, storages: kept }
      : undefined;

  return {
    updatedInstance: {
      ...instance,
      spec: { ...instance.spec, backup: updatedBackup },
    },
    removedStorageNames: storages
      .filter((storage) => !kept.includes(storage))
      .map(({ storageRef }) => storageRef.name),
  };
};

// PITR replays logs on top of a full backup in the same storage, so deleting
// the last successful one leaves PITR on but nothing to restore from.
export const isLastPitrBaseBackup = (
  instance: Instance,
  backups: Backup[],
  backupName: string
): boolean => {
  const succeeded = backups.filter(
    (backup) =>
      getBackupState(backup) === BackupStatus.SUCCEEDED &&
      !isBeingDeleted(backup)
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

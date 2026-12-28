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
  Backup,
  BackupStateFromAPI,
  BackupStatus,
} from 'shared-types/backups.types';
import { buildBackupInstance } from './__mocks__/backups-mocks';
import { InstanceBackupStorage } from './backups.types';
import { isLastPitrBaseBackup, removeUnusedStorages } from './backups.utils';

describe('removeUnusedStorages', () => {
  it('keeps a storage with PITR enabled and no schedules or backups', () => {
    const storages: InstanceBackupStorage[] = [
      { storageRef: { name: 's3-pitr' }, pitr: { enabled: true } },
    ];

    expect(removeUnusedStorages(storages, [])).toEqual(storages);
  });

  it.each([
    ['deletion timestamp', { deletionTimestamp: '2026-12-28T00:00:00Z' }, {}],
    ['state', {}, { state: BackupStatus.DELETING }],
  ])(
    'does not count a backup being deleted, told by its %s',
    (_, metadata, status) => {
      const storages: InstanceBackupStorage[] = [
        { storageRef: { name: 's3-main' } },
      ];
      const backup: Backup = {
        spec: {
          classRef: { name: 'pg' },
          origin: { type: 'Instance', instanceRef: { name: 'orders' } },
          storageRef: { name: 's3-main' },
        },
      };

      expect(removeUnusedStorages(storages, [backup])).toEqual(storages);
      expect(
        removeUnusedStorages(storages, [{ ...backup, metadata, status }])
      ).toEqual([]);
    }
  );

  it('removes a storage with PITR disabled and no schedules or backups', () => {
    const storages: InstanceBackupStorage[] = [
      { storageRef: { name: 's3-off' }, pitr: { enabled: false } },
      { storageRef: { name: 's3-unset' } },
    ];

    expect(removeUnusedStorages(storages, [])).toEqual([]);
  });
});

describe('isLastPitrBaseBackup', () => {
  const instance = buildBackupInstance([
    { storageRef: { name: 's3-pitr' }, pitr: { enabled: true } },
    { storageRef: { name: 's3-other' } },
  ]);
  const backup = (
    name: string,
    storageName: string,
    state: BackupStateFromAPI = 'Succeeded'
  ): Backup => ({
    metadata: { name },
    spec: {
      classRef: { name: 'pg' },
      origin: { type: 'Instance', instanceRef: { name: 'orders' } },
      storageRef: { name: storageName },
    },
    status: { state },
  });

  it('is true when only unfinished backups or other storages are left', () => {
    const backups = [
      backup('base', 's3-pitr'),
      backup('failed', 's3-pitr', 'Failed'),
      backup('deleting', 's3-pitr', 'Deleting'),
      backup('elsewhere', 's3-other'),
    ];

    expect(isLastPitrBaseBackup(instance, backups, 'base')).toBe(true);
  });

  it('is false while another successful backup is left on the storage', () => {
    const backups = [backup('old', 's3-pitr'), backup('new', 's3-pitr')];

    expect(isLastPitrBaseBackup(instance, backups, 'old')).toBe(false);
  });

  it('is false for a failed backup and for a storage with PITR off', () => {
    const backups = [
      backup('failed', 's3-pitr', 'Failed'),
      backup('no-pitr', 's3-other'),
    ];

    expect(isLastPitrBaseBackup(instance, backups, 'failed')).toBe(false);
    expect(isLastPitrBaseBackup(instance, backups, 'no-pitr')).toBe(false);
  });
});

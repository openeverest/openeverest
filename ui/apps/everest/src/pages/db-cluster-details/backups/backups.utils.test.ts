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

import { Backup, BackupStateFromAPI } from 'shared-types/backups.types';
import { buildBackupInstance } from './__mocks__/backups-mocks';
import { InstanceBackupStorage } from './backups.types';
import {
  isLastPitrBaseBackup,
  removeUnusedStorages,
  withBackupStorages,
} from './backups.utils';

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

describe('removeUnusedStorages', () => {
  it('keeps a storage with PITR enabled and no schedules or backups', () => {
    const storages: InstanceBackupStorage[] = [
      { storageRef: { name: 's3-pitr' }, pitr: { enabled: true } },
    ];

    expect(removeUnusedStorages(storages, [])).toEqual(storages);
  });

  describe('with a backup being deleted', () => {
    const storages: InstanceBackupStorage[] = [
      { storageRef: { name: 's3-main' } },
    ];
    const deleting = backup('old', 's3-main', 'Deleting');

    it.each([
      ['state', deleting],
      [
        'deletion timestamp',
        {
          ...backup('old', 's3-main'),
          metadata: { deletionTimestamp: '2026-12-28T00:00:00Z' },
        },
      ],
    ])(
      'removes the storage when the data is retained, told by its %s',
      (_, b) => {
        const retained: Backup = {
          ...b,
          spec: { ...b.spec, deletionPolicy: 'Retain' },
        };

        expect(removeUnusedStorages(storages, [retained])).toEqual([]);
      }
    );

    // An unset policy means Delete.
    it.each(['Delete', undefined] as const)(
      'keeps the storage until the data is gone when the policy is %s',
      (deletionPolicy) => {
        const purged: Backup = {
          ...deleting,
          spec: { ...deleting.spec, deletionPolicy },
        };

        expect(removeUnusedStorages(storages, [purged])).toEqual(storages);
      }
    );
  });

  it('removes a storage with PITR disabled and no schedules or backups', () => {
    const storages: InstanceBackupStorage[] = [
      { storageRef: { name: 's3-off' }, pitr: { enabled: false } },
      { storageRef: { name: 's3-unset' } },
    ];

    expect(removeUnusedStorages(storages, [])).toEqual([]);
  });
});

describe('withBackupStorages', () => {
  const storages: InstanceBackupStorage[] = [
    {
      storageRef: { name: 's3-main' },
      schedules: [{ name: 'daily', cron: '0 2 * * *', enabled: true }],
    },
  ];

  // PostgreSQL leaves backups turned off when it prunes its last storage.
  it('turns backups back on when the provider left them off', () => {
    const instance = buildBackupInstance([]);
    instance.spec!.backup!.enabled = false;

    const backup = withBackupStorages(instance, 'pg', storages).spec?.backup;

    expect(backup).toEqual({
      enabled: true,
      classRef: { name: 'pg' },
      storages,
    });
  });
});

describe('isLastPitrBaseBackup', () => {
  const instance = buildBackupInstance([
    { storageRef: { name: 's3-pitr' }, pitr: { enabled: true } },
    { storageRef: { name: 's3-other' } },
  ]);

  it('is true when only unfinished backups or other storages are left', () => {
    const backups = [
      backup('base', 's3-pitr'),
      backup('failed', 's3-pitr', 'Failed'),
      backup('deleting', 's3-pitr', 'Deleting'),
      {
        ...backup('just-deleted', 's3-pitr'),
        metadata: { deletionTimestamp: '2026-12-28T00:00:00Z' },
      },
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

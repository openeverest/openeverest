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

import { InstanceBackupStorage } from './backups.types';
import { removeUnusedStorages } from './backups.utils';

describe('removeUnusedStorages', () => {
  it('keeps a storage with PITR enabled and no schedules or backups', () => {
    const storages: InstanceBackupStorage[] = [
      { storageRef: { name: 's3-pitr' }, pitr: { enabled: true } },
    ];

    expect(removeUnusedStorages(storages, [])).toEqual(storages);
  });

  it('removes a storage with PITR disabled and no schedules or backups', () => {
    const storages: InstanceBackupStorage[] = [
      { storageRef: { name: 's3-off' }, pitr: { enabled: false } },
      { storageRef: { name: 's3-unset' } },
    ];

    expect(removeUnusedStorages(storages, [])).toEqual([]);
  });
});

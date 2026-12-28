// everest
// Copyright (C) 2023 Percona LLC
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

export const Messages = {
  noStoragesMessage:
    'To start using Backups, you need to add a backups storage first.',
  addStorage: 'Add storage',
  storagesRemoved: (storageNames: string[]) => {
    const names = storageNames.map((name) => `“${name}”`).join(', ');
    const [storages, themselves] =
      storageNames.length === 1
        ? ['Backup storage', 'storage itself is']
        : ['Backup storages', 'storages themselves are'];
    return `${storages} ${names} will no longer be used by this instance and will be removed from it. The instance may restart and be briefly unavailable. The ${themselves} not deleted.`;
  },
  scheduleDeleted: (name: string) =>
    `The schedule ${name} was deleted while you were editing it.`,
};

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
  limitReached: (max: number) =>
    `Maximum ${max} PITR-enabled storage${max > 1 ? 's' : ''} for this provider.`,
  noPermission: 'You do not have permission to change PITR for this instance.',
  recoveryWindow: (from: string, to: string) =>
    `Restorable range: ${from} – ${to}`,
  disable: {
    title: 'Disable PITR?',
    body: (storageName: string) =>
      `Point-in-time recovery for “${storageName}” will stop. Saved settings are kept.`,
    bodyStorageRemoved: (storageName: string) =>
      `Point-in-time recovery for “${storageName}” will stop. This instance has no backups or schedules on this storage, so it will also be removed from the instance along with its PITR settings. The storage itself is not deleted.`,
    confirm: 'Disable',
    cancel: 'Cancel',
  },
};

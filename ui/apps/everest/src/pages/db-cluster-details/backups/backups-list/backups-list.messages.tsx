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

// TODO: Re-enable when restore dialogs and PG limits are restored.
// import { PG_SLOTS_LIMIT } from 'consts';

export const Messages = {
  deleteDialog: {
    header: 'Delete backup',
    content: (backupName: string) => (
      <>
        Are you sure you want to permanently delete <b>{backupName}</b> backup?
      </>
    ),
    pitrUnavailable:
      'Point-in-time recovery will stay on, but you will not be able to use it until a new full backup completes.',
    alertMessage:
      'This action will permanently destroy your backup and you will not be able to recover it.',
    confirmButton: 'Delete',
    checkboxMessage: 'Delete backups storage data',
  },
  // TODO: Re-enable when restore dialogs are restored.
  // restoreDialog: {
  //   header: 'Restore to this database',
  //   content:
  //     'Are you sure you want to restore the selected backup? This will update your database to the selected instance.',
  //   submitButton: 'Restore',
  // },
  // restoreDialogToNewDb: {
  //   header: 'Create database from backup',
  //   content:
  //     'Are you sure you want to replicate the selected database? This will create an exact copy of the current instance.',
  //   submitButton: 'Create',
  // },
  noData: 'You currently do not have any backups. Create one to get started.',
  createBackup: 'Create backup',
  now: 'Now',
  schedule: 'Schedule',
  delete: 'Delete',
  restore: 'Restore',
  restoreToNewDb: 'Create new instance',
  // pgMaximum: (slotsInUse: number) =>
  //   `Note: There is a maximum of 3 backup schedules for PostgreSQL. You are using ${slotsInUse} out of ${PG_SLOTS_LIMIT} available storages.`,
};

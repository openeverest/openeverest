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

import { fireEvent, render, screen } from '@testing-library/react';
import { Instance } from 'shared-types/api.types';
import { WizardMode } from 'shared-types/wizard.types';
import { buildBackupInstance } from 'pages/db-cluster-details/backups/__mocks__/backups-mocks';
import { ScheduleModalContext } from '../../backups.context';
import { Messages as BackupMessages } from '../../backups.messages';
import ScheduledBackupsList from './scheduled-backups-list';

const { updateInstance, backupsList } = vi.hoisted(() => ({
  updateInstance: vi.fn(),
  backupsList: vi.fn(),
}));

vi.mock('hooks/api/db-instances/useUpdateDbInstance', () => ({
  useUpdateDbInstanceWithConflictRetry: () => ({
    mutate: updateInstance,
    isPending: false,
  }),
}));
vi.mock('hooks/api/backups/useBackups', () => ({
  useBackupsList: () => backupsList(),
}));
vi.mock('hooks/api/self-access-reviews', () => ({
  useOperationReview: () => ({ isAllowed: true, canOpenForm: true }),
}));

const schedule = { name: 'daily', cron: '0 2 * * *', enabled: true };
const storageRef = { name: 's1' };

const renderList = (storages: Parameters<typeof buildBackupInstance>[0]) =>
  render(
    <ScheduleModalContext.Provider
      value={{
        instance: buildBackupInstance(storages),
        mode: WizardMode.New,
        setMode: vi.fn(),
        selectedScheduleName: '',
        setSelectedScheduleName: vi.fn(),
        openScheduleModal: false,
        setOpenScheduleModal: vi.fn(),
        openOnDemandModal: false,
        setOpenOnDemandModal: vi.fn(),
      }}
    >
      <ScheduledBackupsList />
    </ScheduleModalContext.Provider>
  );

// Returns spec.backup as written to the Instance.
const deleteSchedule = (pitr?: { enabled: boolean }) => {
  renderList([{ storageRef, schedules: [schedule], pitr }]);
  fireEvent.click(screen.getByTestId('delete-schedule-button'));
  const notice = screen.queryByTestId('storage-removal-notice')?.textContent;
  fireEvent.click(screen.getByTestId('confirm-dialog-delete'));
  const updated: Instance = updateInstance.mock.calls[0][0];
  return { notice, backup: updated.spec?.backup };
};

describe('ScheduledBackupsList: deleting the last schedule of a storage', () => {
  beforeEach(() => {
    updateInstance.mockClear();
    backupsList.mockReturnValue({ data: [] });
  });

  // Turned-on backups with no storage make provider-percona-postgresql not Ready.
  it('drops the backup settings with the last storage and warns about the restart', () => {
    const { notice, backup } = deleteSchedule();

    expect(backup).toBeUndefined();
    expect(notice).toBe(BackupMessages.storagesRemoved(['s1']));
  });

  it.each([
    ['PITR is on', { data: [] }, { enabled: true }],
    ['a backup uses it', { data: [{ spec: { storageRef } }] }, undefined],
    ['the backups are not known', { data: undefined }, undefined],
  ])('keeps the storage without a warning when %s', (_, backups, pitr) => {
    backupsList.mockReturnValue(backups);

    const { notice, backup } = deleteSchedule(pitr);

    expect(backup?.storages).toEqual([{ storageRef, schedules: [], pitr }]);
    expect(notice).toBeUndefined();
  });
});

describe('ScheduledBackupsList: describing a schedule', () => {
  beforeEach(() => {
    backupsList.mockReturnValue({ data: [] });
  });

  it.each([
    ['15 * * * *', 'Every hour at minute 15'],
    ['0 2 * * *', 'Daily at 2:00 AM'],
    ['0 2 * * 1', 'Weekly on Mondays at 2:00 AM'],
    ['0 2 1 * *', 'Monthly on day 1 at 2:00 AM'],
  ])('describes the schedule %s', (cron, text) => {
    renderList([{ storageRef, schedules: [{ ...schedule, cron }] }]);

    expect(screen.getByTestId(`schedule-${cron}-text`)).toHaveTextContent(text);
  });

  it.each(['0 2 1 1 *', '0 */6 * * *', '*/15 * * * *', '0 2 * * 1-5'])(
    'shows the cron itself when the form has no schedule type for %s',
    (cron) => {
      renderList([{ storageRef, schedules: [{ ...schedule, cron }] }]);

      expect(screen.getByTestId(`schedule-${cron}-text`)).toHaveTextContent(
        `Custom schedule: ${cron}`
      );
    }
  );
});

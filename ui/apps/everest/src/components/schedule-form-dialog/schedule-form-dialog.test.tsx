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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { Messages as TimeMessages } from 'components/time-selection/time-selection.messages';
import { TimeValue } from 'components/time-selection/time-selection.types';
import type { BackupClass } from 'shared-types/backups.types';
import { WizardMode } from 'shared-types/wizard.types';
import { TestWrapper } from 'utils/test';
import { ScheduleFormDialog } from './schedule-form-dialog';
import { ScheduleFormDialogContext } from './schedule-form-dialog-context/schedule-form-dialog.context';
import { FlattenedSchedule } from './schedule-form-dialog-context/schedule-form-dialog-context.types';
import { Messages } from './schedule-form/schedule-form.messages';
import { getSchedulesPayload } from './schedule-form/schedule-form.utils';

vi.mock('components/backup-storages-input', () => ({ default: () => null }));

const backupClass: BackupClass = {
  metadata: { name: 'test-class' },
  spec: { executionMode: 'ProviderManaged', backupStorageClasses: [] },
};

const makeSchedule = (cron: string, name = 'edited'): FlattenedSchedule => ({
  name,
  cron,
  enabled: true,
  storageName: 'storage-a',
  retention: { type: 'Count', count: 3 },
});

const renderDialog = (schedules: FlattenedSchedule[]) => {
  const mode = WizardMode.Edit;
  const onSaved = vi.fn();
  render(
    <TestWrapper>
      <ScheduleFormDialogContext.Provider
        value={{
          mode,
          setMode: vi.fn(),
          selectedScheduleName: 'edited',
          setSelectedScheduleName: vi.fn(),
          openScheduleModal: true,
          setOpenScheduleModal: vi.fn(),
          handleClose: vi.fn(),
          isPending: false,
          handleSubmit: (formData) =>
            onSaved(getSchedulesPayload({ formData, mode, schedules })),
          dbInstanceInfo: {
            namespace: 'test',
            schedules,
            defaultSchedules: schedules,
            backupClass,
            availableBackupClasses: [backupClass],
            disableClassSelection: true,
            instanceStorageNames: ['storage-a'],
          },
        }}
      >
        <ScheduleFormDialog />
      </ScheduleFormDialogContext.Provider>
    </TestWrapper>
  );
  return onSaved;
};

const change = (testId: string, value: string) =>
  fireEvent.change(screen.getByTestId(testId), { target: { value } });
const pickTime = (value: TimeValue) =>
  change('select-input-selected-time', value);
const typeCron = (value: string) => change('text-input-cron-expression', value);

const save = async (onSaved: ReturnType<typeof renderDialog>) => {
  const button = screen.getByTestId('form-dialog-save');
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
  await waitFor(() => expect(onSaved).toHaveBeenCalledTimes(1));
  return onSaved.mock.calls[0][0][0];
};

const expectBlockedWith = async (message: string) => {
  expect(await screen.findByText(message)).toBeInTheDocument();
  await waitFor(() =>
    expect(screen.getByTestId('form-dialog-save')).toBeDisabled()
  );
};

describe('ScheduleFormDialog', () => {
  // The last ones are not standard: the form would not accept them as input.
  it.each([
    '30 19 * * *',
    '0 0 1 * *',
    '0 2 1 1 *',
    '*/15 * * * *',
    '0 2 * * 1-5',
    '05 02 * * *',
    '0 2 L * *',
    '0 2 * * 7',
    '@daily',
  ])('keeps "%s" when only the retention changes', async (cron) => {
    const schedule = makeSchedule(cron);
    const onSaved = renderDialog([schedule]);

    change('text-input-retention-copies', '8');

    expect(await save(onSaved)).toEqual({
      ...schedule,
      retention: { type: 'Count', count: 8 },
    });
  });

  it('shows a custom cron instead of describing it as a simple schedule', () => {
    renderDialog([makeSchedule('0 2 1 1 *')]);

    expect(screen.getByTestId('text-input-cron-expression')).toHaveValue(
      '0 2 1 1 *'
    );
    expect(screen.queryByText(/every month/)).not.toBeInTheDocument();
  });

  it('keeps a custom cron after trying another frequency', async () => {
    const onSaved = renderDialog([makeSchedule('*/15 1-5 * * 1-5')]);

    pickTime(TimeValue.weeks);
    pickTime(TimeValue.custom);

    expect((await save(onSaved)).cron).toBe('*/15 1-5 * * 1-5');
  });

  it('changes the hour of a custom cron without dropping its weekdays', async () => {
    const onSaved = renderDialog([makeSchedule('0 3 * * 1-5')]);

    typeCron('0 4 * * 1-5');

    const saved = await save(onSaved);
    expect(saved.cron).toBe('0 4 * * 1-5');
    expect(saved).not.toHaveProperty('parameters');
  });

  it('replaces a custom cron with a simple schedule at the same time', async () => {
    const onSaved = renderDialog([makeSchedule('0 3 * * 1-5')]);

    pickTime(TimeValue.days);

    expect((await save(onSaved)).cron).toBe('0 3 * * *');
  });

  it('offers Custom only for a schedule that has a custom cron', () => {
    renderDialog([makeSchedule('0 3 * * *')]);

    const select = screen.getByTestId('select-selected-time-button');
    fireEvent.mouseDown(within(select).getByRole('combobox'));

    expect(screen.getByTestId('day-option')).toBeInTheDocument();
    expect(screen.queryByTestId('custom-option')).not.toBeInTheDocument();
  });

  it('refuses a typed cron that is not standard', async () => {
    renderDialog([makeSchedule('0 3 * * 1-5')]);

    typeCron('0 3 * * 7');

    await expectBlockedWith(TimeMessages.cronExpression.invalid);
  });

  it('refuses a typed cron that another schedule already has', async () => {
    renderDialog([
      makeSchedule('0 3 * * 1-5'),
      makeSchedule('0 4 * * *', 'other'),
    ]);

    typeCron('0 4 * * *');

    await expectBlockedWith(Messages.sameTimeSchedule);
  });

  it('saves other changes of a schedule that already shares its cron', async () => {
    const onSaved = renderDialog([
      makeSchedule('0 3 * * 1-5'),
      makeSchedule('0 3 * * 1-5', 'other'),
    ]);

    change('text-input-retention-copies', '8');

    expect((await save(onSaved)).retention).toEqual({
      type: 'Count',
      count: 8,
    });
  });
});

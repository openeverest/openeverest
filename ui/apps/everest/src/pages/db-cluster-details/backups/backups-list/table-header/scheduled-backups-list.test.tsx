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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
import { Instance } from 'shared-types/api.types';
import { WizardMode } from 'shared-types/wizard.types';
import { TestWrapper } from 'utils/test';
import { ScheduleModalContext } from '../../backups.context';
import ScheduledBackupsList from './scheduled-backups-list';

vi.mock('hooks/api/self-access-reviews', () => {
  const review = { canOpenForm: true, isAllowed: true };
  return { useOperationReview: () => review };
});

vi.mock('hooks/api/backups/useBackups', () => {
  const result = { data: [] };
  return { useBackupsList: () => result };
});

const renderScheduleWithCron = (cron: string) => {
  const instance: Instance = {
    metadata: { name: 'my-instance', namespace: 'team-a' },
    spec: {
      providerRef: { name: 'percona-server-mongodb' },
      backup: {
        enabled: true,
        classRef: { name: 'psmdb-backup-class' },
        storages: [
          {
            storageRef: { name: 's3' },
            schedules: [{ name: 'my-schedule', enabled: true, cron }],
          },
        ],
      },
    },
  };

  render(
    <QueryClientProvider client={new QueryClient()}>
      <TestWrapper>
        <ScheduleModalContext.Provider
          value={{
            instance,
            openOnDemandModal: false,
            setOpenOnDemandModal: vi.fn(),
            openScheduleModal: false,
            setOpenScheduleModal: vi.fn(),
            mode: WizardMode.New,
            setMode: vi.fn(),
            selectedScheduleName: '',
            setSelectedScheduleName: vi.fn(),
          }}
        >
          <ScheduledBackupsList />
        </ScheduleModalContext.Provider>
      </TestWrapper>
    </QueryClientProvider>
  );
};

describe('ScheduledBackupsList', () => {
  it.each([
    ['15 * * * *', 'Every hour at minute 15'],
    ['0 2 * * *', 'Daily at 2:00 AM'],
    ['0 2 * * 1', 'Weekly on Mondays at 2:00 AM'],
    ['0 2 1 * *', 'Monthly on day 1 at 2:00 AM'],
  ])('describes the schedule %s', (cron, text) => {
    renderScheduleWithCron(cron);

    expect(screen.getByTestId(`schedule-${cron}-text`)).toHaveTextContent(text);
  });

  it.each(['0 2 1 1 *', '0 */6 * * *', '*/15 * * * *', '0 2 * * 1-5'])(
    'shows the cron itself when the form has no schedule type for %s',
    (cron) => {
      renderScheduleWithCron(cron);

      expect(screen.getByTestId(`schedule-${cron}-text`)).toHaveTextContent(
        `Custom schedule: ${cron}`
      );
    }
  );
});

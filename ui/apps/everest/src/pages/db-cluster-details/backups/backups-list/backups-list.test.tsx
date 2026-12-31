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

import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { FormMode } from 'components/ui-generator/ui-generator.types';
import type { Instance } from 'shared-types/api.types';
import { TestWrapper } from 'utils/test';
import { ScheduleModalContext } from '../backups.context';
import { BackupsList } from './backups-list';
import { Messages } from './backups-list.messages';
import { Messages as BackupMessages } from '../backups.messages';

const { updateInstance, canUpdateInstance } = vi.hoisted(() => ({
  updateInstance: vi.fn(),
  canUpdateInstance: vi.fn(),
}));

vi.mock('hooks/api/db-instances/useUpdateDbInstance', () => ({
  useUpdateDbInstanceWithConflictRetry: () => ({ mutate: updateInstance }),
}));
vi.mock('hooks/api/backups/useBackups.ts', () => {
  const backups = {
    data: [
      {
        metadata: { name: 'last-on-s1' },
        spec: { storageRef: { name: 's1' } },
        status: { state: 'Succeeded' },
      },
    ],
  };
  const deleteBackup = {
    mutate: (_params: unknown, options: { onSuccess: () => void }) =>
      options.onSuccess(),
    isPending: false,
  };
  return {
    getBackupListQueryKey: () => ['backups'],
    useBackupsList: () => backups,
    useDeleteBackup: () => deleteBackup,
  };
});
vi.mock('hooks/api/self-access-reviews', () => {
  const reviews = [{ isAllowed: true }];
  return {
    useOperationReviews: () => reviews,
    useOperationReview: () => ({ isAllowed: canUpdateInstance() }),
  };
});
vi.mock('hooks/api/restores/useCanRestore', () => ({
  useCanRestore: () => false,
}));
vi.mock('hooks/api/restores/useCanCreateClusterFromBackup', () => ({
  useCanCreateClusterFromBackup: () => false,
}));
vi.mock('./table-header', () => ({ default: () => null }));
vi.mock('modals', () => ({ RestoreDbModal: () => null }));

type BackupSpec = NonNullable<NonNullable<Instance['spec']>['backup']>;

const backupSpec: BackupSpec = {
  enabled: true,
  classRef: { name: 'psmdb-managed' },
  storages: [{ storageRef: { name: 's1' } }],
};

const openDeleteDialog = async (
  backup: BackupSpec,
  dataSource?: NonNullable<Instance['spec']>['dataSource']
) => {
  render(
    <TestWrapper>
      <QueryClientProvider client={new QueryClient()}>
        <ScheduleModalContext.Provider
          value={{
            instance: {
              metadata: { name: 'orders', namespace: 'dev' },
              spec: {
                providerRef: { name: 'percona-server-mongodb' },
                backup,
                dataSource,
              },
            },
            mode: FormMode.New,
            setMode: vi.fn(),
            openScheduleModal: false,
            setOpenScheduleModal: vi.fn(),
            selectedScheduleName: '',
            setSelectedScheduleName: vi.fn(),
            openOnDemandModal: false,
            setOpenOnDemandModal: vi.fn(),
          }}
        >
          <BackupsList />
        </ScheduleModalContext.Provider>
      </QueryClientProvider>
    </TestWrapper>
  );
  fireEvent.click(screen.getByTestId('row-actions-menu-button'));
  fireEvent.click(screen.getByText('Delete'));
  const confirm = await screen.findByText(Messages.deleteDialog.confirmButton, {
    selector: '[role=dialog] button',
  });
  await waitFor(() => expect(confirm).toBeEnabled());
  return confirm;
};

// Returns spec.backup as written to the Instance.
const deleteLastBackup = async (backup: BackupSpec) => {
  fireEvent.click(await openDeleteDialog(backup));
  await waitFor(() => expect(updateInstance).toHaveBeenCalled());
  return updateInstance.mock.lastCall?.[0].spec.backup;
};

describe('BackupsList: deleting the last backup of a storage', () => {
  beforeEach(() => {
    updateInstance.mockClear();
    canUpdateInstance.mockReturnValue(true);
  });

  it('keeps the volume snapshot settings when no storage is left', async () => {
    const volumeSnapshot = {
      schedules: [{ name: 'hourly', cron: '0 * * * *', enabled: true }],
    };

    expect(await deleteLastBackup({ ...backupSpec, volumeSnapshot })).toEqual({
      ...backupSpec,
      volumeSnapshot,
      storages: [],
    });
  });

  it('drops the backup settings when nothing else is configured', async () => {
    expect(await deleteLastBackup(backupSpec)).toBeUndefined();
  });

  it('keeps a storage with PITR on and warns that PITR stops being usable', async () => {
    const confirm = await openDeleteDialog({
      ...backupSpec,
      storages: [{ storageRef: { name: 's1' }, pitr: { enabled: true } }],
    });
    expect(
      screen.getByText(Messages.deleteDialog.pitrUnavailable)
    ).toBeInTheDocument();
    expect(screen.queryByTestId('storage-removal-notice')).toBeNull();

    fireEvent.click(confirm);
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    );
    expect(updateInstance).not.toHaveBeenCalled();
  });

  it('keeps the last storage of an instance created from a backup', async () => {
    const confirm = await openDeleteDialog(backupSpec, {
      type: 'Backup',
      backup: { backupRef: { name: 'seed' } },
    });
    expect(screen.queryByTestId('storage-removal-notice')).toBeNull();

    fireEvent.click(confirm);
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    );
    expect(updateInstance).not.toHaveBeenCalled();
  });

  it('leaves the storage alone when the user cannot update the instance', async () => {
    canUpdateInstance.mockReturnValue(false);

    const confirm = await openDeleteDialog(backupSpec);
    expect(screen.queryByTestId('storage-removal-notice')).toBeNull();

    fireEvent.click(confirm);
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    );
    expect(updateInstance).not.toHaveBeenCalled();
  });

  it('warns that the storage goes and the instance may restart when PITR is off', async () => {
    await openDeleteDialog(backupSpec);

    expect(
      screen.getByText(BackupMessages.storagesRemoved(['s1']))
    ).toBeInTheDocument();
    expect(
      screen.queryByText(Messages.deleteDialog.pitrUnavailable)
    ).not.toBeInTheDocument();
  });
});

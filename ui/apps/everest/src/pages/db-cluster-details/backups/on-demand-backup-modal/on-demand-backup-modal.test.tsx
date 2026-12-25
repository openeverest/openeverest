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
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { OnDemandBackupModal } from './on-demand-backup-modal';
import { Messages } from './on-demand-backup-modal.messages';
import { ScheduleModalContext } from '../backups.context';
import { Instance } from 'shared-types/api.types';
import { FormMode } from 'components/ui-generator/ui-generator.types';
import { ScheduleWizardMode } from 'shared-types/wizard.types';
import { AxiosError, AxiosHeaders } from 'axios';

const mockCreateBackup = vi.fn();
const mockUpdateInstance = vi.fn();
const mockEnqueueSnackbar = vi.fn();
let mockLoadingStorages = false;
let mockLoadingClasses = false;
let mockCreateBackupError: unknown;
let mockUpdateInstanceError: unknown;

vi.mock('notistack', () => ({
  enqueueSnackbar: (...args: unknown[]) => mockEnqueueSnackbar(...args),
}));

vi.mock('hooks/api/useClusterName.ts', () => ({
  useClusterName: () => 'main',
}));

// Pre-fill a valid form so submit reaches the mutation without the (mocked) fields.
vi.mock('./on-demand-backup-modal.types.ts', async (importOriginal) => ({
  ...(await importOriginal<
    typeof import('./on-demand-backup-modal.types.ts')
  >()),
  defaultValuesFc: () => ({
    name: 'backup-test',
    backupClassName: 'standard-class',
    storageName: 'storage-1',
  }),
}));

vi.mock('hooks/api/backups/useBackups.ts', () => ({
  useBackupsList: () => ({ data: [] }),
  useCreateBackupOnDemand: () => ({
    mutate: mockCreateBackup,
    isPending: false,
    error: mockCreateBackupError,
    reset: vi.fn(),
  }),
  getBackupListQueryKey: () => ['backups'],
}));

vi.mock('hooks/api/backup-classes/useBackupClasses.ts', () => ({
  useBackupClassesList: () => ({
    data: [
      {
        metadata: { name: 'standard-class' },
        spec: {
          displayName: 'Standard',
          providerManaged: {
            providerRef: { name: 'test-provider' },
            limits: { maxStorages: 3 },
          },
        },
      },
    ],
    isLoading: mockLoadingClasses,
  }),
  useBackupClassUiSchema: () => ({ sections: undefined, uiSchema: undefined }),
}));

vi.mock('hooks/api/backup-storages/useBackupStorages.ts', () => ({
  useBackupStoragesByNamespace: () => ({
    data: [{ name: 'storage-1' }, { name: 'storage-2' }],
    isFetching: false,
    isLoading: mockLoadingStorages,
  }),
}));

vi.mock('hooks/api/db-instances/useUpdateDbInstance.ts', () => ({
  useUpdateDbInstanceWithConflictRetry: () => ({
    mutate: mockUpdateInstance,
    isPending: false,
    error: mockUpdateInstanceError,
    reset: vi.fn(),
  }),
}));

// Mock the fields wrapper to avoid deep dependency chains
vi.mock('./on-demand-backup-fields-wrapper.tsx', () => ({
  OnDemandBackupFieldsWrapper: () => (
    <div data-testid="fields-wrapper">Fields</div>
  ),
}));

const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: false } },
});

const mockInstance: Instance = {
  apiVersion: 'core.openeverest.io/v1alpha1',
  kind: 'Instance',
  metadata: { name: 'my-instance' } as never,
  spec: {
    provider: 'test-provider',
    backup: {
      enabled: true,
      classRef: { name: 'standard-class' },
      storages: [
        {
          name: 'storage-1',
          storageRef: { name: 'storage-1' },
          main: true,
          schedules: [],
        },
      ],
    },
  },
} as unknown as Instance;

const renderModal = (contextOverrides = {}) => {
  const contextValue = {
    instance: mockInstance,
    openOnDemandModal: true,
    setOpenOnDemandModal: vi.fn(),
    openScheduleModal: false,
    setOpenScheduleModal: vi.fn(),
    mode: FormMode.New as ScheduleWizardMode,
    setMode: vi.fn(),
    selectedScheduleName: '',
    setSelectedScheduleName: vi.fn(),
    ...contextOverrides,
  };

  return {
    ...render(
      <MemoryRouter initialEntries={['/instances/test-ns/my-instance/backups']}>
        <Routes>
          <Route
            path="/instances/:namespace/:instanceName/backups"
            element={
              <QueryClientProvider client={queryClient}>
                <ScheduleModalContext.Provider value={contextValue}>
                  <OnDemandBackupModal />
                </ScheduleModalContext.Provider>
              </QueryClientProvider>
            }
          />
        </Routes>
      </MemoryRouter>
    ),
    contextValue,
  };
};

describe('OnDemandBackupModal', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockLoadingStorages = false;
    mockLoadingClasses = false;
    mockCreateBackupError = undefined;
    mockUpdateInstanceError = undefined;
    queryClient.clear();
  });

  it(
    'renders form with header and submit button when data is ready',
    { timeout: 15000 },
    async () => {
      renderModal();

      expect(screen.getByText('Create on-demand backup')).toBeInTheDocument();
      expect(screen.getByText('Fields')).toBeInTheDocument();
      expect(
        screen.getByText(
          'Select a backup class and storage to create an on-demand backup.'
        )
      ).toBeInTheDocument();

      expect(
        screen.getByRole('button', { name: /create/i })
      ).toBeInTheDocument();
    }
  );

  it('shows loading spinner when backup storages are loading', async () => {
    mockLoadingStorages = true;

    renderModal();

    expect(screen.getByRole('progressbar')).toBeInTheDocument();
    expect(screen.queryByText('Fields')).not.toBeInTheDocument();
  });

  it('shows loading spinner when backup classes are loading', async () => {
    mockLoadingClasses = true;

    renderModal();

    expect(screen.getByRole('progressbar')).toBeInTheDocument();
    expect(screen.queryByText('Fields')).not.toBeInTheDocument();
  });

  it('shows a structured 403 from the backup mutation in the form', async () => {
    mockCreateBackupError = new AxiosError(
      'Forbidden',
      '403',
      undefined,
      undefined,
      {
        data: {
          reason: 'Forbidden',
          causes: [
            {
              reason: 'MissingPermission',
              required: [
                {
                  resource: 'backups',
                  action: 'create',
                  cluster: 'main',
                  namespace: 'test-ns',
                  name: 'my-instance',
                },
              ],
            },
          ],
        },
        status: 403,
        statusText: 'Forbidden',
        headers: new AxiosHeaders(),
        config: { headers: new AxiosHeaders() },
      }
    );

    renderModal();

    expect(
      await screen.findByText(
        'The changes could not be saved with your current access.'
      )
    ).toBeInTheDocument();
  });

  it('shows a structured 403 from storage registration in the form', async () => {
    mockUpdateInstanceError = new AxiosError(
      'Forbidden',
      '403',
      undefined,
      undefined,
      {
        data: {
          reason: 'Forbidden',
          causes: [
            {
              reason: 'MissingPermission',
              field: 'spec.backup.storages',
              message: 'Registering the storage requires more access.',
            },
          ],
        },
        status: 403,
        statusText: 'Forbidden',
        headers: new AxiosHeaders(),
        config: { headers: new AxiosHeaders() },
      }
    );

    renderModal();

    expect(
      await screen.findByText('Registering the storage requires more access.')
    ).toBeInTheDocument();
  });

  it(
    'shows a success toast and closes the modal once the backup is created',
    { timeout: 15000 },
    async () => {
      mockCreateBackup.mockImplementationOnce(
        (_payload: unknown, options?: { onSuccess?: () => void }) =>
          options?.onSuccess?.()
      );
      const { contextValue } = renderModal();

      // Submit stays disabled until the initial async validation marks the form valid.
      const createButton = screen.getByRole('button', { name: /create/i });
      await waitFor(() => expect(createButton).toBeEnabled());
      fireEvent.click(createButton);

      await waitFor(() => {
        expect(mockEnqueueSnackbar).toHaveBeenCalledWith(
          Messages.backupStarted,
          { variant: 'success' }
        );
      });
      expect(contextValue.setOpenOnDemandModal).toHaveBeenCalledWith(false);
      // storage-1 is already registered on the instance, so no instance update is needed
      expect(mockUpdateInstance).not.toHaveBeenCalled();
    }
  );

  it('keeps the volume snapshot settings when it registers a new storage', async () => {
    const volumeSnapshot = {
      schedules: [{ name: 'hourly', cron: '0 * * * *', enabled: true }],
    };
    renderModal({
      instance: {
        ...mockInstance,
        spec: {
          ...mockInstance.spec,
          backup: {
            enabled: true,
            classRef: { name: 'standard-class' },
            volumeSnapshot,
          },
        },
      },
    });

    const createButton = screen.getByRole('button', { name: /create/i });
    await waitFor(() => expect(createButton).toBeEnabled());
    fireEvent.click(createButton);

    await waitFor(() => expect(mockUpdateInstance).toHaveBeenCalled());
    expect(mockUpdateInstance.mock.lastCall?.[0].spec.backup).toMatchObject({
      volumeSnapshot,
      storages: [{ storageRef: { name: 'storage-1' } }],
    });
  });
});

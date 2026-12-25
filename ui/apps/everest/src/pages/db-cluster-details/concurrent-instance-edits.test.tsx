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

import { useContext, type ReactNode } from 'react';
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import {
  QueryClient,
  QueryClientProvider,
  useQuery,
} from '@tanstack/react-query';
import { AxiosError, AxiosHeaders } from 'axios';
import { api } from 'api/api';
import { getDbInstanceFn } from 'api/instanceApi';
import { InstanceConflictAlert } from 'components/instance-conflict-alert';
import { ScheduleFormDialogContext } from 'components/schedule-form-dialog/schedule-form-dialog-context/schedule-form-dialog.context';
import {
  RetentionDurationUnit,
  RetentionType,
} from 'components/schedule-form-dialog/schedule-form/schedule-form.constants';
import {
  AmPM,
  TimeValue,
} from 'components/time-selection/time-selection.types';
import {
  FieldType,
  FormMode,
  type Section,
} from 'components/ui-generator/ui-generator.types';
import { preprocessSchema } from 'components/ui-generator/utils/preprocess/preprocess-schema';
import { getDbInstanceQueryKey } from 'hooks/api/db-instances/useDbInstance';
import { Messages as ConflictMessages } from 'components/instance-conflict-alert/instance-conflict-alert.messages';
import { Messages } from 'hooks/api/db-instances/useUpdateDbInstance.messages';
import type { Instance } from 'shared-types/api.types';
import { TestWrapper } from 'utils/test';
import { ScheduleModalContext } from './backups/backups.context';
import { Messages as BackupMessages } from './backups/backups.messages';
import { ScheduledBackupModal } from './backups/scheduled-backup-modal';
import { StoragePitrToggle } from './backups/storages-list/storage-pitr-toggle';
import { MonitoringEditModal } from './cluster-overview/sections/monitoring-edit-modal/monitoring-edit-modal';
import { SectionEditModal } from './cluster-overview/sections/section-edit-modal';

const { enqueueSnackbar } = vi.hoisted(() => ({ enqueueSnackbar: vi.fn() }));

vi.mock('notistack', () => ({ enqueueSnackbar }));
vi.mock('hooks/api/self-access-reviews', () => ({
  isOperationReviewAvailable: () => true,
  useOperationReview: () => ({ isAllowed: true, isLoading: false }),
  useNamespaceOperationReviews: () => ({
    allNamespaces: ['dev'],
    authorizedNamespaces: ['dev'],
    isLoading: false,
    isError: false,
  }),
}));
vi.mock('utils/self-access-reviews/self-access-reviews', () => ({
  reviewOperation: async () => ({ id: 'use-secret', decision: 'allowed' }),
}));
vi.mock('hooks/api/monitoring-classes', () => {
  const classes = {
    data: [
      {
        metadata: { name: 'pmm' },
        spec: { displayName: 'PMM', authModes: [{ name: 'Token' }] },
        status: {
          providers: [
            { name: 'percona-server-mongodb', mode: 'ExtensionManaged' },
          ],
        },
      },
    ],
    isLoading: false,
  };
  return { useMonitoringClassesForProvider: () => classes };
});
vi.mock('hooks/api/monitoring-destinations', () => {
  const destinations = {
    data: ['pmm-a', 'pmm-b'].map((name) => ({
      metadata: { name },
      spec: { classRef: { name: 'pmm' } },
    })),
    isLoading: false,
    isSuccess: true,
  };
  return { useMonitoringDestinations: () => destinations };
});
vi.mock('hooks/api/storage-classes/useStorageClasses', () => ({
  useStorageClassesList: () => ({ data: undefined }),
}));
vi.mock('hooks/api/backups/useBackups', () => {
  const backups = { data: [] };
  return { useBackupsList: () => backups };
});
vi.mock('hooks/api/backup-classes/useBackupClasses', () => {
  const backupClass = {
    metadata: { name: 'psmdb-managed' },
    spec: { providerManaged: { supportsPITR: true } },
  };
  const classes = { data: [backupClass] };
  const schema = {
    sections: {
      pitr: {
        components: {
          interval: {
            uiType: 'number',
            path: 'parameters.interval',
            fieldParams: { label: 'Upload interval' },
          },
        },
      },
    },
  };
  return {
    useActiveBackupClass: () => backupClass,
    useBackupClassesList: () => classes,
    useBackupClassUiSchema: () => schema,
  };
});
// Submits the schedule form with a new hour and the rest as it was opened. The
// conflict alert is the real one.
vi.mock('components/schedule-form-dialog/schedule-form-dialog', () => ({
  ScheduleFormDialog: () => {
    const { handleSubmit, submissionError, onLoadLatest, dbInstanceInfo } =
      useContext(ScheduleFormDialogContext);
    return (
      <>
        {onLoadLatest && (
          <InstanceConflictAlert
            error={submissionError}
            onLoadLatest={onLoadLatest}
          />
        )}
        <span>
          {dbInstanceInfo.schedules.map(
            ({ retention }) => `Keeps ${retention?.count ?? 'all'}`
          )}
        </span>
        <button
          onClick={() =>
            handleSubmit({
              scheduleName: 'daily',
              backupClassName: 'psmdb-managed',
              storageLocation: 's1',
              retentionType: RetentionType.keepAll,
              retentionCopies: '7',
              retentionDurationValue: '7',
              retentionDurationUnit: RetentionDurationUnit.days,
              selectedTime: TimeValue.days,
              minute: 0,
              hour: 5,
              amPm: AmPM.AM,
            })
          }
        >
          Save schedule
        </button>
      </>
    );
  },
}));

const openedInstance = (): Instance => ({
  metadata: { name: 'orders', namespace: 'dev', resourceVersion: '1' },
  spec: {
    providerRef: { name: 'percona-server-mongodb' },
    topology: { type: 'replicaSet' },
    components: {
      engine: { replicas: 3, resources: { limits: { cpu: '1' } } },
    },
    backup: {
      enabled: true,
      classRef: { name: 'psmdb-managed' },
      storages: [
        {
          storageRef: { name: 's1' },
          schedules: [{ name: 'daily', cron: '0 2 * * *', enabled: true }],
          pitr: { enabled: false },
        },
      ],
    },
  },
});

// Stands in for the API server: refuses an update made from an older
// resourceVersion with 409.
let stored: Instance;

const changeOnServer = (change: (instance: Instance) => void) => {
  const next = structuredClone(stored);
  change(next);
  next.metadata = {
    ...next.metadata,
    resourceVersion: String(Number(stored.metadata?.resourceVersion) + 1),
  };
  stored = next;
};

const putRequests = vi.fn();
const originalAdapter = api.defaults.adapter;

beforeEach(() => {
  stored = openedInstance();
  putRequests.mockClear();
  enqueueSnackbar.mockClear();
  api.defaults.adapter = async (config) => {
    const respond = (status: number) => ({
      data: structuredClone(stored),
      status,
      statusText: '',
      headers: new AxiosHeaders(),
      config,
    });
    if (config.method === 'put') {
      const sent: Instance = JSON.parse(config.data);
      putRequests(sent);
      if (sent.metadata?.resourceVersion !== stored.metadata?.resourceVersion) {
        throw new AxiosError(
          'Conflict',
          AxiosError.ERR_BAD_REQUEST,
          config,
          undefined,
          respond(409)
        );
      }
      changeOnServer((instance) => {
        instance.spec = sent.spec;
      });
    }
    return respond(200);
  };
});

afterEach(() => {
  api.defaults.adapter = originalAdapter;
});

const renderPage = async (
  renderContent: (instance: Instance) => ReactNode
): Promise<{ poll: () => Promise<void> }> => {
  const queryClient = new QueryClient();
  const Page = () => {
    const { data } = useQuery({
      queryKey: getDbInstanceQueryKey('dev', 'orders', 'main'),
      queryFn: () => getDbInstanceFn('main', 'dev', 'orders'),
    });
    return data ? renderContent(data) : null;
  };
  render(
    <TestWrapper>
      <QueryClientProvider client={queryClient}>
        <Page />
      </QueryClientProvider>
    </TestWrapper>
  );
  await waitFor(() => expect(queryClient.isFetching()).toBe(0));
  return { poll: () => act(() => queryClient.refetchQueries()) };
};

const expectRefused = async () => {
  await waitFor(() =>
    expect(enqueueSnackbar).toHaveBeenCalledWith(Messages.conflict, {
      variant: 'error',
    })
  );
};

const expectConflictInForm = async () => {
  const alert = await screen.findByTestId('instance-conflict');
  expect(enqueueSnackbar).not.toHaveBeenCalled();
  return alert;
};

const loadLatest = () =>
  fireEvent.click(
    screen.getByRole('button', { name: ConflictMessages.loadLatest })
  );

const getEngine = () => stored.spec?.components?.engine;
const getStorage = () => stored.spec?.backup?.storages?.[0];

describe('editing an instance somebody else changes', () => {
  const setOpenScheduleModal = vi.fn();
  const inBackups = (instance: Instance, children: ReactNode) => (
    <ScheduleModalContext.Provider
      value={{
        instance,
        mode: FormMode.Edit,
        setMode: vi.fn(),
        openScheduleModal: true,
        setOpenScheduleModal,
        selectedScheduleName: 'daily',
        setSelectedScheduleName: vi.fn(),
        openOnDemandModal: false,
        setOpenOnDemandModal: vi.fn(),
      }}
    >
      {children}
    </ScheduleModalContext.Provider>
  );

  describe('PITR', () => {
    const renderPitr = () =>
      renderPage((instance) =>
        inBackups(
          instance,
          instance.spec?.backup?.storages?.map((storage) => (
            <StoragePitrToggle
              key={storage.storageRef.name}
              storage={storage}
            />
          ))
        )
      );

    it('turns on without reverting replicas scaled in the meantime', async () => {
      await renderPitr();
      changeOnServer((instance) => {
        instance.spec!.components!.engine.replicas = 5;
      });

      fireEvent.click(screen.getByRole('switch'));

      await waitFor(() => expect(getStorage()?.pitr?.enabled).toBe(true));
      expect(getEngine()?.replicas).toBe(5);
      expect(putRequests).toHaveBeenCalledTimes(2);
      expect(enqueueSnackbar).not.toHaveBeenCalled();
    });

    it('is not saved over a schedule changed in the meantime', async () => {
      await renderPitr();
      changeOnServer((instance) => {
        instance.spec!.backup!.storages![0].schedules![0].cron = '0 9 * * *';
      });

      fireEvent.click(screen.getByRole('switch'));

      await expectRefused();
      expect(getStorage()?.schedules?.[0].cron).toBe('0 9 * * *');
      expect(getStorage()?.pitr?.enabled).toBe(false);
    });

    it('does not save parameters over ones the open form never showed', async () => {
      changeOnServer((instance) => {
        instance.spec!.backup!.storages![0].pitr = { enabled: true };
      });
      const { poll } = await renderPitr();
      fireEvent.click(screen.getByTestId('edit-editable-item-button-s1'));
      changeOnServer((instance) => {
        Object.assign(instance.spec!.backup!.storages![0].pitr!, {
          parameters: { interval: 30 },
        });
      });
      await poll();

      fireEvent.change(await screen.findByLabelText('Upload interval'), {
        target: { value: '60' },
      });
      const save = screen.getByTestId('form-dialog-save');
      await waitFor(() => expect(save).toBeEnabled());
      fireEvent.click(save);

      await expectConflictInForm();
      expect(getStorage()?.pitr?.parameters).toEqual({ interval: 30 });

      loadLatest();
      const interval = await screen.findByLabelText('Upload interval');
      expect(interval).toHaveValue(30);
      fireEvent.change(interval, { target: { value: '60' } });
      const saveAgain = screen.getByTestId('form-dialog-save');
      await waitFor(() => expect(saveAgain).toBeEnabled());
      fireEvent.click(saveAgain);

      await waitFor(() =>
        expect(Number(getStorage()?.pitr?.parameters?.interval)).toBe(60)
      );
      await waitFor(() =>
        expect(screen.queryByTestId('form-dialog')).not.toBeInTheDocument()
      );
    });

    it('closes the form instead of turning PITR back on', async () => {
      changeOnServer((instance) => {
        instance.spec!.backup!.storages![0].pitr = { enabled: true };
      });
      await renderPitr();
      fireEvent.click(screen.getByTestId('edit-editable-item-button-s1'));
      changeOnServer((instance) => {
        instance.spec!.backup!.storages![0].pitr = { enabled: false };
      });
      fireEvent.change(await screen.findByLabelText('Upload interval'), {
        target: { value: '60' },
      });
      const save = screen.getByTestId('form-dialog-save');
      await waitFor(() => expect(save).toBeEnabled());
      fireEvent.click(save);
      await expectConflictInForm();

      loadLatest();

      await waitFor(() =>
        expect(screen.queryByTestId('form-dialog')).not.toBeInTheDocument()
      );
      expect(getStorage()?.pitr).toEqual({ enabled: false });
    });
  });

  it('does not save a schedule over a retention the open form never showed', async () => {
    const { poll } = await renderPage((instance) =>
      inBackups(instance, <ScheduledBackupModal />)
    );
    const retention = { type: 'count' as const, count: 3 };
    changeOnServer((instance) => {
      instance.spec!.backup!.storages![0].schedules![0].retention = retention;
    });
    await poll();

    fireEvent.click(screen.getByText('Save schedule'));

    await expectConflictInForm();
    expect(getStorage()?.schedules?.[0]).toMatchObject({
      cron: '0 2 * * *',
      retention,
    });

    loadLatest();
    expect(await screen.findByText('Keeps 3')).toBeInTheDocument();
    fireEvent.click(screen.getByText('Save schedule'));

    await waitFor(() =>
      expect(getStorage()?.schedules?.[0].cron).toBe('0 5 * * *')
    );
  });

  it('does not save a schedule somebody else deleted', async () => {
    await renderPage((instance) =>
      inBackups(instance, <ScheduledBackupModal />)
    );
    changeOnServer((instance) => {
      instance.spec!.backup!.storages![0].schedules = [];
    });
    fireEvent.click(screen.getByText('Save schedule'));
    await expectConflictInForm();

    loadLatest();

    expect(setOpenScheduleModal).toHaveBeenCalledWith(false);
    expect(enqueueSnackbar).toHaveBeenCalledWith(
      BackupMessages.scheduleDeleted('daily'),
      { variant: 'info' }
    );
  });

  it('does not drop a monitoring destination the open form never showed', async () => {
    const onClose = vi.fn();
    const { poll } = await renderPage((instance) => (
      <MonitoringEditModal
        instance={instance}
        namespace="dev"
        onClose={onClose}
      />
    ));
    const destinations = [{ name: 'pmm-b', destinationRef: { name: 'pmm-b' } }];
    changeOnServer((instance) => {
      instance.spec!.monitoring = { destinations };
    });
    await poll();

    fireEvent.click(screen.getByRole('button', { name: /^pmm-a/ }));
    const save = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    await expectConflictInForm();
    expect(stored.spec?.monitoring?.destinations).toEqual(destinations);
    expect(onClose).not.toHaveBeenCalled();

    loadLatest();
    fireEvent.click(await screen.findByRole('button', { name: /^pmm-a/ }));
    const saveAgain = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(saveAgain).toBeEnabled());
    fireEvent.click(saveAgain);

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(
      stored.spec?.monitoring?.destinations?.map(({ name }) => name).sort()
    ).toEqual(['pmm-a', 'pmm-b']);
  });

  describe('section form', () => {
    const REPLICAS = 'spec.components.engine.replicas';
    const CPU = 'spec.components.engine.resources.limits.cpu';
    const sections: Record<string, Section> = {
      resources: {
        label: 'Resources',
        components: {
          replicas: {
            uiType: FieldType.Number,
            path: REPLICAS,
            fieldParams: { label: 'Replicas' },
          },
          cpu: {
            uiType: FieldType.Quantity,
            path: CPU,
            fieldParams: { label: 'CPU' },
          },
        },
      },
    };
    const onClose = vi.fn();

    const saveCpu = async (value: string) => {
      fireEvent.change(screen.getByLabelText('CPU'), { target: { value } });
      const save = screen.getByTestId('form-dialog-save');
      await waitFor(() => expect(save).toBeEnabled());
      fireEvent.click(save);
    };

    const renderSection = (formSections = sections) =>
      renderPage((instance) => (
        <SectionEditModal
          sectionKey="resources"
          sections={formSections}
          instance={instance}
          provider={{ spec: {} }}
          namespace="dev"
          onClose={onClose}
          onSuccess={vi.fn()}
        />
      ));

    beforeEach(() => onClose.mockClear());

    it.each([
      ['before the page has polled it', false],
      ['after the page has polled it', true],
    ])(
      'writes only the changed field, keeping replicas scaled %s',
      async (_case, polled) => {
        const { poll } = await renderSection();
        changeOnServer((instance) => {
          instance.spec!.components!.engine.replicas = 5;
        });
        if (polled) await poll();
        expect(screen.getByLabelText('Replicas')).toHaveValue(3);

        await saveCpu('2');

        await waitFor(() => expect(onClose).toHaveBeenCalled());
        expect(getEngine()).toEqual({
          replicas: 5,
          resources: { limits: { cpu: '2' } },
        });
      }
    );

    it('leaves alone a field that writes two paths holding different values', async () => {
      const { replicaSet } = preprocessSchema({
        replicaSet: {
          sections: {
            resources: {
              components: {
                ...sections.resources.components,
                replicas: {
                  uiType: FieldType.Number,
                  path: [REPLICAS, 'spec.components.proxy.replicas'],
                  fieldParams: { label: 'Replicas' },
                },
              },
            },
          },
        },
      });
      changeOnServer((instance) => {
        instance.spec!.components!.proxy = { replicas: 2 };
      });
      await renderSection(replicaSet.sections);

      await saveCpu('2');

      await waitFor(() => expect(onClose).toHaveBeenCalled());
      expect(getEngine()?.replicas).toBe(3);
      expect(stored.spec?.components?.proxy.replicas).toBe(2);
    });

    it('names the field somebody else changed and saves after loading it', async () => {
      const { poll } = await renderSection();
      changeOnServer((instance) => {
        Object.assign(instance.spec!.components!.engine, {
          resources: { limits: { cpu: '4' } },
        });
      });
      await poll();

      await saveCpu('2');

      expect(await expectConflictInForm()).toHaveTextContent(
        ConflictMessages.changed(['CPU'])
      );
      expect(getEngine()?.resources).toEqual({ limits: { cpu: '4' } });
      expect(onClose).not.toHaveBeenCalled();

      loadLatest();
      expect(await screen.findByLabelText('CPU')).toHaveValue(4);
      expect(screen.queryByTestId('instance-conflict')).not.toBeInTheDocument();
      await saveCpu('2');

      await waitFor(() => expect(onClose).toHaveBeenCalled());
      expect(getEngine()?.resources).toEqual({ limits: { cpu: '2' } });
    });
  });
});

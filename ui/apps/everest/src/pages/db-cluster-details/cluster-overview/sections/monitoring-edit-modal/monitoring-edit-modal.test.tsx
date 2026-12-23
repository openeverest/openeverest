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
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { AxiosError, AxiosHeaders } from 'axios';
import { Instance } from 'shared-types/api.types';
import { TestWrapper } from 'utils/test';
import { MonitoringEditModal } from './monitoring-edit-modal';

const mocks = vi.hoisted(() => ({
  mutate: vi.fn(),
  mutationOptions: {
    current: undefined as
      | {
          onError?: (error: unknown) => void;
          suppressForbiddenNotifications?: boolean;
        }
      | undefined,
  },
}));

vi.mock('hooks/api/self-access-reviews', async (importOriginal) => ({
  ...(await importOriginal<typeof import('hooks/api/self-access-reviews')>()),
  isOperationReviewAvailable: () => true,
  useNamespaceOperationReviews: () => ({
    allNamespaces: ['team-a'],
    authorizedNamespaces: ['team-a'],
    isLoading: false,
    isError: false,
  }),
  useOperationReview: () => ({
    isAllowed: true,
    scope: 'all',
    isLoading: false,
    isRevalidating: false,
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
            {
              name: 'percona-server-mongodb',
              mode: 'ExtensionManaged',
              disruption: 'RollingRestart',
            },
          ],
        },
      },
      {
        metadata: { name: 'coroot' },
        spec: { displayName: 'Coroot', authModes: [{ name: 'Anonymous' }] },
        status: {
          providers: [
            {
              name: 'percona-server-mongodb',
              mode: 'ExtensionManaged',
              disruption: 'None',
            },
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
    data: [
      { metadata: { name: 'pmm-a' }, spec: { classRef: { name: 'pmm' } } },
      { metadata: { name: 'coroot' }, spec: { classRef: { name: 'coroot' } } },
    ],
    isLoading: false,
    isSuccess: true,
  };
  return { useMonitoringDestinations: () => destinations };
});

vi.mock('hooks/api/db-instances/useUpdateDbInstance', () => ({
  useUpdateDbInstanceWithConflictRetry: (
    _instance: unknown,
    options: typeof mocks.mutationOptions.current
  ) => {
    mocks.mutationOptions.current = options;
    return { mutate: mocks.mutate };
  },
}));

const instance: Instance = {
  metadata: { name: 'orders-db', namespace: 'team-a', resourceVersion: '3' },
  spec: {
    providerRef: { name: 'percona-server-mongodb' },
    components: { engine: { type: 'mongod', replicas: 1 } },
    monitoring: {
      destinations: [
        { name: 'coroot', destinationRef: { name: 'coroot' } },
        // Its destination was deleted; editing must not drop it silently.
        { name: 'gone', destinationRef: { name: 'gone' } },
      ],
    },
  },
};

const getCard = (name: string) =>
  screen.getByRole('button', { name: new RegExp(`^${name}`) });

const orphanedEntries = [{ name: 'gone', destinationRef: { name: 'gone' } }];
const orphaned: Instance = {
  ...instance,
  spec: {
    providerRef: { name: 'percona-server-mongodb' },
    components: { engine: { type: 'mongod', replicas: 1 } },
    monitoring: { destinations: orphanedEntries },
  },
};

const renderModal = (modalInstance: Instance) =>
  render(
    <TestWrapper>
      <MonitoringEditModal
        instance={modalInstance}
        namespace="team-a"
        onClose={vi.fn()}
      />
    </TestWrapper>
  );

const getUnavailableCard = (name: string) =>
  within(screen.getByTestId('monitoring-unavailable-entries')).getByRole(
    'button',
    { name: new RegExp(`^${name}`) }
  );

// Saves and returns spec.monitoring as written to the Instance.
const save = async () => {
  const button = screen.getByTestId('form-dialog-save');
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
  await waitFor(() => expect(mocks.mutate).toHaveBeenCalled());
  return mocks.mutate.mock.lastCall?.[0].spec.monitoring;
};

afterEach(() => mocks.mutate.mockReset());

describe('MonitoringEditModal', () => {
  it('shows a structured 403 below the monitoring destinations widget', async () => {
    renderModal(instance);
    const error = new AxiosError('Forbidden', '403', undefined, undefined, {
      data: {
        reason: 'Forbidden',
        causes: [
          {
            reason: 'ReferenceNotPermitted',
            field: 'spec.monitoring.destinations[0].destinationRef.name',
            message: 'You cannot save this monitoring destination.',
          },
        ],
      },
      status: 403,
      statusText: 'Forbidden',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });

    act(() => mocks.mutationOptions.current?.onError?.(error));

    expect(
      await screen.findByText('You cannot save this monitoring destination.')
    ).toBeVisible();
    await waitFor(() =>
      expect(
        screen.getByTestId('monitoring-destinations-authorization-anchor')
      ).toHaveFocus()
    );
    expect(mocks.mutationOptions.current?.suppressForbiddenNotifications).toBe(
      true
    );
  });

  it('warns about the restart an added destination causes and saves the entries', async () => {
    renderModal(instance);

    expect(
      screen.queryByTestId('monitoring-disruption')
    ).not.toBeInTheDocument();

    fireEvent.click(getCard('pmm-a'));

    expect(screen.getByTestId('monitoring-disruption')).toHaveTextContent(
      'Enabling PMM restarts the instance pods one at a time; connections briefly drop.' +
        'This instance may be briefly unavailable while its single-replica components restart (engine).'
    );

    const save = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    await waitFor(() => expect(mocks.mutate).toHaveBeenCalled());
    expect(mocks.mutate.mock.calls[0][0]).toEqual({
      ...instance,
      spec: {
        ...instance.spec,
        monitoring: {
          destinations: [
            { name: 'coroot', destinationRef: { name: 'coroot' } },
            { name: 'gone', destinationRef: { name: 'gone' } },
            { name: 'pmm-a', destinationRef: { name: 'pmm-a' } },
          ],
        },
      },
    });
  });

  it('saves against the version it was opened with, not a destination added since', async () => {
    const modal = (current: Instance) => (
      <TestWrapper>
        <MonitoringEditModal
          instance={current}
          namespace="team-a"
          onClose={vi.fn()}
        />
      </TestWrapper>
    );
    const { rerender } = render(modal(orphaned));
    rerender(
      modal({
        ...instance,
        metadata: { ...instance.metadata, resourceVersion: '4' },
      })
    );

    fireEvent.click(getUnavailableCard('gone'));
    await save();

    // The server refuses the older version, so the added one isn't dropped.
    expect(mocks.mutate.mock.lastCall?.[0].metadata.resourceVersion).toBe('3');
  });

  it('removes an entry whose destination is gone', async () => {
    renderModal(orphaned);

    const gone = getUnavailableCard('gone');
    expect(gone).toHaveTextContent('The destination no longer exists');
    expect(gone).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(gone);
    expect(gone).toHaveTextContent('Removed when you save');

    expect(await save()).toBeUndefined();
  });

  it('puts a removed entry back as the instance had it', async () => {
    renderModal(orphaned);

    fireEvent.click(getUnavailableCard('gone'));
    expect(getUnavailableCard('gone')).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(getUnavailableCard('gone'));
    expect(getUnavailableCard('gone')).toHaveAttribute('aria-pressed', 'true');

    expect(await save()).toEqual({ destinations: orphanedEntries });
  });

  it('does not put a removed entry back once the limit is reached', () => {
    renderModal({
      ...orphaned,
      spec: {
        providerRef: { name: 'percona-server-mongodb' },
        monitoring: {
          destinations: [
            { name: 'coroot', destinationRef: { name: 'coroot' } },
            ...Array.from({ length: 7 }, (_, index) => ({
              name: `gone-${index}`,
              destinationRef: { name: `gone-${index}` },
            })),
          ],
        },
      },
    });

    fireEvent.click(getUnavailableCard('gone-0'));
    fireEvent.click(getCard('pmm-a'));

    const unavailable = screen.getByTestId('monitoring-unavailable-entries');
    expect(within(unavailable).getByText('gone-0')).toBeInTheDocument();
    expect(
      within(unavailable).queryByRole('button', { name: /^gone-0/ })
    ).not.toBeInTheDocument();
    expect(
      within(unavailable).getByText(
        'An instance can send to at most 8 destinations'
      )
    ).toBeInTheDocument();
  });
});

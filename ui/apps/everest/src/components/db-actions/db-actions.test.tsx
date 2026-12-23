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
import { DbActions } from './db-actions';

const mocks = vi.hoisted(() => ({
  review: { isAllowed: false, isLoading: false },
  backups: { data: [] as unknown[], isLoading: false },
  plugins: { plugins: [] as unknown[], loading: false },
  reviewRequest: vi.fn(),
  actions: {
    openRestoreDialog: false,
    handleCloseRestoreDialog: vi.fn(),
    handleDeleteDbInstance: vi.fn(),
    openDeleteDialog: false,
    handleConfirmDelete: vi.fn(),
    handleCloseDeleteDialog: vi.fn(),
    openDetailsDialog: false,
    handleCloseDetailsDialog: vi.fn(),
    handleRestoreDbCluster: vi.fn(),
    deleteMutation: {},
  },
}));

vi.mock('hooks/api/self-access-reviews', () => ({
  useOperationReview: (request: unknown) => {
    mocks.reviewRequest(request);
    return mocks.review;
  },
}));
vi.mock('hooks/api/db-instance', () => ({
  useDbInstanceActions: () => mocks.actions,
}));
vi.mock('hooks/api/backups/useBackups', () => ({
  useBackupsList: () => mocks.backups,
}));
vi.mock('hooks/api/restores/useCanRestore', () => ({
  useCanRestore: () => false,
}));
vi.mock('hooks/api/restores/useCanCreateClusterFromBackup', () => ({
  useCanCreateClusterFromBackup: () => false,
}));
vi.mock('hooks/api/useClusterName', () => ({
  useClusterName: () => 'main',
}));
vi.mock('contexts/plugins', () => ({
  usePlugins: () => mocks.plugins,
}));
vi.mock('./db-actions-modals', () => ({
  default: () => null,
}));

const dbInstance: Instance = {
  metadata: { name: 'orders-db', namespace: 'team-a' },
  spec: {
    providerRef: { name: 'percona-server-mongodb' },
  },
};

describe('DbActions', () => {
  beforeEach(() => {
    mocks.review = { isAllowed: false, isLoading: false };
    mocks.backups = { data: [], isLoading: false };
    mocks.plugins = { plugins: [], loading: false };
    mocks.reviewRequest.mockReset();
    mocks.actions.handleDeleteDbInstance.mockReset();
  });

  it('renders no menu when the user may do nothing with the instance', () => {
    render(<DbActions dbInstance={dbInstance} />);

    expect(screen.queryByTestId('actions-menu-button')).not.toBeInTheDocument();
    expect(mocks.reviewRequest).toHaveBeenCalledWith({
      operation: 'deleteInstance',
      params: {
        cluster: 'main',
        namespace: 'team-a',
        instance: 'orders-db',
      },
    });
  });

  it('renders no Actions button on the instance page when nothing is allowed', () => {
    render(<DbActions dbInstance={dbInstance} showStatusActions />);

    expect(screen.queryByTestId('actions-button')).not.toBeInTheDocument();
  });

  it('holds a disabled trigger while the reviews are pending', () => {
    mocks.review = { isAllowed: false, isLoading: true };
    render(<DbActions dbInstance={dbInstance} />);

    expect(screen.getByTestId('actions-menu-button')).toBeDisabled();
  });

  it('holds a disabled trigger while plugin contributions are loading', () => {
    mocks.plugins = { plugins: [], loading: true };
    render(<DbActions dbInstance={dbInstance} />);

    expect(screen.getByTestId('actions-menu-button')).toBeDisabled();
  });

  it('opens a menu with only a plugin action', () => {
    mocks.plugins = {
      plugins: [
        {
          name: 'proxysql',
          extensions: [
            {
              type: 'clusterAction',
              label: 'Add ProxySQL',
              component: () => null,
            },
          ],
        },
      ],
      loading: false,
    };
    render(<DbActions dbInstance={dbInstance} />);
    fireEvent.click(screen.getByTestId('actions-menu-button'));

    expect(screen.getByTestId('orders-db-plugin-proxysql')).toBeInTheDocument();
    expect(screen.queryByTestId('orders-db-delete')).not.toBeInTheDocument();
  });

  it('only shows plugin actions for their providers', () => {
    mocks.plugins = {
      plugins: [
        {
          name: 'duckdb',
          extensions: [
            {
              type: 'clusterAction',
              label: 'Open DuckDB Explorer',
              providers: ['ducklake'],
              component: () => null,
            },
          ],
        },
      ],
      loading: false,
    };
    const { rerender } = render(<DbActions dbInstance={dbInstance} />);

    expect(screen.queryByTestId('actions-menu-button')).not.toBeInTheDocument();

    rerender(
      <DbActions
        dbInstance={{
          ...dbInstance,
          spec: { providerRef: { name: 'ducklake' } },
        }}
      />
    );
    fireEvent.click(screen.getByTestId('actions-menu-button'));

    expect(screen.getByTestId('orders-db-plugin-duckdb')).toBeInTheDocument();
  });

  it('closes an open plugin action after its admission is revoked', () => {
    const pluginAction = {
      plugins: [
        {
          name: 'proxysql',
          extensions: [
            {
              type: 'clusterAction',
              label: 'Add ProxySQL',
              component: () => null,
            },
          ],
        },
      ],
      loading: false,
    };
    mocks.plugins = pluginAction;
    const view = render(<DbActions dbInstance={dbInstance} />);
    fireEvent.click(screen.getByTestId('actions-menu-button'));
    fireEvent.click(screen.getByTestId('orders-db-plugin-proxysql'));
    expect(screen.getByRole('dialog')).toBeInTheDocument();

    mocks.plugins = { plugins: [], loading: false };
    view.rerender(<DbActions dbInstance={dbInstance} />);

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('opens the allowed delete action', () => {
    mocks.review = { isAllowed: true, isLoading: false };
    render(<DbActions dbInstance={dbInstance} />);
    fireEvent.click(screen.getByTestId('actions-menu-button'));
    fireEvent.click(screen.getByTestId('orders-db-delete'));

    expect(mocks.actions.handleDeleteDbInstance).toHaveBeenCalledTimes(1);
  });
});

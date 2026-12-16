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
  review: { isAllowed: false },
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

vi.mock('hooks/api/self-access-reviews/useOperationReview', () => ({
  useOperationReview: (request: unknown) => {
    mocks.reviewRequest(request);
    return mocks.review;
  },
}));
vi.mock('hooks/api/db-instance', () => ({
  useDbInstanceActions: () => mocks.actions,
}));
vi.mock('hooks/api/backups/useBackups', () => ({
  useBackupsList: () => ({ data: [] }),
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
  usePlugins: () => ({ plugins: [] }),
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
    mocks.review = { isAllowed: false };
    mocks.reviewRequest.mockReset();
    mocks.actions.handleDeleteDbInstance.mockReset();
  });

  it('hides delete when the exact instance is not allowed', () => {
    render(<DbActions dbInstance={dbInstance} />);
    fireEvent.click(screen.getByTestId('actions-menu-button'));

    expect(screen.queryByTestId('orders-db-delete')).not.toBeInTheDocument();
    expect(mocks.reviewRequest).toHaveBeenCalledWith({
      operation: 'deleteInstance',
      params: {
        cluster: 'main',
        namespace: 'team-a',
        instance: 'orders-db',
      },
    });
  });

  it('opens the allowed delete action', () => {
    mocks.review = { isAllowed: true };
    render(<DbActions dbInstance={dbInstance} />);
    fireEvent.click(screen.getByTestId('actions-menu-button'));
    fireEvent.click(screen.getByTestId('orders-db-delete'));

    expect(mocks.actions.handleDeleteDbInstance).toHaveBeenCalledTimes(1);
  });
});

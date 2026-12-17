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
import { Restore } from 'shared-types/restores.types';
import { RestoreActionButtons } from './restores-menu-actions';

const mocks = vi.hoisted(() => ({
  review: { isAllowed: false },
  reviewRequest: vi.fn(),
}));

vi.mock('hooks/api/self-access-reviews/useOperationReview', () => ({
  useOperationReview: (request: unknown) => {
    mocks.reviewRequest(request);
    return mocks.review;
  },
}));
vi.mock('hooks/api/useClusterName', () => ({
  useClusterName: () => 'main',
}));

const restore: Restore = {
  name: 'restore-1',
  startTime: '2026-12-16T00:00:00Z',
  type: 'full',
  state: 'Succeeded',
  backupSource: 'backup-1',
};

describe('RestoreActionButtons', () => {
  beforeEach(() => {
    mocks.review = { isAllowed: false };
    mocks.reviewRequest.mockReset();
  });

  it('hides delete when the exact restore is not allowed', () => {
    render(
      <RestoreActionButtons
        restore={restore}
        namespace="team-a"
        instanceName="orders-db"
        handleDeleteRestore={vi.fn()}
      />
    );

    expect(
      screen.queryByTestId('row-actions-menu-button')
    ).not.toBeInTheDocument();
    expect(mocks.reviewRequest).toHaveBeenCalledWith({
      operation: 'deleteRestore',
      params: {
        cluster: 'main',
        namespace: 'team-a',
        instance: 'orders-db',
        restore: 'restore-1',
      },
    });
  });

  it('opens the allowed delete action', () => {
    mocks.review = { isAllowed: true };
    const handleDeleteRestore = vi.fn();
    render(
      <RestoreActionButtons
        restore={restore}
        namespace="team-a"
        instanceName="orders-db"
        handleDeleteRestore={handleDeleteRestore}
      />
    );

    fireEvent.click(screen.getByTestId('row-actions-menu-button'));
    fireEvent.click(screen.getByRole('menuitem', { name: /Delete/ }));

    expect(handleDeleteRestore).toHaveBeenCalledWith('restore-1');
  });
});

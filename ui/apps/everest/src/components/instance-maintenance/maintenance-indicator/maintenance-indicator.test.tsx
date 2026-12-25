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
import { TestWrapper } from 'utils/test';
import { MaintenanceIndicator } from './maintenance-indicator';

const mocks = vi.hoisted(() => ({ canApprove: true }));

vi.mock('hooks/api/db-instances', () => ({
  useCanApproveMaintenance: () => mocks.canApprove,
  useApproveMaintenance: () => ({ mutate: vi.fn(), isPending: false }),
  useRetryMaintenance: () => ({ mutate: vi.fn(), isPending: false }),
}));

const instance: Instance = {
  metadata: { name: 'mongo-prod', namespace: 'prod' },
  spec: { providerRef: { name: 'percona-server-mongodb' } },
  status: {
    pendingMaintenance: [
      {
        description: 'Apply new engine configuration',
        severity: 'RollingRestart',
        approvalToken: 'upgrade-to-0.3',
      },
    ],
  },
};

type HeldAction = NonNullable<
  NonNullable<Instance['status']>['pendingMaintenance']
>[number];

const held = (severity: HeldAction['severity']): HeldAction => ({
  description: `${severity} action`,
  severity,
  approvalToken: severity,
});

const renderInRow = (onRowClick: () => void) =>
  render(
    <TestWrapper>
      <div onClick={onRowClick}>
        <MaintenanceIndicator instance={instance} />
      </div>
    </TestWrapper>
  );

describe('MaintenanceIndicator', () => {
  beforeEach(() => {
    mocks.canApprove = true;
  });

  it('opens the only action for approval without following the row', () => {
    const onRowClick = vi.fn();
    renderInRow(onRowClick);

    fireEvent.click(screen.getByRole('button', { name: 'To approve' }));

    expect(screen.getByText('Approve maintenance')).toBeInTheDocument();
    expect(onRowClick).not.toHaveBeenCalled();
  });

  it('only informs a user who may not approve', () => {
    mocks.canApprove = false;
    renderInRow(vi.fn());

    expect(screen.getByText('To approve')).toBeInTheDocument();
    expect(screen.queryByRole('button')).not.toBeInTheDocument();
  });

  it.each([
    { pending: [held('RollingRestart')], label: 'To approve' },
    { pending: [held('Downtime')], label: 'To approve · downtime' },
    {
      pending: [held('RollingRestart'), held('Downtime')],
      label: '2 to approve · downtime',
    },
  ])('reads "$label"', ({ pending, label }) => {
    render(
      <TestWrapper>
        <MaintenanceIndicator
          instance={{ ...instance, status: { pendingMaintenance: pending } }}
        />
      </TestWrapper>
    );

    expect(screen.getByRole('button', { name: label })).toBeInTheDocument();
  });
});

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
import { Instance } from 'shared-types/api.types';
import { TestWrapper } from 'utils/test';
import { MaintenanceReviewDialog } from './maintenance-review-dialog';

const mocks = vi.hoisted(() => ({
  approve: { mutate: vi.fn(), isPending: false },
  retry: { mutate: vi.fn(), isPending: false },
}));

vi.mock('hooks/api/db-instances', () => ({
  useApproveMaintenance: () => mocks.approve,
  useRetryMaintenance: () => mocks.retry,
  MaintenanceRetryTimeoutError: class extends Error {},
}));
vi.mock('notistack', () => ({ enqueueSnackbar: vi.fn() }));

type HeldAction = NonNullable<
  NonNullable<Instance['status']>['pendingMaintenance']
>[number];

const ROLLING_RESTART: HeldAction = {
  description: 'Apply new engine configuration',
  severity: 'RollingRestart',
  approvalToken: 'upgrade-to-0.3',
};
const DOWNTIME: HeldAction = {
  description: 'Rotate TLS certificates',
  severity: 'Downtime',
  approvalToken: 'rotate-certs-2026H2',
};

const condition = (type: string, status: 'True' | 'False', reason = type) => ({
  type,
  status,
  reason,
  message: '',
  lastTransitionTime: '2026-12-12T10:00:00Z',
});

const makeInstance = ({
  pending,
  reason = 'AwaitingApproval',
  approved,
  readyReason = 'Ready',
  stopped = false,
}: {
  pending: HeldAction[];
  reason?: string;
  approved?: string;
  readyReason?: string;
  stopped?: boolean;
}): Instance => ({
  metadata: { name: 'pg-orders', namespace: 'prod', generation: 2 },
  spec: {
    providerRef: { name: 'pg' },
    maintenance: { approved },
  },
  status: {
    phase: 'Provisioned',
    observedGeneration: 2,
    conditions: [
      condition(
        'Ready',
        readyReason === 'Ready' ? 'True' : 'False',
        readyReason
      ),
      condition('Stopped', stopped ? 'True' : 'False'),
      condition('MaintenancePending', 'True', reason),
    ],
    pendingMaintenance: pending,
  },
});

const dialogFor = (instance: Instance) => (
  <TestWrapper>
    <MaintenanceReviewDialog instance={instance} closeModal={vi.fn()} />
  </TestWrapper>
);

const renderDialog = (instance: Instance) => {
  const { rerender } = render(dialogFor(instance));

  // What a poll does to an open dialog.
  return { update: (next: Instance) => rerender(dialogFor(next)) };
};

const ACKNOWLEDGE =
  'I understand that pg-orders will be unavailable during this maintenance.';

const submitButton = (name: string) => screen.getByRole('button', { name });

describe('MaintenanceReviewDialog', () => {
  beforeEach(() => {
    mocks.approve.mutate.mockReset();
    mocks.retry.mutate.mockReset();
  });

  it('approves a rolling restart in one step', async () => {
    renderDialog(makeInstance({ pending: [ROLLING_RESTART] }));

    expect(screen.getByText('Impact: Rolling restart')).toBeInTheDocument();
    await waitFor(() =>
      expect(submitButton('Approve and start')).toBeEnabled()
    );
    fireEvent.click(submitButton('Approve and start'));

    await waitFor(() =>
      expect(mocks.approve.mutate).toHaveBeenCalledWith(
        'upgrade-to-0.3',
        expect.anything()
      )
    );
  });

  it('asks to acknowledge the outage before approving downtime', async () => {
    renderDialog(makeInstance({ pending: [DOWNTIME] }));

    expect(submitButton('Approve and start')).toBeDisabled();
    fireEvent.click(
      screen.getByLabelText(
        'I understand that pg-orders will be unavailable during this maintenance.'
      )
    );

    await waitFor(() =>
      expect(submitButton('Approve and start')).toBeEnabled()
    );
  });

  it('holds approval back while the instance applies changes', async () => {
    renderDialog(
      makeInstance({
        pending: [ROLLING_RESTART],
        readyReason: 'ApplyingChanges',
      })
    );

    expect(
      screen.getByText(
        'The instance is applying changes. You can approve maintenance once it finishes.'
      )
    ).toBeInTheDocument();
    expect(submitButton('Approve and start')).toBeDisabled();
  });

  it('lists several actions and reviews the one picked', async () => {
    renderDialog(makeInstance({ pending: [ROLLING_RESTART, DOWNTIME] }));

    fireEvent.click(
      screen.getByTestId('maintenance-review-rotate-certs-2026H2')
    );

    expect(screen.getByText('Impact: Downtime')).toBeInTheDocument();
    expect(screen.getByText('Rotate TLS certificates')).toBeInTheDocument();
  });

  it('retries a failed action by re-setting its approval', async () => {
    renderDialog(
      makeInstance({
        pending: [DOWNTIME],
        reason: 'RetriesExhausted',
        approved: DOWNTIME.approvalToken,
        readyReason: 'RetriesExhausted',
      })
    );

    fireEvent.click(
      screen.getByLabelText(
        'I understand that pg-orders will be unavailable during this maintenance.'
      )
    );
    await waitFor(() => expect(submitButton('Retry')).toBeEnabled());
    fireEvent.click(submitButton('Retry'));

    await waitFor(() =>
      expect(mocks.retry.mutate).toHaveBeenCalledWith(
        { kind: 'reapprove', token: 'rotate-certs-2026H2' },
        expect.anything()
      )
    );
  });

  describe('when the instance updates while the dialog is open', () => {
    it('never approves the action that replaced the one it was opened for', async () => {
      const { update } = renderDialog(makeInstance({ pending: [DOWNTIME] }));
      fireEvent.click(screen.getByLabelText(ACKNOWLEDGE));
      await waitFor(() =>
        expect(submitButton('Approve and start')).toBeEnabled()
      );

      update(
        makeInstance({
          pending: [
            { ...DOWNTIME, description: 'Upgrade', approvalToken: 'upgrade' },
          ],
        })
      );

      expect(screen.getByText('Rotate TLS certificates')).toBeInTheDocument();
      expect(
        screen.getByText(/This action is no longer waiting for approval/)
      ).toBeInTheDocument();
      expect(submitButton('Approve and start')).toBeDisabled();
    });

    it('says that the impact grew and asks to acknowledge the outage', async () => {
      const { update } = renderDialog(
        makeInstance({ pending: [ROLLING_RESTART] })
      );
      await waitFor(() =>
        expect(submitButton('Approve and start')).toBeEnabled()
      );

      update(
        makeInstance({
          pending: [{ ...ROLLING_RESTART, severity: 'Downtime' }],
        })
      );

      expect(
        screen.getByText(
          /Its impact was "Rolling restart" and is now "Downtime"/
        )
      ).toBeInTheDocument();
      await waitFor(() =>
        expect(submitButton('Approve and start')).toBeDisabled()
      );
      expect(screen.getByLabelText(ACKNOWLEDGE)).not.toBeChecked();
    });

    it('stops asking to acknowledge an outage that is no longer expected', async () => {
      const { update } = renderDialog(makeInstance({ pending: [DOWNTIME] }));

      update(
        makeInstance({ pending: [{ ...DOWNTIME, severity: 'RollingRestart' }] })
      );

      expect(screen.queryByLabelText(ACKNOWLEDGE)).not.toBeInTheDocument();
      await waitFor(() =>
        expect(submitButton('Approve and start')).toBeEnabled()
      );
    });

    it('keeps the acknowledgement when only the wording changes, and says so', async () => {
      const { update } = renderDialog(makeInstance({ pending: [DOWNTIME] }));
      fireEvent.click(screen.getByLabelText(ACKNOWLEDGE));

      update(
        makeInstance({
          pending: [{ ...DOWNTIME, description: 'Rotate all certificates' }],
        })
      );

      expect(
        screen.getByText('This action changed while the window was open')
      ).toBeInTheDocument();
      expect(screen.getByLabelText(ACKNOWLEDGE)).toBeChecked();
    });
  });
});

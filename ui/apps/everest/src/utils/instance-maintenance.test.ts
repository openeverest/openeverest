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

import { describe, expect, it } from 'vitest';
import {
  InstanceMaintenanceSource,
  MaintenanceSpec,
  PendingMaintenanceAction,
} from 'shared-types/instance-maintenance.types';
import {
  getInstanceMaintenance,
  getMaintenanceApprovalBlock,
  getMaintenanceRetryPlan,
  getMostSevereMaintenanceAction,
  hasReviewableMaintenance,
  isMaintenanceApproved,
} from './instance-maintenance';
import { HEALTHY, condition } from './instance-status.test-utils';

const ROLLING_RESTART: PendingMaintenanceAction = {
  description: 'Apply new engine configuration',
  severity: 'RollingRestart',
  approvalToken: 'upgrade-to-0.3',
};
const DOWNTIME: PendingMaintenanceAction = {
  description: 'Rotate TLS certificates',
  severity: 'Downtime',
  approvalToken: 'rotate-certs-2026H2',
};
const PENDING_SINCE = '2026-12-12T10:00:00Z';

const maintenancePending = (reason: string) => ({
  ...condition('MaintenancePending', 'True', reason),
  lastTransitionTime: PENDING_SINCE,
});

const withMaintenance = ({
  pending,
  reason = 'AwaitingApproval',
  maintenance,
  conditions = HEALTHY,
  generation = 2,
}: {
  pending: PendingMaintenanceAction[];
  reason?: string;
  maintenance?: MaintenanceSpec;
  conditions?: ReturnType<typeof condition>[];
  generation?: number;
}): InstanceMaintenanceSource => ({
  metadata: { generation },
  spec: { maintenance },
  status: {
    phase: 'Provisioned',
    observedGeneration: 2,
    conditions: [...conditions, maintenancePending(reason)],
    pendingMaintenance: pending,
  },
});

describe('isMaintenanceApproved', () => {
  // The cases of TestRequestMaintenance_Gating in
  // provider-runtime/controller/maintenance_test.go.
  it.each<{
    name: string;
    maintenance?: MaintenanceSpec;
    severity: string;
    token: string;
    want: boolean;
  }>([
    {
      name: 'nil maintenance holds a rolling restart',
      severity: 'RollingRestart',
      token: 'upgrade-to-0.3',
      want: false,
    },
    {
      name: 'nil maintenance auto-applies non-disruptive',
      severity: 'NonDisruptive',
      token: 'upgrade-to-0.3',
      want: true,
    },
    {
      name: 'tolerance at rolling restart auto-applies rolling restart',
      maintenance: { autoApproveUpTo: 'RollingRestart' },
      severity: 'RollingRestart',
      token: 'upgrade-to-0.3',
      want: true,
    },
    {
      name: 'tolerance at rolling restart holds downtime',
      maintenance: { autoApproveUpTo: 'RollingRestart' },
      severity: 'Downtime',
      token: 'upgrade-to-0.3',
      want: false,
    },
    {
      name: 'matching token approves above tolerance',
      maintenance: { approved: 'upgrade-to-0.3' },
      severity: 'Downtime',
      token: 'upgrade-to-0.3',
      want: true,
    },
    {
      name: 'stale token from an earlier action does not authorize a new one',
      maintenance: { approved: 'upgrade-to-0.3' },
      severity: 'RollingRestart',
      token: 'rotate-certs-2026H2',
      want: false,
    },
    {
      name: 'empty token never matches an empty approval',
      maintenance: {},
      severity: 'RollingRestart',
      token: '',
      want: false,
    },
    {
      name: 'unknown severity is held even at the widest tolerance',
      maintenance: { autoApproveUpTo: 'Downtime' },
      severity: 'Catastrophic',
      token: 'upgrade-to-0.3',
      want: false,
    },
  ])('$name', ({ maintenance, severity, token, want }) => {
    expect(
      isMaintenanceApproved(
        { description: 'some action', severity, approvalToken: token },
        maintenance
      )
    ).toBe(want);
  });
});

describe('getInstanceMaintenance', () => {
  it('reports nothing when nothing is held', () => {
    expect(getInstanceMaintenance(withMaintenance({ pending: [] })).state).toBe(
      'none'
    );
  });

  it('waits for approval and says since when', () => {
    expect(
      getInstanceMaintenance(withMaintenance({ pending: [ROLLING_RESTART] }))
    ).toEqual({
      state: 'awaitingApproval',
      awaitingApproval: [ROLLING_RESTART],
      approved: [],
      pendingSince: PENDING_SINCE,
    });
  });

  it('is starting once approved and before the provider sees it', () => {
    const maintenance = getInstanceMaintenance(
      withMaintenance({
        pending: [ROLLING_RESTART, DOWNTIME],
        maintenance: { approved: ROLLING_RESTART.approvalToken },
        generation: 3,
      })
    );

    expect(maintenance.state).toBe('starting');
    expect(maintenance.approved).toEqual([ROLLING_RESTART]);
    expect(maintenance.awaitingApproval).toEqual([DOWNTIME]);
  });

  it('splits approved and unapproved actions while the instance is stopped', () => {
    const maintenance = getInstanceMaintenance(
      withMaintenance({
        pending: [ROLLING_RESTART, DOWNTIME],
        reason: 'Stopped',
        maintenance: { approved: DOWNTIME.approvalToken },
      })
    );

    expect(maintenance.state).toBe('onHold');
    expect(maintenance.approved).toEqual([DOWNTIME]);
    expect(maintenance.awaitingApproval).toEqual([ROLLING_RESTART]);
  });

  it('names as failed the held actions the approval covers', () => {
    const maintenance = getInstanceMaintenance(
      withMaintenance({
        pending: [ROLLING_RESTART, DOWNTIME],
        reason: 'RetriesExhausted',
        maintenance: { autoApproveUpTo: 'RollingRestart' },
      })
    );

    expect(maintenance.state).toBe('failed');
    expect(maintenance.approved).toEqual([ROLLING_RESTART]);
    expect(maintenance.awaitingApproval).toEqual([DOWNTIME]);
  });

  it('is starting again when the failure is of an older spec', () => {
    const instance = withMaintenance({
      pending: [ROLLING_RESTART],
      maintenance: { autoApproveUpTo: 'RollingRestart' },
      generation: 3,
      conditions: [],
    });

    expect(
      getInstanceMaintenance({
        ...instance,
        status: {
          ...instance.status,
          conditions: [
            {
              ...maintenancePending('RetriesExhausted'),
              observedGeneration: 2,
            },
          ],
        },
      }).state
    ).toBe('starting');
  });

  it('waits for approval when the approval behind a failure was withdrawn', () => {
    expect(
      getInstanceMaintenance(
        withMaintenance({ pending: [DOWNTIME], reason: 'RetriesExhausted' })
      ).state
    ).toBe('awaitingApproval');
  });
});

describe('getMostSevereMaintenanceAction', () => {
  it('ranks a level this client does not know above downtime', () => {
    const unknown = { ...DOWNTIME, severity: 'Catastrophic' };

    expect(
      getMostSevereMaintenanceAction([ROLLING_RESTART, unknown, DOWNTIME])
    ).toBe(unknown);
  });
});

describe('getMaintenanceApprovalBlock', () => {
  const blockOf = (instance: InstanceMaintenanceSource) =>
    getMaintenanceApprovalBlock(instance, getInstanceMaintenance(instance));

  it('allows approving on a ready instance', () => {
    expect(blockOf(withMaintenance({ pending: [DOWNTIME] }))).toBeUndefined();
  });

  it('holds approval back while the instance is stopped', () => {
    expect(
      blockOf(
        withMaintenance({
          pending: [DOWNTIME],
          reason: 'Stopped',
          conditions: [condition('Stopped', 'True')],
        })
      )
    ).toBe('instanceNotRunning');
  });

  it('holds approval back as soon as a stop is requested', () => {
    expect(
      blockOf({
        ...withMaintenance({ pending: [DOWNTIME] }),
        spec: { lifecycle: { runPolicy: 'Stopped' } },
      })
    ).toBe('instanceNotRunning');
  });

  it('holds approval back while an approval is starting', () => {
    expect(
      blockOf(
        withMaintenance({
          pending: [ROLLING_RESTART, DOWNTIME],
          maintenance: { approved: DOWNTIME.approvalToken },
          generation: 3,
        })
      )
    ).toBe('maintenanceStarting');
  });

  it('holds approval back while changes roll out', () => {
    expect(
      blockOf(
        withMaintenance({
          pending: [DOWNTIME],
          conditions: [condition('Ready', 'False', 'ApplyingChanges')],
        })
      )
    ).toBe('changesInProgress');
  });

  it('holds approval back until a failed action is dealt with', () => {
    expect(
      blockOf(
        withMaintenance({
          pending: [ROLLING_RESTART, DOWNTIME],
          reason: 'RetriesExhausted',
          maintenance: { approved: ROLLING_RESTART.approvalToken },
        })
      )
    ).toBe('maintenanceFailed');
  });
});

describe('getMaintenanceRetryPlan', () => {
  it('approves the token of an action the auto-apply level approved', () => {
    expect(
      getMaintenanceRetryPlan(
        withMaintenance({
          pending: [ROLLING_RESTART],
          reason: 'RetriesExhausted',
          maintenance: {
            autoApproveUpTo: 'RollingRestart',
            approved: 'upgrade-to-0.1',
          },
        })
      )
    ).toEqual({ kind: 'approve', token: ROLLING_RESTART.approvalToken });
  });

  it('clears and re-sets the approval of an action approved by its token', () => {
    expect(
      getMaintenanceRetryPlan(
        withMaintenance({
          pending: [DOWNTIME],
          reason: 'RetriesExhausted',
          maintenance: { approved: DOWNTIME.approvalToken },
        })
      )
    ).toEqual({ kind: 'reapprove', token: DOWNTIME.approvalToken });
  });

  it('has no plan for a failed action without a token', () => {
    expect(
      getMaintenanceRetryPlan(
        withMaintenance({
          pending: [{ ...ROLLING_RESTART, approvalToken: '' }],
          reason: 'RetriesExhausted',
          maintenance: { autoApproveUpTo: 'RollingRestart' },
        })
      )
    ).toBeUndefined();
  });
});

describe('hasReviewableMaintenance', () => {
  it('has nothing to review when every waiting action lacks a token', () => {
    expect(
      hasReviewableMaintenance(
        withMaintenance({ pending: [{ ...DOWNTIME, approvalToken: '' }] })
      )
    ).toBe(false);
  });

  it('has nothing to review on a stopped instance', () => {
    expect(
      hasReviewableMaintenance(
        withMaintenance({
          pending: [DOWNTIME],
          reason: 'Stopped',
        })
      )
    ).toBe(false);
  });

  it('reviews a failed action that can be retried', () => {
    expect(
      hasReviewableMaintenance(
        withMaintenance({
          pending: [DOWNTIME],
          reason: 'RetriesExhausted',
          maintenance: { approved: DOWNTIME.approvalToken },
        })
      )
    ).toBe(true);
  });
});

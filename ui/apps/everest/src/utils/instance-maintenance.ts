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
  InstanceMaintenance,
  InstanceMaintenanceSource,
  MaintenanceApprovalBlock,
  MaintenanceCondition,
  MaintenancePendingReason,
  MaintenanceRetryPlan,
  MaintenanceSeverity,
  MaintenanceSpec,
  MaintenanceState,
  PendingMaintenanceAction,
} from 'shared-types/instance-maintenance.types';
import { InstanceConditionType } from 'shared-types/instance.types';
import { getInstanceStatusDisplay } from 'utils/instance-status';

const SEVERITY_RANK: Record<string, number> = {
  [MaintenanceSeverity.NonDisruptive]: 0,
  [MaintenanceSeverity.RollingRestart]: 1,
  [MaintenanceSeverity.Downtime]: 2,
};
const UNKNOWN_SEVERITY_RANK = 3;

// Mirrors severityRank in provider-runtime/controller/maintenance.go: a level
// this client does not know ranks above Downtime, so the auto-apply level
// never approves it.
export const getMaintenanceSeverityRank = (severity: string | undefined) =>
  severity !== undefined &&
  Object.prototype.hasOwnProperty.call(SEVERITY_RANK, severity)
    ? SEVERITY_RANK[severity]
    : UNKNOWN_SEVERITY_RANK;

// Whether the provider may perform the action as far as the approval goes:
// the same test as maintenanceApproved in provider-runtime.
export const isMaintenanceApproved = (
  action: PendingMaintenanceAction,
  maintenance: MaintenanceSpec | undefined
) => {
  const tolerance =
    maintenance?.autoApproveUpTo || MaintenanceSeverity.NonDisruptive;

  if (
    getMaintenanceSeverityRank(action.severity) <=
    getMaintenanceSeverityRank(tolerance)
  ) {
    return true;
  }

  return (
    !!action.approvalToken && action.approvalToken === maintenance?.approved
  );
};

// An action without a token can only be applied by raising the auto-apply
// level: an empty approval never matches it.
export const canApproveMaintenanceAction = (action: PendingMaintenanceAction) =>
  !!action.approvalToken;

export const getMostSevereMaintenanceAction = (
  actions: PendingMaintenanceAction[]
) =>
  actions.reduce<PendingMaintenanceAction | undefined>(
    (mostSevere, action) =>
      !mostSevere ||
      getMaintenanceSeverityRank(action.severity) >
        getMaintenanceSeverityRank(mostSevere.severity)
        ? action
        : mostSevere,
    undefined
  );

const RUN_POLICY_STOPPED = 'Stopped';

// A failure of an older spec says nothing about the current one: approving
// again is what re-arms the retries, and the provider may take a while to
// report on it.
const isOutdated = (
  condition: MaintenanceCondition,
  instance: InstanceMaintenanceSource | undefined
) =>
  condition.observedGeneration !== undefined &&
  condition.observedGeneration < (instance?.metadata?.generation ?? 0);

const getState = (
  instance: InstanceMaintenanceSource | undefined,
  condition: MaintenanceCondition | undefined,
  approved: PendingMaintenanceAction[]
): MaintenanceState => {
  if (
    condition?.reason === MaintenancePendingReason.Stopped ||
    instance?.spec?.lifecycle?.runPolicy === RUN_POLICY_STOPPED
  ) {
    return 'onHold';
  }
  // The runtime holds an approved action only once its retries are
  // exhausted, or while it has not seen the approval yet.
  if (!approved.length) {
    return 'awaitingApproval';
  }
  return condition?.reason === MaintenancePendingReason.RetriesExhausted &&
    !isOutdated(condition, instance)
    ? 'failed'
    : 'starting';
};

// The pending list is rebuilt on every reconcile, so whatever it holds is
// held now. The condition says why: stopped, retries exhausted, or waiting.
export const getInstanceMaintenance = (
  instance: InstanceMaintenanceSource | undefined
): InstanceMaintenance => {
  const pending = instance?.status?.pendingMaintenance ?? [];

  if (!pending.length) {
    return { state: 'none', awaitingApproval: [], approved: [] };
  }

  const maintenance = instance?.spec?.maintenance;
  const approved = pending.filter((action) =>
    isMaintenanceApproved(action, maintenance)
  );
  const awaitingApproval = pending.filter(
    (action) => !isMaintenanceApproved(action, maintenance)
  );
  const conditions: MaintenanceCondition[] = instance?.status?.conditions ?? [];
  const condition = conditions.find(
    ({ type, status }) =>
      type === InstanceConditionType.MaintenancePending && status === 'True'
  );

  return {
    state: getState(instance, condition, approved),
    awaitingApproval,
    approved,
    pendingSince: condition?.lastTransitionTime,
  };
};

// Approving is held back while anything is rolling out, not only an approved
// action: once applied, an approval stays in the spec, so the spec alone
// can't tell a running action from an old one.
export const getMaintenanceApprovalBlock = (
  instance: InstanceMaintenanceSource | undefined,
  maintenance: InstanceMaintenance
): MaintenanceApprovalBlock | undefined => {
  if (maintenance.state === 'starting') {
    return 'maintenanceStarting';
  }
  if (maintenance.state === 'failed') {
    return 'maintenanceFailed';
  }
  // The API refuses any change of the spec while the instance is stopped, an
  // approval included.
  if (maintenance.state === 'onHold') {
    return 'instanceNotRunning';
  }

  const { tone } = getInstanceStatusDisplay(instance);

  return tone === 'progress' || tone === 'deleting' || tone === 'unknown'
    ? 'changesInProgress'
    : undefined;
};

export const getMaintenanceRetryPlan = (
  instance: InstanceMaintenanceSource | undefined
): MaintenanceRetryPlan | undefined => {
  const maintenance = getInstanceMaintenance(instance);

  if (maintenance.state !== 'failed') {
    return undefined;
  }

  const approvedToken = instance?.spec?.maintenance?.approved;
  if (
    approvedToken &&
    maintenance.approved.some(
      ({ approvalToken }) => approvalToken === approvedToken
    )
  ) {
    return { kind: 'reapprove', token: approvedToken };
  }

  const token = maintenance.approved.find(
    canApproveMaintenanceAction
  )?.approvalToken;

  return token ? { kind: 'approve', token } : undefined;
};

// Whether the owner has something to act on: an action to approve, or a
// failed action to retry.
export const hasReviewableMaintenance = (
  instance: InstanceMaintenanceSource | undefined
) => {
  const { state, awaitingApproval } = getInstanceMaintenance(instance);

  if (state === 'onHold') {
    return false;
  }
  return state === 'failed'
    ? !!getMaintenanceRetryPlan(instance)
    : awaitingApproval.some(canApproveMaintenanceAction);
};

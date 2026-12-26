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

import { Instance } from 'shared-types/api.types';
import {
  InstanceCondition,
  InstanceStatusSource,
} from 'shared-types/instance.types';

export type MaintenanceSpec = NonNullable<Instance['spec']['maintenance']>;

type GeneratedPendingMaintenanceAction = NonNullable<
  NonNullable<Instance['status']>['pendingMaintenance']
>[number];

// The severity scale is extensible: a provider newer than this client may
// report a level the generated enum does not list.
export type PendingMaintenanceAction = Omit<
  GeneratedPendingMaintenanceAction,
  'severity'
> & { severity: string };

// The scale the API defines, in rising order of impact. A provider newer than
// this client may report a level that is not here.
export const MaintenanceSeverity = {
  NonDisruptive: 'NonDisruptive',
  RollingRestart: 'RollingRestart',
  Downtime: 'Downtime',
} as const;

// Mirrors the reasons in api/core/v1alpha1/instance_types.go.
export const MaintenancePendingReason = {
  AwaitingApproval: 'AwaitingApproval',
  RetriesExhausted: 'RetriesExhausted',
  Stopped: 'Stopped',
} as const;

// What the maintenance state is read from: the parts of an Instance it
// depends on, so tests and list rows can build one without a whole Instance.
export type MaintenanceCondition = Pick<
  InstanceCondition,
  'type' | 'status' | 'reason' | 'message'
> & { lastTransitionTime?: string; observedGeneration?: number };

export type InstanceMaintenanceSource = InstanceStatusSource & {
  spec?: Pick<Instance['spec'], 'maintenance' | 'lifecycle'>;
  status?: {
    conditions?: MaintenanceCondition[];
    pendingMaintenance?: PendingMaintenanceAction[];
  };
};

export type MaintenanceState =
  | 'none'
  // Something waits for the owner and nothing approved is held.
  | 'awaitingApproval'
  // An approval was given and the provider has not picked it up yet.
  | 'starting'
  // The instance is stopping, stopped or starting: every disruptive action
  // waits, approved or not, until it runs again.
  | 'onHold'
  // An approved action kept failing and is no longer retried.
  | 'failed';

export interface InstanceMaintenance {
  state: MaintenanceState;
  // Held only because nobody has approved them.
  awaitingApproval: PendingMaintenanceAction[];
  // Approved, by token or by the auto-apply level, and still held: starting,
  // on hold while the instance is stopped, or failed.
  approved: PendingMaintenanceAction[];
  // When the instance last went from nothing held to something held.
  pendingSince?: string;
}

// Why another action can't be approved right now: the API holds one approval
// at a time, and replacing it while it runs would hold that action again.
export type MaintenanceApprovalBlock =
  | 'maintenanceStarting'
  | 'maintenanceFailed'
  | 'instanceNotRunning'
  | 'changesInProgress';

// How to re-arm the retries of a failed action. Hidden behind one hook until
// the API has a signal of its own.
export type MaintenanceRetryPlan =
  // The action was approved by the auto-apply level: approving its token
  // changes spec.maintenance.approved, which re-arms the retries.
  | { kind: 'approve'; token: string }
  // The action was approved by its token: clear the approval, let the
  // provider see that, then approve it again.
  | { kind: 'reapprove'; token: string };

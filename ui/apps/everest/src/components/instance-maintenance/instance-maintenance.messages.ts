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

import { MaintenanceApprovalBlock } from 'shared-types/instance-maintenance.types';
import { MaintenanceImpactLevel } from './instance-maintenance.types';

const actions = (count: number) =>
  `${count} ${count === 1 ? 'action' : 'actions'}`;

export const Messages = {
  impact: {
    label: {
      NonDisruptive: 'No impact',
      RollingRestart: 'Rolling restart',
      Downtime: 'Downtime',
      unknown: 'Unknown impact',
    } satisfies Record<MaintenanceImpactLevel, string>,
    title: (label: string) => `Impact: ${label}`,
    description: {
      NonDisruptive:
        'Applications notice nothing: no restart, no dropped connections.',
      RollingRestart:
        'Nodes restart one at a time. Clients may be disconnected, and writes can fail briefly while the primary restarts.',
      Downtime:
        'The instance will be unavailable while this runs. Writes pause until it completes, and applications should expect connection errors.',
      unknown:
        'The provider reports an impact this version of OpenEverest does not know. Treat it as downtime.',
    } satisfies Record<MaintenanceImpactLevel, string>,
  },
  indicator: {
    awaitingApproval: (count: number, outage?: string) =>
      `${count > 1 ? `${count} to approve` : 'To approve'}${outage ? ` · ${outage}` : ''}`,
    starting: 'Approved',
    onHold: 'On hold',
    awaitingApprovalTitle: 'Maintenance awaiting approval',
    startingTitle: 'Maintenance starts in a moment',
    onHoldTitle: 'Maintenance is on hold until the instance is running',
    clickToReview: 'Click to review',
  },
  pendingSince: (date: string) => `Pending since ${date}`,
  alert: {
    awaitingApprovalTitle: 'Maintenance is waiting for your approval',
    awaitingApproval: (count: number, impact: string) =>
      `${actions(count)} waiting. ${count === 1 ? 'Impact' : 'The most disruptive'}: ${impact}. The instance keeps running as is until you approve.`,
    startingTitle: 'Maintenance approved',
    starting: (description: string) => `${description}: starts in a moment.`,
    onHoldTitle: 'Maintenance is on hold until the instance is running',
    onHoldApproved: (descriptions: string) =>
      `Approved, runs once the instance is running: ${descriptions}.`,
    onHoldAwaitingApproval: (count: number) =>
      `${actions(count)} ${count === 1 ? 'needs' : 'need'} your approval. You can approve once the instance is running.`,
    review: 'Review',
  },
  dialog: {
    listTitle: 'Review maintenance',
    listDescription: (count: number) =>
      count === 0
        ? 'Nothing is waiting for approval any more.'
        : `${actions(count)} waiting for approval. Actions are approved one at a time; the others wait until it finishes.`,
    approveTitle: 'Approve maintenance',
    retryTitle: 'Retry maintenance',
    subtitle: (instanceName: string, namespace: string) =>
      `${instanceName} in the ${namespace} namespace`,
    whatHappens: 'What will happen',
    when: 'When',
    whenNow:
      "Starts right after you approve and can't be cancelled once started. The status shows the changes until they finish; if they fail, OpenEverest retries a few times, then stops and tells you.",
    whenRetry:
      'Starts again right after you confirm. Fix what made it fail first: the details on the instance page say what the provider reported.',
    details: 'Details',
    actionId: 'Action ID',
    gitOps:
      'Managing this instance with GitOps? Commit this to the Instance instead of approving here:',
    gitOpsSnippet: (token: string) =>
      `spec:\n  maintenance:\n    approved: ${JSON.stringify(token)}`,
    acknowledge: (instanceName: string) =>
      `I understand that ${instanceName} will be unavailable during this maintenance.`,
    changedTitle: 'This action changed while the window was open',
    changedImpact: (before: string, after: string) =>
      `Its impact was "${before}" and is now "${after}". Read it again before you confirm.`,
    changedDescription:
      'The provider changed what it will do. Read it again before you confirm.',
    gone: {
      approve:
        'This action is no longer waiting for approval. Close this window to see the current state.',
      retry:
        'This action no longer needs a retry. Close this window to see the current state.',
    },
    noToken:
      "Can't be approved on its own: it applies once the instance's maintenance policy allows its impact.",
    approveAndStart: 'Approve and start',
    retry: 'Retry',
    cancel: 'Cancel',
    close: 'Close',
    review: 'Review',
    blocked: {
      maintenanceStarting:
        'Another maintenance action is starting. You can approve this one after it finishes.',
      maintenanceFailed:
        'A maintenance action failed. Retry it or resolve it before approving another one.',
      changesInProgress:
        'The instance is applying changes. You can approve maintenance once it finishes.',
      instanceNotRunning:
        "The instance isn't running. You can approve maintenance once it is.",
    } satisfies Record<MaintenanceApprovalBlock, string>,
  },
  snackbar: {
    approved: (instanceName: string) =>
      `Maintenance approved. ${instanceName} will apply it shortly.`,
    retried: (instanceName: string) =>
      `Maintenance retried. ${instanceName} will apply it shortly.`,
    retryTimeout:
      "OpenEverest didn't confirm the retry in time. The action waits for your approval again.",
  },
};

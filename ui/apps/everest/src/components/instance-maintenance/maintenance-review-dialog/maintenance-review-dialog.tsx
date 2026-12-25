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

import { enqueueSnackbar } from 'notistack';
import { useState } from 'react';
import {
  MaintenanceRetryTimeoutError,
  useApproveMaintenance,
  useRetryMaintenance,
} from 'hooks/api/db-instances';
import { Instance } from 'shared-types/api.types';
import {
  InstanceMaintenance,
  MaintenanceRetryPlan,
  PendingMaintenanceAction,
} from 'shared-types/instance-maintenance.types';
import {
  canApproveMaintenanceAction,
  getInstanceMaintenance,
  getMaintenanceApprovalBlock,
  getMaintenanceRetryPlan,
} from 'utils/instance-maintenance';
import { Messages } from '../instance-maintenance.messages';
import { MaintenanceActionDialog } from './maintenance-action-dialog/maintenance-action-dialog';
import { MaintenanceActionMode } from './maintenance-action-dialog/maintenance-action-dialog.types';
import { MaintenanceListDialog } from './maintenance-list-dialog/maintenance-list-dialog';

// Rendered only while open: it remembers what it was opened for.
interface MaintenanceReviewDialogProps {
  instance: Instance;
  closeModal: () => void;
}

interface ReviewTarget {
  mode: MaintenanceActionMode;
  // As the user first saw it.
  action: PendingMaintenanceAction;
}

// A failure is reviewed through the action the retry re-arms.
const findFailed = (
  { approved }: InstanceMaintenance,
  retryPlan: MaintenanceRetryPlan | undefined
) =>
  retryPlan &&
  approved.find(({ approvalToken }) => approvalToken === retryPlan.token);

const getInitialTarget = (instance: Instance): ReviewTarget | undefined => {
  const maintenance = getInstanceMaintenance(instance);
  const failed = findFailed(maintenance, getMaintenanceRetryPlan(instance));
  if (failed) {
    return { mode: 'retry', action: failed };
  }

  const [only, ...others] = maintenance.awaitingApproval;
  return only && !others.length && canApproveMaintenanceAction(only)
    ? { mode: 'approve', action: only }
    : undefined;
};

const hasChanged = (
  before: PendingMaintenanceAction,
  after: PendingMaintenanceAction
) =>
  before.severity !== after.severity ||
  before.description !== after.description;

// One entry point wherever maintenance is reviewed: a single action opens
// straight away, several open as a list to pick from, a failure opens its
// retry. The instance keeps updating underneath, so the dialog holds on to
// the action it was opened for and says when that one changes or goes away.
export const MaintenanceReviewDialog = ({
  instance,
  closeModal,
}: MaintenanceReviewDialogProps) => {
  const instanceName = instance.metadata?.name ?? '';
  const namespace = instance.metadata?.namespace ?? '';
  const ref = { namespace, instanceName };
  const [target, setTarget] = useState(() => getInitialTarget(instance));

  // Reported from the hooks, not from the calls: a retry can take a minute,
  // and how it ended matters after the window is closed too.
  const approve = useApproveMaintenance(ref, {
    onSuccess: () =>
      enqueueSnackbar(Messages.snackbar.approved(instanceName), {
        variant: 'success',
      }),
  });
  const retry = useRetryMaintenance(ref, {
    onSuccess: () =>
      enqueueSnackbar(Messages.snackbar.retried(instanceName), {
        variant: 'success',
      }),
    onError: (error) => {
      if (error instanceof MaintenanceRetryTimeoutError) {
        enqueueSnackbar(Messages.snackbar.retryTimeout, { variant: 'error' });
      }
    },
  });
  const submitting = approve.isPending || retry.isPending;

  const maintenance = getInstanceMaintenance(instance);
  const block = getMaintenanceApprovalBlock(instance, maintenance);

  if (!target) {
    return (
      <MaintenanceListDialog
        closeModal={closeModal}
        instanceName={instanceName}
        namespace={namespace}
        actions={maintenance.awaitingApproval}
        blockedMessage={block && Messages.dialog.blocked[block]}
        onReview={(action) => setTarget({ mode: 'approve', action })}
      />
    );
  }

  const { mode, action: seen } = target;
  const retryPlan = getMaintenanceRetryPlan(instance);
  const failed = findFailed(maintenance, retryPlan);
  const candidates =
    mode === 'approve' ? maintenance.awaitingApproval : failed ? [failed] : [];
  const current = candidates.find(
    ({ approvalToken }) => approvalToken === seen.approvalToken
  );

  const getBlockedMessage = () => {
    // The request itself takes the action out of its list, so nothing is said
    // about it until the request ends.
    if (submitting) {
      return undefined;
    }
    if (block === 'instanceNotRunning') {
      return Messages.dialog.blocked[block];
    }
    if (!current) {
      return Messages.dialog.gone[mode];
    }
    return mode === 'approve' && block
      ? Messages.dialog.blocked[block]
      : undefined;
  };

  const confirm = () => {
    if (!current?.approvalToken) {
      return;
    }
    if (mode === 'approve') {
      approve.mutate(current.approvalToken, { onSuccess: closeModal });
    } else if (retryPlan) {
      retry.mutate(retryPlan, {
        onSuccess: closeModal,
        // Timed out: the action waits for approval again, not for a retry.
        onError: (error) => {
          if (error instanceof MaintenanceRetryTimeoutError) {
            closeModal();
          }
        },
      });
    }
  };

  return (
    <MaintenanceActionDialog
      closeModal={closeModal}
      instanceName={instanceName}
      namespace={namespace}
      action={current ?? seen}
      mode={mode}
      changedFrom={current && hasChanged(seen, current) ? seen : undefined}
      blockedMessage={getBlockedMessage()}
      submitting={submitting}
      onConfirm={confirm}
    />
  );
};

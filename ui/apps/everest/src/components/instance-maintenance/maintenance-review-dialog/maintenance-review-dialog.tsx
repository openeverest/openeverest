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

interface MaintenanceReviewDialogProps {
  instance: Instance;
  isOpen: boolean;
  closeModal: () => void;
}

const getMode = (maintenance: InstanceMaintenance): MaintenanceActionMode => {
  if (maintenance.state === 'failed') {
    return 'retry';
  }
  return maintenance.state === 'onHold' ? 'approveForLater' : 'approve';
};

// A failure is reviewed through the action the retry re-arms.
const getFailedAction = (
  maintenance: InstanceMaintenance,
  retryPlan: MaintenanceRetryPlan | undefined
) =>
  maintenance.approved.find(
    ({ approvalToken }) => approvalToken === retryPlan?.token
  ) ?? maintenance.approved[0];

const getOnlyApprovableAction = (actions: PendingMaintenanceAction[]) =>
  actions.length === 1 && canApproveMaintenanceAction(actions[0])
    ? actions[0]
    : undefined;

// One entry point wherever maintenance is reviewed: a single action opens
// straight away, several open as a list to pick from, a failure opens its
// retry.
export const MaintenanceReviewDialog = ({
  instance,
  isOpen,
  closeModal,
}: MaintenanceReviewDialogProps) => {
  const instanceName = instance.metadata?.name ?? '';
  const namespace = instance.metadata?.namespace ?? '';
  const ref = { namespace, instanceName };
  const [picked, setPicked] = useState<PendingMaintenanceAction>();
  const approve = useApproveMaintenance(ref);
  const retry = useRetryMaintenance(ref);

  const maintenance = getInstanceMaintenance(instance);
  const mode = getMode(maintenance);
  const retryPlan = getMaintenanceRetryPlan(instance);
  const block = getMaintenanceApprovalBlock(instance, maintenance);
  const blockedMessage =
    mode !== 'retry' && block ? Messages.dialog.blocked[block] : undefined;
  const action =
    mode === 'retry'
      ? getFailedAction(maintenance, retryPlan)
      : (picked ?? getOnlyApprovableAction(maintenance.awaitingApproval));

  const close = () => {
    setPicked(undefined);
    closeModal();
  };

  const confirm = () => {
    if (mode === 'retry') {
      if (!retryPlan) {
        return;
      }
      retry.mutate(retryPlan, {
        onSuccess: () => {
          enqueueSnackbar(Messages.snackbar.retried(instanceName), {
            variant: 'success',
          });
          close();
        },
        onError: (error) => {
          if (error instanceof MaintenanceRetryTimeoutError) {
            enqueueSnackbar(Messages.snackbar.retryTimeout, {
              variant: 'error',
            });
          }
        },
      });
      return;
    }

    const token = action?.approvalToken;
    if (!token) {
      return;
    }
    approve.mutate(token, {
      onSuccess: () => {
        enqueueSnackbar(
          mode === 'approveForLater'
            ? Messages.snackbar.approvedForLater(instanceName)
            : Messages.snackbar.approved(instanceName),
          { variant: 'success' }
        );
        close();
      },
    });
  };

  if (action) {
    return (
      <MaintenanceActionDialog
        isOpen={isOpen}
        closeModal={close}
        instanceName={instanceName}
        namespace={namespace}
        action={action}
        mode={mode}
        blockedMessage={
          mode === 'retry' && !retryPlan
            ? Messages.dialog.noToken
            : blockedMessage
        }
        submitting={approve.isPending || retry.isPending}
        onConfirm={confirm}
      />
    );
  }

  if (!maintenance.awaitingApproval.length) {
    return null;
  }

  return (
    <MaintenanceListDialog
      isOpen={isOpen}
      closeModal={close}
      instanceName={instanceName}
      namespace={namespace}
      actions={maintenance.awaitingApproval}
      blockedMessage={blockedMessage}
      onReview={setPicked}
    />
  );
};

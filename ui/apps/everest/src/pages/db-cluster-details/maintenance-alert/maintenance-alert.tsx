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

import { Alert, AlertTitle, Box, Typography } from '@mui/material';
import { ALERT_ACTION_SX } from 'components/actionable-alert/ActionableAlert.constants';
import { MaintenanceReviewButton } from 'components/instance-maintenance/maintenance-review-button/maintenance-review-button';
import { MAINTENANCE_STATE_COLOR } from 'components/instance-maintenance/instance-maintenance.constants';
import { Messages } from 'components/instance-maintenance/instance-maintenance.messages';
import { HeldMaintenanceState } from 'components/instance-maintenance/instance-maintenance.types';
import {
  formatPendingSince,
  getMaintenanceImpactLabel,
} from 'components/instance-maintenance/instance-maintenance.utils';
import { Instance } from 'shared-types/api.types';
import { InstanceMaintenance } from 'shared-types/instance-maintenance.types';
import {
  getInstanceMaintenance,
  getMostSevereMaintenanceAction,
} from 'utils/instance-maintenance';
import { INSTANCE_ALERT_SX } from '../db-cluster-details.constants';

interface MaintenanceAlertProps {
  instance?: Instance;
  // Absent when there is nothing the user may review.
  onReview?: () => void;
}

interface AlertContent {
  state: HeldMaintenanceState;
  title: string;
  lines: string[];
}

const getContent = ({
  state,
  awaitingApproval,
  approved,
}: InstanceMaintenance): AlertContent | undefined => {
  switch (state) {
    case 'awaitingApproval': {
      const mostSevere = getMostSevereMaintenanceAction(awaitingApproval);
      return {
        state,
        title: Messages.alert.awaitingApprovalTitle,
        lines: [
          Messages.alert.awaitingApproval(
            awaitingApproval.length,
            getMaintenanceImpactLabel(mostSevere?.severity ?? '').toLowerCase()
          ),
        ],
      };
    }
    case 'starting': {
      const [first] = approved;
      return {
        state,
        title: Messages.alert.startingTitle,
        lines: [Messages.alert.starting(first.description)],
      };
    }
    case 'onHold':
      return {
        state,
        title: Messages.alert.onHoldTitle,
        lines: [
          ...(approved.length
            ? [
                Messages.alert.onHoldApproved(
                  approved.map(({ description }) => description).join('; ')
                ),
              ]
            : []),
          ...(awaitingApproval.length
            ? [Messages.alert.onHoldAwaitingApproval(awaitingApproval.length)]
            : []),
        ],
      };
    default:
      // A failure is the instance's problem: the status alert shows it.
      return undefined;
  }
};

// Maintenance waits for a decision, nothing is wrong: an alert of its own,
// apart from the status alert that reports problems, in the chip's colour.
export const MaintenanceAlert = ({
  instance,
  onReview,
}: MaintenanceAlertProps) => {
  const maintenance = getInstanceMaintenance(instance);
  const content = getContent(maintenance);

  if (!instance || !content) {
    return null;
  }

  const severity = MAINTENANCE_STATE_COLOR[content.state];
  const pendingSince =
    maintenance.state === 'starting'
      ? undefined
      : formatPendingSince(maintenance.pendingSince);

  return (
    <Alert
      severity={severity}
      sx={[INSTANCE_ALERT_SX, ALERT_ACTION_SX]}
      action={
        onReview && (
          <MaintenanceReviewButton
            label={Messages.alert.review}
            alertSeverity={severity}
            onClick={onReview}
          />
        )
      }
      data-testid="maintenance-alert"
    >
      <AlertTitle>{content.title}</AlertTitle>
      {content.lines.map((line) => (
        <Box key={line}>{line}</Box>
      ))}
      {pendingSince && (
        <Typography variant="caption" component="p" sx={{ mt: 0.5 }}>
          {pendingSince}
        </Typography>
      )}
    </Alert>
  );
};

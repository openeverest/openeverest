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
import { Messages } from 'components/instance-maintenance/instance-maintenance.messages';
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
}

interface AlertContent {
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
        title: Messages.alert.startingTitle,
        lines: [Messages.alert.starting(first.description)],
      };
    }
    case 'onHold':
      return {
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

// Maintenance waits for a decision, nothing is wrong: an info alert, apart
// from the status alert that reports problems.
export const MaintenanceAlert = ({ instance }: MaintenanceAlertProps) => {
  const maintenance = getInstanceMaintenance(instance);
  const content = getContent(maintenance);

  if (!instance || !content) {
    return null;
  }

  const pendingSince =
    maintenance.state === 'starting'
      ? undefined
      : formatPendingSince(maintenance.pendingSince);

  return (
    <Alert
      severity="info"
      sx={[INSTANCE_ALERT_SX, ALERT_ACTION_SX]}
      action={
        <MaintenanceReviewButton
          instance={instance}
          label={Messages.alert.review}
          alertSeverity="info"
        />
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

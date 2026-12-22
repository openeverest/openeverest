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

import BuildOutlinedIcon from '@mui/icons-material/BuildOutlined';
import { Box, Chip, Tooltip, Typography } from '@mui/material';
import { MouseEvent } from 'react';
import { Instance } from 'shared-types/api.types';
import {
  InstanceMaintenance,
  PendingMaintenanceAction,
} from 'shared-types/instance-maintenance.types';
import { getInstanceMaintenance } from 'utils/instance-maintenance';
import { MAINTENANCE_STATE_COLOR } from '../instance-maintenance.constants';
import { Messages } from '../instance-maintenance.messages';
import { HeldMaintenanceState } from '../instance-maintenance.types';
import {
  formatPendingSince,
  getMaintenanceImpactLabel,
  getOutageLabel,
} from '../instance-maintenance.utils';
import { MaintenanceReviewDialog } from '../maintenance-review-dialog/maintenance-review-dialog';
import { useMaintenanceReview } from '../useMaintenanceReview';

interface MaintenanceIndicatorProps {
  instance: Instance;
  dataTestId?: string;
}

interface IndicatorContent {
  state: HeldMaintenanceState;
  label: string;
  title: string;
  actions: PendingMaintenanceAction[];
}

const getContent = ({
  state,
  awaitingApproval,
  approved,
}: InstanceMaintenance): IndicatorContent | undefined => {
  switch (state) {
    case 'awaitingApproval':
      return {
        state,
        label: Messages.indicator.awaitingApproval(
          awaitingApproval.length,
          getOutageLabel(awaitingApproval)
        ),
        title: Messages.indicator.awaitingApprovalTitle,
        actions: awaitingApproval,
      };
    case 'starting':
      return {
        state,
        label: Messages.indicator.starting,
        title: Messages.indicator.startingTitle,
        actions: approved,
      };
    case 'onHold':
      return {
        state,
        label: Messages.indicator.onHold,
        title: Messages.indicator.onHoldTitle,
        actions: [...approved, ...awaitingApproval],
      };
    default:
      return undefined;
  }
};

// Says that maintenance waits, and opens its review for whoever may approve.
export const MaintenanceIndicator = ({
  instance,
  dataTestId,
}: MaintenanceIndicatorProps) => {
  const { canReview, isOpen, open, close } = useMaintenanceReview(instance);
  const maintenance = getInstanceMaintenance(instance);
  const content = getContent(maintenance);

  if (!content) {
    return null;
  }

  const pendingSince = formatPendingSince(maintenance.pendingSince);
  const handleClick = (event: MouseEvent) => {
    // The chip also sits in a table row that navigates when clicked.
    event.stopPropagation();
    open();
  };

  return (
    <>
      <Tooltip
        arrow
        placement="right"
        // The chip keeps its own name; the tooltip only describes it.
        describeChild
        title={
          <Box>
            <Typography variant="subtitle2">{content.title}</Typography>
            {content.actions.map(({ description, severity, approvalToken }) => (
              <Typography
                key={`${approvalToken}-${description}`}
                variant="caption"
                component="p"
              >
                {description} · {getMaintenanceImpactLabel(severity)}
              </Typography>
            ))}
            {pendingSince && (
              <Typography variant="caption" component="p" sx={{ mt: 0.5 }}>
                {pendingSince}
              </Typography>
            )}
            {canReview && (
              <Typography variant="caption" component="p" sx={{ mt: 0.5 }}>
                {Messages.indicator.clickToReview}
              </Typography>
            )}
          </Box>
        }
      >
        <Chip
          size="small"
          color={MAINTENANCE_STATE_COLOR[content.state]}
          icon={<BuildOutlinedIcon />}
          label={content.label}
          onClick={canReview ? handleClick : undefined}
          data-testid={`${dataTestId ? `${dataTestId}-` : ''}maintenance-indicator`}
        />
      </Tooltip>
      {isOpen && (
        <MaintenanceReviewDialog
          instance={instance}
          isOpen={isOpen}
          closeModal={close}
        />
      )}
    </>
  );
};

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
import { Box, Chip, ChipProps, Tooltip, Typography } from '@mui/material';
import {
  InstanceMaintenance,
  PendingMaintenanceAction,
} from 'shared-types/instance-maintenance.types';
import { getMostSevereMaintenanceAction } from 'utils/instance-maintenance';
import { MAINTENANCE_IMPACT_APPEARANCE } from '../instance-maintenance.constants';
import { Messages } from '../instance-maintenance.messages';
import {
  formatPendingSince,
  getMaintenanceImpactLabel,
  getMaintenanceImpactLevel,
} from '../instance-maintenance.utils';

interface MaintenanceIndicatorProps {
  maintenance: InstanceMaintenance;
  dataTestId?: string;
}

interface IndicatorContent {
  label: string;
  title: string;
  color: NonNullable<ChipProps['color']>;
  actions: PendingMaintenanceAction[];
}

const getContent = ({
  state,
  awaitingApproval,
  approved,
}: InstanceMaintenance): IndicatorContent | undefined => {
  switch (state) {
    case 'awaitingApproval': {
      const mostSevere = getMostSevereMaintenanceAction(awaitingApproval);
      return {
        label: Messages.indicator.awaitingApproval(awaitingApproval.length),
        title: Messages.indicator.awaitingApprovalTitle,
        color: mostSevere
          ? MAINTENANCE_IMPACT_APPEARANCE[
              getMaintenanceImpactLevel(mostSevere.severity)
            ].chipColor
          : 'default',
        actions: awaitingApproval,
      };
    }
    case 'starting':
      return {
        label: Messages.indicator.starting,
        title: Messages.indicator.startingTitle,
        color: 'info',
        actions: approved,
      };
    case 'onHold':
      // Nothing happens while the instance is stopped, whatever the impact.
      return {
        label: Messages.indicator.onHold,
        title: Messages.indicator.onHoldTitle,
        color: 'default',
        actions: [...approved, ...awaitingApproval],
      };
    default:
      // A failure is the status word itself; the status alert explains it.
      return undefined;
  }
};

// Sits next to the status word: the status stays what it is (a held action
// keeps the instance Ready), the chip adds that maintenance waits.
export const MaintenanceIndicator = ({
  maintenance,
  dataTestId,
}: MaintenanceIndicatorProps) => {
  const content = getContent(maintenance);

  if (!content) {
    return null;
  }

  const pendingSince = formatPendingSince(maintenance.pendingSince);

  return (
    <Tooltip
      arrow
      placement="right"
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
        </Box>
      }
    >
      <Chip
        size="small"
        color={content.color}
        icon={<BuildOutlinedIcon />}
        label={content.label}
        data-testid={`${dataTestId ? `${dataTestId}-` : ''}maintenance-indicator`}
      />
    </Tooltip>
  );
};

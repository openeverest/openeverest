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

import { Box, Divider, Stack, Typography } from '@mui/material';
import { PendingMaintenanceAction } from 'shared-types/instance-maintenance.types';
import { Messages } from '../../instance-maintenance.messages';
import { MaintenanceImpactChip } from '../../maintenance-impact-chip/maintenance-impact-chip';

interface MaintenanceTooltipProps {
  title: string;
  pendingSince?: string;
  actions: PendingMaintenanceAction[];
  canReview: boolean;
}

// Three groups, so each reads on its own: what waits and since when, what
// each action does to the instance, and what a click does.
export const MaintenanceTooltip = ({
  title,
  pendingSince,
  actions,
  canReview,
}: MaintenanceTooltipProps) => (
  <Stack sx={{ gap: 1.5, p: 0.5 }}>
    <Box>
      <Typography variant="subtitle2">{title}</Typography>
      {pendingSince && (
        <Typography variant="caption" component="p" sx={{ opacity: 0.75 }}>
          {pendingSince}
        </Typography>
      )}
    </Box>
    {actions.map(({ description, severity, approvalToken }) => (
      <Stack
        key={`${approvalToken}-${description}`}
        sx={{ gap: 0.75, alignItems: 'flex-start' }}
      >
        <Typography variant="caption" component="p">
          {description}
        </Typography>
        <MaintenanceImpactChip severity={severity} variant="outlined" />
      </Stack>
    ))}
    {canReview && (
      <>
        <Divider sx={{ borderColor: 'currentColor', opacity: 0.25 }} />
        <Typography variant="caption" component="p" sx={{ fontWeight: 600 }}>
          {Messages.indicator.clickToReview}
        </Typography>
      </>
    )}
  </Stack>
);

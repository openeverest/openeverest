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

import { Chip, ChipProps } from '@mui/material';
import { MAINTENANCE_IMPACT_APPEARANCE } from '../instance-maintenance.constants';
import {
  getMaintenanceImpactLabel,
  getMaintenanceImpactLevel,
} from '../instance-maintenance.utils';

interface MaintenanceImpactChipProps {
  severity: string;
  variant?: ChipProps['variant'];
}

export const MaintenanceImpactChip = ({
  severity,
  variant,
}: MaintenanceImpactChipProps) => (
  <Chip
    size="small"
    variant={variant}
    color={
      MAINTENANCE_IMPACT_APPEARANCE[getMaintenanceImpactLevel(severity)]
        .chipColor
    }
    label={getMaintenanceImpactLabel(severity)}
  />
);

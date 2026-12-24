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

import { AlertColor, ChipProps } from '@mui/material';
import {
  MaintenanceSeverity,
  MaintenanceState,
} from 'shared-types/instance-maintenance.types';

// The states shown as maintenance. A failure is not one of them: it is the
// instance's status and has the status alert.
export type HeldMaintenanceState = Exclude<MaintenanceState, 'none' | 'failed'>;

export type MaintenanceImpactLevel =
  | (typeof MaintenanceSeverity)[keyof typeof MaintenanceSeverity]
  // A level reported by a provider newer than this client.
  | 'unknown';

export interface MaintenanceImpactAppearance {
  alertSeverity: AlertColor;
  chipColor: NonNullable<ChipProps['color']>;
}

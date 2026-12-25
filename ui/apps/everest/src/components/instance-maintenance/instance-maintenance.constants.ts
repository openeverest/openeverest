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

import {
  HeldMaintenanceState,
  MaintenanceImpactAppearance,
  MaintenanceImpactLevel,
} from './instance-maintenance.types';

// The theme's status colours: warning for an outage-free restart, error for
// anything the application sees as an outage, including a level this client
// can't place.
export const MAINTENANCE_IMPACT_APPEARANCE: Record<
  MaintenanceImpactLevel,
  MaintenanceImpactAppearance
> = {
  NonDisruptive: { alertSeverity: 'info', chipColor: 'info' },
  RollingRestart: { alertSeverity: 'warning', chipColor: 'warning' },
  Downtime: { alertSeverity: 'error', chipColor: 'error' },
  unknown: { alertSeverity: 'error', chipColor: 'error' },
};

// The colour of maintenance as a whole, the same wherever the state shows, so
// that the chip and the alert read as one thing. It says whether the owner
// has to act, not how disruptive the action is: red next to a Ready instance
// would read as a failure.
export const MAINTENANCE_STATE_COLOR: Record<
  HeldMaintenanceState,
  'warning' | 'info'
> = {
  awaitingApproval: 'warning',
  starting: 'info',
  onHold: 'info',
};

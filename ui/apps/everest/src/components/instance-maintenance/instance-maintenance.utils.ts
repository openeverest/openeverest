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

import { format } from 'date-fns';
import { DATE_FORMAT } from 'consts';
import {
  MaintenanceSeverity,
  PendingMaintenanceAction,
} from 'shared-types/instance-maintenance.types';
import {
  getMaintenanceSeverityRank,
  getMostSevereMaintenanceAction,
} from 'utils/instance-maintenance';
import { MaintenanceImpactLevel } from './instance-maintenance.types';
import { Messages } from './instance-maintenance.messages';

const IMPACT_LEVELS: Record<string, MaintenanceImpactLevel> = {
  [MaintenanceSeverity.NonDisruptive]: MaintenanceSeverity.NonDisruptive,
  [MaintenanceSeverity.RollingRestart]: MaintenanceSeverity.RollingRestart,
  [MaintenanceSeverity.Downtime]: MaintenanceSeverity.Downtime,
};

export const getMaintenanceImpactLevel = (
  severity: string
): MaintenanceImpactLevel =>
  Object.prototype.hasOwnProperty.call(IMPACT_LEVELS, severity)
    ? IMPACT_LEVELS[severity]
    : 'unknown';

export const getMaintenanceImpactLabel = (severity: string) =>
  Messages.impact.label[getMaintenanceImpactLevel(severity)];

// Anything the application experiences as an outage asks for an explicit
// acknowledgement before it is approved.
export const requiresOutageAcknowledgement = (
  action: PendingMaintenanceAction
) =>
  getMaintenanceSeverityRank(action.severity) >=
  getMaintenanceSeverityRank(MaintenanceSeverity.Downtime);

// Names the impact only when approving takes the instance down: a word, not a
// colour, so the chip still reads as "your turn" and not as a failure.
export const getOutageLabel = (actions: PendingMaintenanceAction[]) => {
  const mostSevere = getMostSevereMaintenanceAction(actions);

  return mostSevere && requiresOutageAcknowledgement(mostSevere)
    ? getMaintenanceImpactLabel(mostSevere.severity).toLowerCase()
    : undefined;
};

export const formatPendingSince = (pendingSince: string | undefined) =>
  pendingSince
    ? Messages.pendingSince(format(new Date(pendingSince), DATE_FORMAT))
    : undefined;

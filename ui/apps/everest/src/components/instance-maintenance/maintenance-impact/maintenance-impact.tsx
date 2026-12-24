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

import { Alert, AlertTitle } from '@mui/material';
import { MAINTENANCE_IMPACT_APPEARANCE } from '../instance-maintenance.constants';
import { Messages } from '../instance-maintenance.messages';
import { getMaintenanceImpactLevel } from '../instance-maintenance.utils';

interface MaintenanceImpactProps {
  severity: string;
}

// What the application experiences, in the same words for every provider:
// the provider's own words are in the action's description.
export const MaintenanceImpact = ({ severity }: MaintenanceImpactProps) => {
  const level = getMaintenanceImpactLevel(severity);

  return (
    <Alert
      severity={MAINTENANCE_IMPACT_APPEARANCE[level].alertSeverity}
      data-testid="maintenance-impact"
    >
      <AlertTitle>
        {Messages.impact.title(Messages.impact.label[level])}
      </AlertTitle>
      {Messages.impact.description[level]}
    </Alert>
  );
};

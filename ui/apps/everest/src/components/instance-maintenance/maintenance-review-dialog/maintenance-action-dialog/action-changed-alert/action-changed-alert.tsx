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
import { PendingMaintenanceAction } from 'shared-types/instance-maintenance.types';
import { Messages } from '../../../instance-maintenance.messages';
import { getMaintenanceImpactLabel } from '../../../instance-maintenance.utils';

interface ActionChangedAlertProps {
  before: PendingMaintenanceAction;
  after: PendingMaintenanceAction;
}

// The text under the reader's eyes has changed: says so, and how.
export const ActionChangedAlert = ({
  before,
  after,
}: ActionChangedAlertProps) => (
  <Alert severity="warning">
    <AlertTitle>{Messages.dialog.changedTitle}</AlertTitle>
    {before.severity === after.severity
      ? Messages.dialog.changedDescription
      : Messages.dialog.changedImpact(
          getMaintenanceImpactLabel(before.severity),
          getMaintenanceImpactLabel(after.severity)
        )}
  </Alert>
);

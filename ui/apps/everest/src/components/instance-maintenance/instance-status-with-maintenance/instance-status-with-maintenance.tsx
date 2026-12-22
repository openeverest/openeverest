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

import { Stack } from '@mui/material';
import { InstanceStatus } from 'components/instance-status';
import { Instance } from 'shared-types/api.types';
import { getInstanceMaintenance } from 'utils/instance-maintenance';
import { MaintenanceIndicator } from '../maintenance-indicator/maintenance-indicator';

interface InstanceStatusWithMaintenanceProps {
  instance?: Instance;
  dataTestId?: string;
}

// The status of an instance wherever it is named: the status word stays what
// it is (a held action keeps the instance Ready), the chip adds that
// maintenance waits.
export const InstanceStatusWithMaintenance = ({
  instance,
  dataTestId,
}: InstanceStatusWithMaintenanceProps) => (
  <Stack
    direction="row"
    sx={{ gap: 1, alignItems: 'center', flexWrap: 'wrap' }}
  >
    <InstanceStatus instance={instance} dataTestId={dataTestId} />
    {instance && getInstanceMaintenance(instance).state !== 'none' && (
      <MaintenanceIndicator instance={instance} dataTestId={dataTestId} />
    )}
  </Stack>
);

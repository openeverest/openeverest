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

import { Alert, Box, FormHelperText, Skeleton, Stack } from '@mui/material';
import { getMonitoringClassName } from 'utils/monitoring-classes';
import { useMonitoringSelection } from './hooks/use-monitoring-selection';
import { MonitoringSelectionOptions } from './monitoring-destinations-picker.types';
import { MonitoringClassGroup } from './monitoring-class-group/monitoring-class-group';
import { UnavailableEntries } from './unavailable-entries/unavailable-entries';
import { UNAVAILABLE_DESTINATIONS_SEVERITY } from './monitoring-destinations-picker.constants';
import { Messages } from './monitoring-destinations-picker.messages';
import { MONITORING_DESTINATIONS_FIELD } from './monitoring-destinations-picker.constants';

// The destinations an Instance of the provider can send to, grouped by
// monitoring system, editing the form's spec.monitoring.destinations.
export const MonitoringDestinationsPicker = (
  options: MonitoringSelectionOptions
) => {
  const selection = useMonitoringSelection(options);
  const fieldError = selection.errorMessage ? (
    <FormHelperText error sx={{ mt: 1 }}>
      {selection.errorMessage}
    </FormHelperText>
  ) : null;

  if (selection.isLoading) {
    return (
      <Box
        tabIndex={-1}
        data-testid="monitoring-destinations-authorization-anchor"
        data-authorization-field={MONITORING_DESTINATIONS_FIELD}
      >
        <Skeleton height="120px" />
        <Skeleton height="120px" />
        {fieldError}
      </Box>
    );
  }

  if (selection.unavailableReason) {
    return (
      <Box
        tabIndex={-1}
        data-testid="monitoring-destinations-authorization-anchor"
        data-authorization-field={MONITORING_DESTINATIONS_FIELD}
      >
        <Alert
          severity={
            UNAVAILABLE_DESTINATIONS_SEVERITY[selection.unavailableReason]
          }
          sx={{ mt: 3 }}
          data-testid="monitoring-destinations-unavailable"
        >
          {Messages.destinationsUnavailable[selection.unavailableReason](
            selection.namespace
          )}
        </Alert>
        {fieldError}
      </Box>
    );
  }

  return (
    <Box
      tabIndex={-1}
      data-testid="monitoring-destinations-authorization-anchor"
      data-authorization-field={MONITORING_DESTINATIONS_FIELD}
    >
      <Stack gap={4} sx={{ mt: 3 }}>
        {selection.groups.map((group) => (
          <MonitoringClassGroup
            key={getMonitoringClassName(group.monitoringClass)}
            group={group}
            selection={selection}
          />
        ))}
        {selection.unavailableEntries.length > 0 && (
          <UnavailableEntries selection={selection} />
        )}
        {fieldError}
      </Stack>
    </Box>
  );
};

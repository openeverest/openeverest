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

import { useMemo, useState } from 'react';
import { enqueueSnackbar } from 'notistack';
import { FormDialog } from 'components/form-dialog';
import { InstanceConflictAlert } from 'components/instance-conflict-alert';
import { getByPath } from 'components/ui-generator/utils/object-path';
import { useUpdateDbInstanceWithConflictRetry } from 'hooks/api/db-instances/useUpdateDbInstance';
import {
  buildMonitoringParametersSchema,
  finalizeMonitoringEntries,
  MONITORING_DESTINATIONS_FIELD,
  MonitoringDestinationsPicker,
  parseMonitoringDestinations,
  useMonitoringInstanceForms,
} from 'components/monitoring-destinations-picker';
import type { Instance } from 'shared-types/api.types';
import { DisruptionNotice } from './disruption-notice/disruption-notice';
import { Messages } from './monitoring-edit-modal.messages';
import { MonitoringEditModalProps } from './monitoring-edit-modal.types';
import { withMonitoringDestinations } from './monitoring-edit-modal.utils';
import { AuthorizationFormError } from 'components/form-dialog/authorization-form-error';

const MONITORING_AUTHORIZATION_FIELD_PATHS = [MONITORING_DESTINATIONS_FIELD];
const MONITORING_AUTHORIZATION_FIELD_ALIASES = {
  'spec.monitoring.destinations': MONITORING_DESTINATIONS_FIELD,
};

// Adds and removes the Instance's monitoring destinations with the wizard's
// picker; the Instance is updated with a conflict retry.
export const MonitoringEditModal = ({
  instance: currentInstance,
  namespace,
  onClose,
}: MonitoringEditModalProps) => {
  // The page keeps polling, while the picker keeps the entries it opened with.
  const [instance, setInstance] = useState(currentInstance);
  const provider = instance.spec?.providerRef.name ?? '';
  const [submitting, setSubmitting] = useState(false);
  const [submissionError, setSubmissionError] = useState<unknown>();
  const instanceForms = useMonitoringInstanceForms(namespace, provider);
  const schema = useMemo(
    () => buildMonitoringParametersSchema(instanceForms),
    [instanceForms]
  );
  const defaultValues = useMemo(
    () => ({
      monitoring: {
        destinations: instance.spec?.monitoring?.destinations ?? [],
      },
    }),
    [instance]
  );

  const { mutate } = useUpdateDbInstanceWithConflictRetry(instance, {
    onSuccess: () => {
      setSubmitting(false);
      enqueueSnackbar(Messages.saved, { variant: 'success' });
      onClose();
    },
    onError: (error) => {
      setSubmitting(false);
      setSubmissionError(error);
    },
    suppressForbiddenNotifications: true,
    suppressConflictNotifications: true,
  });

  const handleSubmit = (values: Record<string, unknown>) => {
    setSubmitting(true);
    setSubmissionError(undefined);
    const entries = parseMonitoringDestinations(
      getByPath(values, MONITORING_DESTINATIONS_FIELD)
    );
    mutate(
      withMonitoringDestinations(
        instance,
        finalizeMonitoringEntries(entries, instanceForms)
      )
    );
  };

  const handleLoadLatest = (latest: Instance) => {
    setSubmissionError(undefined);
    setInstance(latest);
  };

  return (
    <FormDialog<Record<string, unknown>>
      key={instance.metadata?.resourceVersion}
      isOpen
      closeModal={onClose}
      headerMessage={Messages.title}
      schema={schema}
      defaultValues={defaultValues}
      onSubmit={handleSubmit}
      submitting={submitting}
      submitMessage={Messages.save}
      dataTestId="monitoring-edit"
      size="XXXL"
    >
      {(methods) => (
        <>
          <AuthorizationFormError
            methods={methods}
            error={submissionError}
            fieldPaths={MONITORING_AUTHORIZATION_FIELD_PATHS}
            fieldAliases={MONITORING_AUTHORIZATION_FIELD_ALIASES}
          />
          <InstanceConflictAlert
            error={submissionError}
            onLoadLatest={handleLoadLatest}
          />
          <MonitoringDestinationsPicker
            namespace={namespace}
            provider={provider}
            pruneUnavailable={false}
            instanceForms={instanceForms}
          />
          <DisruptionNotice
            instance={currentInstance}
            namespace={namespace}
            instanceForms={instanceForms}
          />
        </>
      )}
    </FormDialog>
  );
};

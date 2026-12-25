// everest
// Copyright (C) 2023 Percona LLC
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

import { FormDialog } from 'components/form-dialog';
import { useContext, useMemo } from 'react';
import { Typography } from '@mui/material';

import { ScheduleFormDialogContext } from './schedule-form-dialog-context/schedule-form-dialog.context';
import { Messages } from './schedule-form-dialog.messages';
import { schema } from 'components/schedule-form-dialog/schedule-form/schedule-form-schema';
import { scheduleModalDefaultValues } from './schedule-form-dialog.utils';
import { ScheduleFormWrapper } from './schedule-form-wrapper';
import { WizardMode } from 'shared-types/wizard.types';
import { AuthorizationFormError } from 'components/form-dialog/authorization-form-error';
import { InstanceConflictAlert } from 'components/instance-conflict-alert';
import { ScheduleFormFields } from './schedule-form/schedule-form.types';

export const ScheduleFormDialog = () => {
  const {
    mode = WizardMode.New,
    selectedScheduleName,
    openScheduleModal,
    dbInstanceInfo,
    handleClose,
    isPending,
    submissionError,
    onLoadLatest,
    handleSubmit,
  } = useContext(ScheduleFormDialogContext);

  const {
    schedules = [],
    backupClass,
    availableBackupClasses = [],
  } = dbInstanceInfo;

  const initialBackupClassName =
    backupClass?.metadata?.name ??
    availableBackupClasses[0]?.metadata?.name ??
    '';

  const scheduledBackupSchema = useMemo(
    () => schema(schedules, mode),
    [schedules, mode]
  );

  const selectedSchedule = useMemo(() => {
    if (mode === WizardMode.Edit) {
      return schedules.find((item) => item?.name === selectedScheduleName);
    }
  }, [mode, schedules, selectedScheduleName]);

  const values = useMemo(() => {
    return scheduleModalDefaultValues(
      mode,
      selectedSchedule,
      initialBackupClassName
    );
  }, [mode, selectedSchedule, initialBackupClassName]);

  return (
    <FormDialog
      isOpen={!!openScheduleModal}
      closeModal={handleClose}
      headerMessage={
        mode === WizardMode.New
          ? Messages.createSchedule.headerMessage
          : Messages.editSchedule.headerMessage
      }
      onSubmit={handleSubmit}
      submitting={isPending}
      submitMessage={
        mode === WizardMode.New
          ? Messages.createSchedule.submitMessage
          : Messages.editSchedule.submitMessage
      }
      schema={scheduledBackupSchema}
      {...(mode === WizardMode.Edit && { values })}
      defaultValues={values}
      size="XXL"
      dataTestId={`${mode}-scheduled-backup`}
    >
      {(methods) => (
        <>
          <AuthorizationFormError
            methods={methods}
            error={submissionError}
            fieldPaths={Object.values(ScheduleFormFields)}
            fieldAliases={{
              'spec.backup.storages': ScheduleFormFields.storageLocation,
            }}
          />
          {onLoadLatest && (
            <InstanceConflictAlert
              error={submissionError}
              onLoadLatest={onLoadLatest}
            />
          )}
          {mode === WizardMode.New && (
            <Typography variant="body1">
              {Messages.createSchedule.subhead}
            </Typography>
          )}
          <ScheduleFormWrapper />
        </>
      )}
    </FormDialog>
  );
};

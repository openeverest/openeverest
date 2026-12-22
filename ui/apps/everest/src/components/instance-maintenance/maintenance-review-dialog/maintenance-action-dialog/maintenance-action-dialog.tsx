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

import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import {
  Accordion,
  AccordionDetails,
  AccordionSummary,
  Alert,
  FormControlLabel,
  Stack,
  Typography,
} from '@mui/material';
import { CheckboxInput, CodeCopyBlock, LabeledContent } from '@percona/ui-lib';
import { FormDialog } from 'components/form-dialog';
import { Messages } from '../../instance-maintenance.messages';
import { requiresOutageAcknowledgement } from '../../instance-maintenance.utils';
import { MaintenanceImpact } from '../../maintenance-impact/maintenance-impact';
import {
  MaintenanceActionFields,
  MaintenanceActionFormValues,
  maintenanceActionSchema,
} from './maintenance-action-dialog-schema';
import {
  MaintenanceActionDialogProps,
  MaintenanceActionMode,
} from './maintenance-action-dialog.types';

const TITLE: Record<MaintenanceActionMode, string> = {
  approve: Messages.dialog.approveTitle,
  approveForLater: Messages.dialog.approveTitle,
  retry: Messages.dialog.retryTitle,
};

// Approval is apply-now, so the button says so; on a stopped instance it only
// records the approval.
const SUBMIT: Record<MaintenanceActionMode, string> = {
  approve: Messages.dialog.approveAndStart,
  approveForLater: Messages.dialog.approve,
  retry: Messages.dialog.retry,
};

const WHEN: Record<MaintenanceActionMode, string> = {
  approve: Messages.dialog.whenNow,
  approveForLater: Messages.dialog.whenStopped,
  retry: Messages.dialog.whenRetry,
};

// The dialog's stack spaces the fields already.
const STACKED_FIELD_SX = { mt: 0 };

// Keeps the box on the first line when a long instance name wraps the label.
const ACKNOWLEDGE_SX = {
  alignItems: 'flex-start',
  '& .MuiFormControlLabel-label': { pt: 1 },
};

const DEFAULT_VALUES: MaintenanceActionFormValues = {
  [MaintenanceActionFields.acknowledged]: false,
};

export const MaintenanceActionDialog = ({
  isOpen,
  closeModal,
  instanceName,
  namespace,
  action,
  mode,
  blockedMessage,
  submitting,
  onConfirm,
}: MaintenanceActionDialogProps) => {
  const requiresAcknowledgement = requiresOutageAcknowledgement(action);
  const token = action.approvalToken ?? '';

  return (
    <FormDialog<MaintenanceActionFormValues>
      isOpen={isOpen}
      closeModal={closeModal}
      headerMessage={TITLE[mode]}
      description={Messages.dialog.subtitle(instanceName, namespace)}
      schema={maintenanceActionSchema(requiresAcknowledgement)}
      defaultValues={DEFAULT_VALUES}
      onSubmit={onConfirm}
      submitMessage={SUBMIT[mode]}
      cancelMessage={Messages.dialog.cancel}
      submitting={submitting}
      disableSubmit={!!blockedMessage}
      size="XL"
      dataTestId="maintenance-action"
    >
      <Stack sx={{ gap: 2 }}>
        {blockedMessage && <Alert severity="info">{blockedMessage}</Alert>}
        <LabeledContent
          label={Messages.dialog.whatHappens}
          verticalStackSx={STACKED_FIELD_SX}
        >
          <Typography variant="body1">{action.description}</Typography>
        </LabeledContent>
        <MaintenanceImpact severity={action.severity} />
        <LabeledContent
          label={Messages.dialog.when}
          verticalStackSx={STACKED_FIELD_SX}
        >
          <Typography variant="body1">{WHEN[mode]}</Typography>
        </LabeledContent>
        <Accordion disableGutters>
          <AccordionSummary expandIcon={<ExpandMoreIcon />}>
            <Typography variant="sectionHeading">
              {Messages.dialog.details}
            </Typography>
          </AccordionSummary>
          <AccordionDetails>
            <Typography variant="body2">{Messages.dialog.actionId}</Typography>
            <CodeCopyBlock message={token} />
            <Typography variant="body2" sx={{ mt: 2 }}>
              {Messages.dialog.gitOps}
            </Typography>
            <CodeCopyBlock message={Messages.dialog.gitOpsSnippet(token)} />
          </AccordionDetails>
        </Accordion>
        {requiresAcknowledgement && (
          <FormControlLabel
            label={Messages.dialog.acknowledge(instanceName)}
            sx={ACKNOWLEDGE_SX}
            control={
              <CheckboxInput name={MaintenanceActionFields.acknowledged} />
            }
          />
        )}
      </Stack>
    </FormDialog>
  );
};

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

import { FormControlLabel } from '@mui/material';
import { CheckboxInput } from '@openeverest/ui-lib';
import { useEffect } from 'react';
import { useFormContext } from 'react-hook-form';
import { Messages } from '../../../instance-maintenance.messages';
import { MaintenanceActionFields } from '../maintenance-action-dialog-schema';

interface OutageAcknowledgementProps {
  required: boolean;
  instanceName: string;
}

// Keeps the box on the first line when a long instance name wraps the label.
const ACKNOWLEDGE_SX = {
  alignItems: 'flex-start',
  '& .MuiFormControlLabel-label': { pt: 1 },
};

export const OutageAcknowledgement = ({
  required,
  instanceName,
}: OutageAcknowledgementProps) => {
  const { trigger } = useFormContext();

  // The form doesn't validate again when its schema changes: without this, an
  // impact that drops while the dialog is open leaves the submit disabled.
  useEffect(() => {
    if (!required) {
      trigger();
    }
  }, [required, trigger]);

  return required ? (
    <FormControlLabel
      label={Messages.dialog.acknowledge(instanceName)}
      sx={ACKNOWLEDGE_SX}
      control={<CheckboxInput name={MaintenanceActionFields.acknowledged} />}
    />
  ) : null;
};

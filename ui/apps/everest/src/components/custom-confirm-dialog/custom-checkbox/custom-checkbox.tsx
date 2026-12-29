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
import { CustomCheckboxProps } from './custom-checkbox.types';

export const CustomCheckbox = ({
  formControlLabelProps,
  checkboxMessage,
  disabled = false,
}: CustomCheckboxProps) => (
  <FormControlLabel
    {...formControlLabelProps}
    label={checkboxMessage}
    control={<CheckboxInput disabled={disabled} name="dataCheckbox" />}
  />
);

export default CustomCheckbox;

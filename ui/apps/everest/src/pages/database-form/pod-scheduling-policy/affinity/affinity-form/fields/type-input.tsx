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

import { SelectInput } from '@openeverest/ui-lib';
import { MenuItem, SxProps, Theme } from '@mui/material';
import { AffinityType, AffinityTypeValue } from 'shared-types/affinity.types';
import { AffinityFormFields } from '../affinity-form.types';

const TypeInput = ({
  sx,
  helperText,
}: {
  sx?: SxProps<Theme>;
  helperText?: string;
}) => (
  <SelectInput
    name={AffinityFormFields.type}
    label={'Type'}
    helperText={helperText}
    selectFieldProps={{ sx: sx ?? { width: '213px' }, label: 'Type' }}
    data-testid="type-select"
  >
    {Object.values(AffinityType).map((value) => (
      <MenuItem key={value} value={value} data-testid={value}>
        {AffinityTypeValue[value]}
      </MenuItem>
    ))}
  </SelectInput>
);

export default TypeInput;

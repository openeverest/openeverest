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
import { DbType } from '@openeverest/types';
import { MenuItem } from '@mui/material';
import { AffinityFormFields } from '../affinity-form.types';
import { AffinityComponent } from 'shared-types/affinity.types';
import { getAffinityComponentLabel } from 'utils/db';

type Props = {
  disabled: boolean;
  components: AffinityComponent[];
  dbType: DbType;
};

const ComponentInput = ({ disabled, components, dbType }: Props) => (
  <SelectInput
    name={AffinityFormFields.component}
    label="Component"
    selectFieldProps={{
      label: 'Component',
      sx: { width: '213px' },
      disabled,
    }}
    data-testid="component-select"
  >
    {components.map((value) => (
      <MenuItem key={value} value={value} data-testid={value}>
        {getAffinityComponentLabel(dbType, value)}
      </MenuItem>
    ))}
  </SelectInput>
);

export default ComponentInput;

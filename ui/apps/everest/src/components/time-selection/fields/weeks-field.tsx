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

import { MenuItem, Typography } from '@mui/material';
import { useFormContext } from 'react-hook-form';
import { SelectInput } from '@openeverest/ui-lib';
import { Messages } from '../time-selection.messages';
import {
  TimeSelectionFields,
  WeekDays,
  weekDaysPlural,
} from '../time-selection.types';

export const WeeksField = () => {
  const { control } = useFormContext();
  return (
    <>
      <Typography variant="sectionHeading">{Messages.on}</Typography>
      <SelectInput
        name={TimeSelectionFields.weekDay}
        control={control}
        selectFieldProps={{
          sx: { minWidth: '120px' },
        }}
        data-testid="weeks-field"
      >
        {Object.values(WeekDays).map((value) => (
          <MenuItem key={value} value={value} data-testid={value}>
            {weekDaysPlural(value)}
          </MenuItem>
        ))}
      </SelectInput>
    </>
  );
};

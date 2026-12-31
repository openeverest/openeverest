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

import { ToggleButtonGroup } from '@mui/material';
import { kebabize } from '@openeverest/utils';
import LabeledContent from '../../../labeled-content';
import { Controller, useFormContext } from 'react-hook-form';
import { ToggleButtonGroupInputProps } from './toggle-button-group.types';

// TODO remove control prop from all inputs. We should just use useFormContext
const ToggleButtonGroupInput = ({
  name,
  label,
  controllerProps,
  labelProps,
  toggleButtonGroupProps = {},
  children,
}: ToggleButtonGroupInputProps) => {
  const { control, setValue } = useFormContext();
  const {
    sx: toggleButtonGroupSxProp,
    onChange: toggleButtonGroupOnChange = () => {},
    ...toggleButtonGroupRestProps
  } = toggleButtonGroupProps;
  const content = (
    <Controller
      name={name}
      control={control}
      render={({ field }) => (
        <ToggleButtonGroup
          {...field}
          fullWidth
          exclusive
          data-testid={`toggle-button-group-input-${kebabize(name)}`}
          sx={{
            '& > button': {
              flex: '1 1 0px',
            },
            ...toggleButtonGroupSxProp,
          }}
          onChange={(
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            event: React.MouseEvent<HTMLElement> | any,
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            value: any
          ) => {
            if (value !== null) {
              const isNumber = typeof value === 'number';
              if (isNumber) {
                event.target.valueAsNumber = value;
              } else {
                event.target.value = value;
              }

              toggleButtonGroupOnChange(
                event,
                isNumber ? event.target.valueAsNumber : event.target.value
              );
              setValue(name, value, { shouldTouch: true });
            }
          }}
          {...toggleButtonGroupRestProps}
        >
          {children}
        </ToggleButtonGroup>
      )}
      {...controllerProps}
    />
  );

  return label ? (
    <LabeledContent label={label} {...labelProps}>
      {content}
    </LabeledContent>
  ) : (
    content
  );
};

export default ToggleButtonGroupInput;

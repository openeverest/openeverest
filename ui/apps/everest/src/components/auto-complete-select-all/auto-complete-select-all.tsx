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

import { AutoCompleteInput } from '@openeverest/ui-lib';
import { useFormContext } from 'react-hook-form';
import { Checkbox, createFilterOptions } from '@mui/material';
import { AutoCompleteSelectAllTypes } from './auto-complete-select-all.types';
import { Messages } from './auto-complete-select-all.messages';

export function AutoCompleteSelectAll<T>({
  name,
  controllerProps,
  label,
  labelProps,
  autoCompleteProps,
  textFieldProps,
  options,
  loading,
  isRequired,
  disabled,
  optionLabelName,
}: AutoCompleteSelectAllTypes<string | T>) {
  const { setValue, watch, trigger } = useFormContext();
  const fieldValue = watch(name);

  return (
    <AutoCompleteInput
      name={name}
      controllerProps={controllerProps}
      label={label}
      labelProps={labelProps}
      loading={loading}
      options={options}
      textFieldProps={textFieldProps}
      autoCompleteProps={{
        multiple: true,
        disableCloseOnSelect: true,
        filterOptions: (options, params): (string | T)[] => {
          const filter = createFilterOptions<T | string>();
          const filtered = filter(options, params);
          return [Messages.selectAll, ...filtered];
        },
        onChange: (_event, newValue) => {
          if (
            Array.isArray(newValue) &&
            newValue.find((option) => option === Messages.selectAll)
          ) {
            setValue(name, fieldValue.length === options.length ? [] : options);
            trigger(name);
          } else {
            setValue(name, newValue);
            trigger(name);
          }
        },
        renderOption: (props, option, { selected }) => {
          return (
            <li {...props}>
              <Checkbox
                style={{ marginRight: 8 }}
                checked={
                  option === Messages.selectAll
                    ? options.length === fieldValue.length
                    : selected
                }
              />
              {
                // @ts-ignore
                typeof option === 'string' ? option : option[optionLabelName]
              }
            </li>
          );
        },
        getOptionLabel: (option) =>
          // @ts-ignore
          typeof option === 'string' ? option : option[optionLabelName],
        ...autoCompleteProps,
      }}
      isRequired={isRequired}
      disabled={disabled}
    />
  );
}

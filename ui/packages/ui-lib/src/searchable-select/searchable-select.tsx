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

import {
  Autocomplete,
  Box,
  TextField,
  createFilterOptions,
} from '@mui/material';
import { useMemo } from 'react';
import type {
  SearchableSelectAction,
  SearchableSelectProps,
} from './searchable-select.types';

type SelectItem<T> =
  | { kind: 'option'; value: T }
  | { kind: 'action'; action: SearchableSelectAction };

export const SearchableSelect = <T,>({
  label,
  noOptionsText,
  options,
  value,
  getOptionLabel,
  isOptionEqualToValue,
  onChange,
  renderOptionContent,
  action,
  disabled = false,
  sx,
  dataTestId,
}: SearchableSelectProps<T>) => {
  const items = useMemo<SelectItem<T>[]>(
    () => options.map((option) => ({ kind: 'option', value: option })),
    [options]
  );
  const selected = useMemo<SelectItem<T>>(
    () => ({ kind: 'option', value }),
    [value]
  );
  const filter = useMemo(
    () =>
      createFilterOptions<SelectItem<T>>({
        stringify: (item) =>
          item.kind === 'option'
            ? getOptionLabel(item.value)
            : item.action.label,
      }),
    [getOptionLabel]
  );

  return (
    <Autocomplete<SelectItem<T>, false, true, false>
      value={selected}
      options={items}
      disabled={disabled}
      data-testid={dataTestId}
      disableClearable
      forcePopupIcon
      sx={sx}
      noOptionsText={noOptionsText}
      isOptionEqualToValue={(option, candidate) => {
        if (option.kind !== 'option' || candidate.kind !== 'option') {
          return false;
        }
        return isOptionEqualToValue
          ? isOptionEqualToValue(option.value, candidate.value)
          : option.value === candidate.value;
      }}
      getOptionLabel={(item) =>
        item.kind === 'option' ? getOptionLabel(item.value) : item.action.label
      }
      filterOptions={(availableItems, state) => {
        const filteredItems = filter(availableItems, state);
        return action
          ? [...filteredItems, { kind: 'action', action }]
          : filteredItems;
      }}
      onChange={(_, item) => {
        if (item.kind === 'action') {
          item.action.onSelect();
        } else {
          onChange(item.value);
        }
      }}
      renderInput={(params) => (
        <TextField
          {...params}
          size="small"
          slotProps={{
            htmlInput: {
              ...params.inputProps,
              'aria-label': label,
            },
          }}
        />
      )}
      renderOption={(props, item) => {
        const { key, ...optionProps } = props;
        return item.kind === 'action' ? (
          <Box
            component="li"
            key={key}
            {...optionProps}
            sx={{
              borderTop: 1,
              borderColor: 'divider',
              color: 'primary.main',
              display: 'flex',
              gap: 1,
            }}
          >
            {item.action.icon}
            {item.action.label}
          </Box>
        ) : (
          <li key={key} {...optionProps}>
            {renderOptionContent
              ? renderOptionContent(item.value)
              : getOptionLabel(item.value)}
          </li>
        );
      }}
    />
  );
};

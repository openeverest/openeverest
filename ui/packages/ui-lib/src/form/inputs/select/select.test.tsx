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

import { MenuItem } from '@mui/material';
import { render, screen } from '@testing-library/react';
import { FormProvider, useForm } from 'react-hook-form';
import SelectInput from './select';
import { SelectInputProps } from './select.types';

const Form = (
  props: Pick<SelectInputProps, 'isRequired' | 'formControlProps'>
) => {
  const methods = useForm({ defaultValues: { type: 's3' } });
  return (
    <FormProvider {...methods}>
      <SelectInput name="type" label="Type" {...props}>
        <MenuItem value="s3">S3</MenuItem>
      </SelectInput>
    </FormProvider>
  );
};

describe('SelectInput', () => {
  it('marks the field as required when isRequired is set', () => {
    render(<Form isRequired />);

    expect(screen.getByText('Type', { selector: 'label' })).toHaveTextContent(
      'Type *'
    );
    expect(screen.getByRole('combobox')).toBeRequired();
  });

  it('does not mark the field as required by default', () => {
    render(<Form />);

    expect(
      screen.getByText('Type', { selector: 'label' })
    ).not.toHaveTextContent('*');
    expect(screen.getByRole('combobox')).not.toBeRequired();
  });

  it('lets formControlProps override isRequired', () => {
    render(<Form isRequired formControlProps={{ required: false }} />);

    expect(screen.getByRole('combobox')).not.toBeRequired();
  });
});

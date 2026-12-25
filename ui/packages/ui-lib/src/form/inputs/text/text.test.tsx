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

import { render, screen } from '@testing-library/react';
import { createRef } from 'react';
import { FormProvider, useForm } from 'react-hook-form';
import TextInput from './text';

const Form = () => {
  const methods = useForm({ defaultValues: { name: '' } });
  return (
    <FormProvider {...methods}>
      <TextInput name="name" label="Name" />
      <button type="button" onClick={() => methods.setFocus('name')}>
        Focus name
      </button>
    </FormProvider>
  );
};

describe('TextInput', () => {
  it('connects the React Hook Form ref to the native input', () => {
    render(<Form />);

    screen.getByRole('button', { name: 'Focus name' }).click();

    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveFocus();
  });

  it('preserves an external TextField input ref', () => {
    const inputRef = createRef<HTMLInputElement>();
    const ExternalRefForm = () => {
      const methods = useForm({ defaultValues: { name: '' } });
      return (
        <FormProvider {...methods}>
          <TextInput name="name" label="Name" textFieldProps={{ inputRef }} />
        </FormProvider>
      );
    };

    render(<ExternalRefForm />);

    expect(inputRef.current).toBe(
      screen.getByRole('textbox', { name: 'Name' })
    );
  });
});

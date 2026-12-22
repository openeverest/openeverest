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

import { act, renderHook } from '@testing-library/react';
import { zodResolver } from '@hookform/resolvers/zod';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { useServerFieldErrors } from './useServerFieldErrors';

const schema = z.object({ name: z.string(), namespace: z.string() });
type Values = z.infer<typeof schema>;

const renderForm = () =>
  renderHook(() => {
    const methods = useForm<Values>({
      mode: 'onChange',
      resolver: zodResolver(schema),
      defaultValues: { name: 'orders', namespace: 'dev' },
    });
    return { methods, serverErrors: useServerFieldErrors(methods) };
  });

type RenderedForm = ReturnType<typeof renderForm>['result'];

const errorOf = (result: RenderedForm, field: keyof Values) =>
  result.current.methods.getFieldState(field).error?.message;

describe('useServerFieldErrors', () => {
  it('keeps a server error through a full revalidation until the field is edited', async () => {
    const { result } = renderForm();

    act(() =>
      result.current.serverErrors.show([
        { field: 'name', message: 'Not allowed' },
      ])
    );
    // The wizard revalidates the whole form on every step change.
    await act(() => result.current.methods.trigger());
    expect(errorOf(result, 'name')).toBe('Not allowed');

    await act(() =>
      result.current.methods.setValue('name', 'payments', {
        shouldValidate: true,
      })
    );
    await act(() => result.current.methods.trigger());
    expect(errorOf(result, 'name')).toBeUndefined();
  });

  it('releases the fields of a replaced or cleared server error', () => {
    const { result } = renderForm();

    act(() =>
      result.current.serverErrors.show([
        { field: 'name', message: 'Not allowed' },
      ])
    );
    act(() =>
      result.current.serverErrors.show([
        { field: 'namespace', message: 'Namespace not allowed' },
      ])
    );
    expect(errorOf(result, 'name')).toBeUndefined();
    expect(errorOf(result, 'namespace')).toBe('Namespace not allowed');

    act(() => result.current.serverErrors.clear());
    expect(errorOf(result, 'namespace')).toBeUndefined();
  });
});

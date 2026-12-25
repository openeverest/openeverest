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

import { render, screen, waitFor } from '@testing-library/react';
import {
  focusAuthorizationField,
  hasOnlyServerErrors,
} from './authorization-form-error.utils';

describe('authorization form error utils', () => {
  it('recognizes only server-owned errors as retryable', () => {
    expect(hasOnlyServerErrors({})).toBe(false);
    expect(
      hasOnlyServerErrors({
        name: { type: 'required', message: 'Required' },
      })
    ).toBe(false);
    expect(
      hasOnlyServerErrors({
        name: { type: 'server', message: 'Denied' },
        spec: {
          backups: { type: 'server', message: 'Denied' },
        },
      })
    ).toBe(true);
    expect(
      hasOnlyServerErrors({
        name: { type: 'server', message: 'Denied' },
        replicas: { type: 'min', message: 'Too small' },
      })
    ).toBe(false);
  });

  it('focuses a custom authorization anchor', async () => {
    render(
      <button type="button" data-authorization-field="backup.schedules">
        Schedules
      </button>
    );
    const setFocus = vi.fn();

    focusAuthorizationField('backup.schedules', setFocus);

    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Schedules' })).toHaveFocus()
    );
    expect(setFocus).toHaveBeenCalledWith('backup.schedules');
  });
});

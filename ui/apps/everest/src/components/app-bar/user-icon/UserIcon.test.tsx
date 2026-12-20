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

import { fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import AppBarUserIcon from './UserIcon';

vi.mock('api/session-token', () => ({
  getAuthToken: () => 'eyJhbGciOiJub25lIn0.eyJzdWIiOiJkZW1vIn0.',
}));

describe('user menu', () => {
  it('navigates to identity and access', async () => {
    render(
      <MemoryRouter initialEntries={['/databases']}>
        <Routes>
          <Route path="/databases" element={<AppBarUserIcon />} />
          <Route path="/account/identity" element={<div>Identity page</div>} />
        </Routes>
      </MemoryRouter>
    );

    fireEvent.click(screen.getByRole('button', { name: 'user' }));
    fireEvent.click(
      await screen.findByRole('menuitem', {
        name: 'View identity and access details for demo',
      })
    );

    expect(await screen.findByText('Identity page')).toBeVisible();
  });
});

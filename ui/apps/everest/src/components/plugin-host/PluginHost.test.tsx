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
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import PluginHost from './PluginHost';

const testState = vi.hoisted(() => ({
  loading: false,
  plugins: [],
}));

vi.mock('contexts/plugins', () => ({
  usePlugins: () => testState,
}));

describe('PluginHost', () => {
  it('renders an unavailable state without disclosing a denied plugin name', () => {
    render(
      <MemoryRouter initialEntries={['/plugins/private-plugin']}>
        <Routes>
          <Route path="/plugins/:pluginName/*" element={<PluginHost />} />
        </Routes>
      </MemoryRouter>
    );

    expect(screen.getByText('Plugin unavailable')).toBeInTheDocument();
    expect(screen.queryByText(/private-plugin/)).not.toBeInTheDocument();
  });
});

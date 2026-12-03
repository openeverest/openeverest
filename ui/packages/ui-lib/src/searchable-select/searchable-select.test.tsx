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
import { SearchableSelect } from './searchable-select';

describe('SearchableSelect', () => {
  it('filters options and reports the selected value', () => {
    const handleChange = vi.fn();
    render(
      <SearchableSelect
        label="Cluster"
        noOptionsText="No clusters"
        options={['Main', 'Alpha', 'Beta']}
        value="Main"
        getOptionLabel={(option) => option}
        onChange={handleChange}
      />
    );

    const input = screen.getByRole('combobox', { name: 'Cluster' });
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: 'alp' } });

    expect(screen.getByText('Alpha')).toBeInTheDocument();
    expect(screen.queryByText('Beta')).not.toBeInTheDocument();
    fireEvent.click(screen.getByText('Alpha'));
    expect(handleChange).toHaveBeenCalledWith('Alpha');
  });

  it('keeps the action available independently of the filter', () => {
    const handleAction = vi.fn();
    render(
      <SearchableSelect
        label="Cluster"
        noOptionsText="No clusters"
        options={['Main', 'Alpha']}
        value="Main"
        getOptionLabel={(option) => option}
        onChange={vi.fn()}
        action={{ label: 'Add cluster', onSelect: handleAction }}
      />
    );

    const input = screen.getByRole('combobox', { name: 'Cluster' });
    fireEvent.change(input, { target: { value: 'missing' } });
    fireEvent.click(screen.getByText('Add cluster'));

    expect(handleAction).toHaveBeenCalledOnce();
  });
});

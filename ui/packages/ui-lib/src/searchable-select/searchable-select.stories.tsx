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

import { Add } from '@mui/icons-material';
import type { Meta, StoryObj } from '@storybook/react';
import { useState } from 'react';
import { SearchableSelect } from './searchable-select';
import type { SearchableSelectProps } from './searchable-select.types';

const meta = {
  title: 'Inputs/SearchableSelect',
  component: SearchableSelect,
  tags: ['autodocs'],
} satisfies Meta<SearchableSelectProps<string>>;

export default meta;
type Story = StoryObj<SearchableSelectProps<string>>;

export const WithAction: Story = {
  args: {
    label: 'Cluster',
    noOptionsText: 'No matching clusters',
    options: ['main', 'eu-production', 'us-production', 'staging'],
    value: 'main',
    getOptionLabel: (option: string) => option,
    onChange: () => undefined,
  },
  render: function Render() {
    const options = ['main', 'eu-production', 'us-production', 'staging'];
    const [value, setValue] = useState(options[0]);

    return (
      <SearchableSelect
        label="Cluster"
        noOptionsText="No matching clusters"
        options={options}
        value={value}
        getOptionLabel={(option) => option}
        onChange={setValue}
        action={{
          label: 'Add cluster',
          icon: <Add fontSize="small" />,
          onSelect: () => undefined,
        }}
        sx={{ width: 240 }}
      />
    );
  },
};

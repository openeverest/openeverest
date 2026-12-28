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
import { TestWrapper } from 'utils/test';
import EmptyStateDatabases from './empty-state-databases';

vi.mock('hooks/api/providers/useProviders', () => ({
  useProviders: () => ({ data: [] }),
}));
vi.mock('./no-providers', () => ({
  NoProviders: () => <div data-testid="no-providers" />,
}));

const renderEmptyState = (providersListComplete: boolean) =>
  render(
    <TestWrapper>
      <EmptyStateDatabases
        hasCreatePermission
        providersListComplete={providersListComplete}
      />
    </TestWrapper>
  );

describe('EmptyStateDatabases without providers', () => {
  it('says none is installed when the list is complete', () => {
    renderEmptyState(true);

    expect(screen.getByTestId('no-providers')).toBeInTheDocument();
  });

  it('asks for access when the list may hide some', () => {
    renderEmptyState(false);

    expect(
      screen.getByText('No providers are available to you')
    ).toBeInTheDocument();
    expect(
      screen.getByText('Ask your administrator for access.')
    ).toBeInTheDocument();
    expect(screen.queryByTestId('no-providers')).not.toBeInTheDocument();
  });
});

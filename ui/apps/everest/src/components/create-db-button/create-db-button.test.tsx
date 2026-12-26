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
import { CreateDbButton } from './create-db-button';
import { Messages } from './create-db-button.messages';

interface Provider {
  name: string;
}

interface Mocks {
  providers: Provider[];
  providersLoading: boolean;
  prefetchPresets: ReturnType<typeof vi.fn>;
  navigate: ReturnType<typeof vi.fn>;
}

const mocks = vi.hoisted<Mocks>(() => ({
  providers: [],
  providersLoading: false,
  prefetchPresets: vi.fn(),
  navigate: vi.fn(),
}));

vi.mock('hooks/api/providers', () => ({
  useProviders: () => ({
    data: mocks.providers,
    isLoading: mocks.providersLoading,
  }),
}));

vi.mock('hooks/api/instance-presets', () => ({
  usePrefetchPresets: () => mocks.prefetchPresets,
}));

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return { ...actual, useNavigate: () => mocks.navigate };
});

vi.mock('./drawer-body', () => ({
  DrawerBody: ({ providers }: { providers: Provider[] }) => (
    <div data-testid="drawer-body">
      {providers.map((p) => p.name).join(',')}
    </div>
  ),
}));

describe('CreateDbButton', () => {
  beforeEach(() => {
    mocks.providers = [];
    mocks.providersLoading = false;
    mocks.prefetchPresets.mockReset();
    mocks.navigate.mockReset();
  });

  it('opens the provider drawer without a dropdown arrow when several providers are installed', async () => {
    mocks.providers = [{ name: 'pg' }, { name: 'mysql' }];

    render(<CreateDbButton />);

    const button = await screen.findByTestId('add-db-cluster-button');
    expect(button).toHaveTextContent(Messages.createDatabase);
    expect(button.querySelector('.MuiButton-endIcon')).toBeNull();
    expect(button).toHaveAttribute('aria-haspopup', 'dialog');

    fireEvent.click(button);

    expect(button).toHaveAttribute('aria-expanded', 'true');
    expect(await screen.findByTestId('drawer-body')).toHaveTextContent(
      'pg,mysql'
    );
  });

  it('navigates straight to the form for a single provider', async () => {
    const provider = { name: 'pg' };
    mocks.providers = [provider];

    render(<CreateDbButton />);

    const button = await screen.findByTestId('add-db-cluster-button');
    expect(button.querySelector('.MuiButton-endIcon')).toBeNull();
    expect(button).not.toHaveAttribute('aria-haspopup');

    fireEvent.click(button);

    expect(mocks.prefetchPresets).toHaveBeenCalledWith(provider);
    expect(mocks.navigate).toHaveBeenCalledWith('/databases/new', {
      state: { selectedDbProvider: provider },
    });
    expect(
      screen.queryByTestId('add-db-cluster-button-menu')
    ).not.toBeInTheDocument();
  });
});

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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { HttpApi } from '@generated/api-types';
import { getWhoAmI } from 'api/whoami';
import { renewSession } from 'api/session-token';
import { IdentityPage } from './identity-page';

vi.mock('api/whoami', () => ({ getWhoAmI: vi.fn() }));
vi.mock('api/session-token', () => ({ renewSession: vi.fn() }));

const local: HttpApi.components['schemas']['WhoAmI'] = {
  subject: 'demo',
  kind: 'local',
  issuer: 'OpenEverest',
  groups: [],
  roles: [],
  effectiveRules: 0,
};

const renderPage = () =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <IdentityPage />
    </QueryClientProvider>
  );

describe('Identity and access page', () => {
  beforeEach(() => vi.resetAllMocks());

  it('shows confirmed zero access and keeps technical details collapsed', async () => {
    vi.mocked(getWhoAmI).mockResolvedValue(local);
    renderPage();

    expect(
      await screen.findByText(
        'No access rules apply to your account. Ask your administrator to grant access.'
      )
    ).toBeVisible();
    expect(screen.getByText('demo')).not.toBeVisible();

    fireEvent.click(screen.getByRole('button', { name: 'Technical details' }));
    expect(await screen.findByText('demo')).toBeVisible();
  });

  it('does not turn unavailable bindings into confirmed zero access', async () => {
    vi.mocked(getWhoAmI).mockResolvedValue({
      ...local,
      effectiveRules: null,
    });
    renderPage();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Role information is currently unavailable.'
    );
    expect(
      screen.queryByText(
        'No access rules apply to your account. Ask your administrator to grant access.'
      )
    ).not.toBeInTheDocument();
  });

  it('offers retry on failure without reporting an empty identity', async () => {
    vi.mocked(getWhoAmI)
      .mockRejectedValueOnce(new Error('Unavailable'))
      .mockResolvedValueOnce(local);
    renderPage();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Your identity could not be loaded'
    );
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByText('Local account')).toBeVisible();
  });

  it('keeps role provenance and rereads SSO groups only after renewal', async () => {
    const sso: typeof local = {
      ...local,
      kind: 'sso',
      groups: ['operators'],
      roles: [
        { name: 'reader', via: 'user' },
        { name: 'reader', via: 'group', group: 'operators' },
      ],
      effectiveRules: 1,
    };
    vi.mocked(getWhoAmI)
      .mockResolvedValueOnce(sso)
      .mockResolvedValueOnce({
        ...sso,
        groups: ['auditors'],
        roles: [],
      });
    vi.mocked(renewSession)
      .mockResolvedValueOnce(null)
      .mockResolvedValueOnce('renewed');
    renderPage();

    expect(await screen.findByText('operators')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'Technical details' }));
    expect(await screen.findByText('reader — via your account')).toBeVisible();
    expect(screen.getByText('reader — via group operators')).toBeVisible();

    const refresh = screen.getByRole('button', {
      name: 'Refresh SSO identity',
    });
    fireEvent.click(refresh);
    expect(await screen.findByText(/could not be refreshed/)).toBeVisible();
    expect(getWhoAmI).toHaveBeenCalledTimes(1);

    fireEvent.click(refresh);
    expect(await screen.findByText('auditors')).toBeVisible();
    expect(screen.queryByText('operators')).not.toBeInTheDocument();
  });

  it('shows progress while refreshing the SSO identity', async () => {
    const sso: typeof local = {
      ...local,
      kind: 'sso',
      groups: ['operators'],
      effectiveRules: 1,
    };
    let finishRenewal: ((token: string) => void) | undefined;
    vi.mocked(getWhoAmI).mockResolvedValue(sso);
    vi.mocked(renewSession).mockImplementation(
      () =>
        new Promise<string>((resolve) => {
          finishRenewal = resolve;
        })
    );
    renderPage();

    const refresh = await screen.findByRole('button', {
      name: 'Refresh SSO identity',
    });
    fireEvent.click(refresh);

    expect(
      await screen.findByRole('button', { name: 'Refreshing identity…' })
    ).toBeDisabled();
    expect(await screen.findByRole('progressbar')).toBeVisible();

    finishRenewal?.('renewed');
    expect(
      await screen.findByRole('button', { name: 'Refresh SSO identity' })
    ).toBeEnabled();
  });
});

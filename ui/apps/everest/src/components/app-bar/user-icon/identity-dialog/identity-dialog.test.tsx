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

import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { HttpApi } from '@generated/api-types';
import { getWhoAmI } from 'api/whoami';
import { renewSession } from 'api/session-token';
import AppBarUserIcon from '../UserIcon';

vi.mock('api/whoami', () => ({ getWhoAmI: vi.fn() }));
vi.mock('api/session-token', () => ({
  getAuthToken: () => 'eyJhbGciOiJub25lIn0.eyJzdWIiOiJkZW1vIn0.',
  renewSession: vi.fn(),
}));

const local: HttpApi.components['schemas']['WhoAmI'] = {
  subject: 'demo',
  kind: 'local',
  issuer: 'OpenEverest',
  groups: [],
  roles: [],
  effectiveRules: 0,
};

const mountMenu = () =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AppBarUserIcon />
    </QueryClientProvider>
  );

const openIdentity = async () => {
  fireEvent.click(screen.getByRole('button', { name: 'user' }));
  fireEvent.click(
    await screen.findByRole('menuitem', {
      name: 'View identity and access details for demo',
    })
  );
  return within(
    await screen.findByRole('dialog', { name: 'Identity and access' })
  );
};

describe('My identity', () => {
  beforeEach(() => vi.resetAllMocks());

  it('only reads on open and does not reuse an old identity or turn unknown into zero', async () => {
    vi.mocked(getWhoAmI)
      .mockResolvedValueOnce(local)
      .mockResolvedValueOnce({
        ...local,
        subject: 'next-account',
        effectiveRules: null,
      });
    mountMenu();
    expect(getWhoAmI).not.toHaveBeenCalled();
    const first = await openIdentity();
    expect(
      await first.findByText(
        'No access rules apply to your account. Ask your administrator to grant access.'
      )
    ).toBeVisible();
    expect(
      first.queryByRole('button', { name: 'Refresh SSO identity' })
    ).not.toBeInTheDocument();
    fireEvent.click(first.getByRole('button', { name: 'close' }));

    const next = await openIdentity();
    expect(next.getByText('next-account')).toBeVisible();
    expect(
      next.queryByText(
        'No access rules apply to your account. Ask your administrator to grant access.'
      )
    ).not.toBeInTheDocument();
    expect(next.queryByText('Effective rules')).not.toBeInTheDocument();
    expect(next.queryByText('demo')).not.toBeInTheDocument();
  });

  it('offers retry on failure without reporting an empty identity', async () => {
    vi.mocked(getWhoAmI)
      .mockRejectedValueOnce(new Error('Unavailable'))
      .mockResolvedValueOnce(local);
    mountMenu();
    const dialog = await openIdentity();
    expect(await dialog.findByRole('alert')).toHaveTextContent(
      'Your identity could not be loaded'
    );
    expect(
      dialog.queryByText(
        'No access rules apply to your account. Ask your administrator to grant access.'
      )
    ).not.toBeInTheDocument();
    fireEvent.click(dialog.getByRole('button', { name: 'Retry' }));
    expect(await dialog.findByText('demo')).toBeVisible();
  });

  it('keeps every role source and only rereads SSO groups after successful renewal', async () => {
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
    mountMenu();
    const dialog = await openIdentity();
    expect(await dialog.findByText('reader — via your account')).toBeVisible();
    expect(dialog.getByText('reader — via group operators')).toBeVisible();
    const refresh = dialog.getByRole('button', {
      name: 'Refresh SSO identity',
    });
    fireEvent.click(refresh);
    expect(await dialog.findByRole('alert')).toHaveTextContent(
      'could not be refreshed'
    );
    expect(getWhoAmI).toHaveBeenCalledTimes(1);
    fireEvent.click(refresh);
    expect(await dialog.findByText('auditors')).toBeVisible();
    expect(dialog.queryByText('operators')).not.toBeInTheDocument();
    expect(dialog.queryByRole('alert')).not.toBeInTheDocument();
  });
});

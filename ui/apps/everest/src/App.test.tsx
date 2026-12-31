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
import type { InternalAxiosRequestConfig } from 'axios';
import { User, UserManager } from 'oidc-react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { beginAuthorizationSession } from 'api/session-token';
import { POST_LOGIN_REDIRECT_KEY } from 'contexts/auth/auth.utils';
import { Messages as LoginMessages } from 'pages/login/Login.messages';
import router from 'router';
import App from './App';

// The whole app renders here, which takes longer than the default second on a busy machine.
const APP_TIMEOUT = { timeout: 10_000 };

const OIDC_USER_KEY = 'oidc.user:https://idp.example:openeverest-client';

const { openeverestToken } = vi.hoisted(() => {
  const claims = { iss: 'openeverest', sub: 'sso-user', exp: 9999999999 };
  return { openeverestToken: `e30.${btoa(JSON.stringify(claims))}.signature` };
});

// Only the network is faked, so the real session-token and oidc-react decide who owns the
// callback page and whether the exchanged token is kept.
vi.mock('axios', async (importOriginal) => {
  const actual = await importOriginal<typeof import('axios')>();
  actual.default.defaults.adapter = async (
    config: InternalAxiosRequestConfig
  ) => {
    const reply = (status: number, data: unknown) => {
      const response = { status, data, statusText: '', headers: {}, config };
      if (status >= 400) {
        throw new actual.AxiosError('', '', config, {}, response);
      }
      return response;
    };

    if (config.url === '/settings') {
      return reply(200, {
        oidcConfig: {
          clientId: 'openeverest-client',
          issuerURL: 'https://idp.example',
          scopes: ['openid'],
        },
      });
    }
    if (config.url === '/auth/token') {
      const { subject_token: idToken } = JSON.parse(config.data);
      // SSO sessions have no refresh token cookie, so the refresh grant fails.
      if (idToken !== 'idp-id-token') {
        return reply(400, {});
      }
      // Slower than the bootstrap's single request, as the real exchange is.
      await new Promise((resolve) => setTimeout(resolve, 50));
      return reply(200, { access_token: openeverestToken });
    }
    return reply(404, {});
  };
  return actual;
});

const oidcUser = new User({
  id_token: 'idp-id-token',
  access_token: 'idp-access-token',
  token_type: 'Bearer',
  profile: {
    iss: 'https://idp.example',
    sub: 'sso-user',
    aud: 'openeverest-client',
    exp: 9999999999,
    iat: 0,
  },
  expires_at: 9999999999,
});

describe('App SSO callback page', { timeout: 15_000 }, () => {
  let assignedHref: string | undefined;

  const openCallbackPage = async (search: string) => {
    await router.navigate(`/login-callback${search}`);
    render(<App />);
  };

  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    beginAuthorizationSession();

    assignedHref = undefined;
    const browserLocation = new Proxy(window.location, {
      get: (target, property) => Reflect.get(target, property, target),
      set: (target, property, value) => {
        if (property === 'href') {
          assignedHref = String(value);
          return true;
        }
        return Reflect.set(target, property, value, target);
      },
    });
    vi.spyOn(window, 'location', 'get').mockReturnValue(browserLocation);

    vi.spyOn(UserManager.prototype, 'signinCallback').mockImplementation(
      async function (this: UserManager) {
        await this.storeUser(oidcUser);
        return oidcUser;
      }
    );
  });

  afterEach(() => {
    vi.restoreAllMocks();
    localStorage.clear();
    sessionStorage.clear();
  });

  // Regression for #4032: the session bootstrap logged out during the exchange, so its result
  // was dropped and every SSO login ended on /login.
  it('keeps the exchanged token and opens the saved deep link', async () => {
    const deepLink = '/settings/namespaces?probe=sso';
    sessionStorage.setItem(POST_LOGIN_REDIRECT_KEY, deepLink);

    await openCallbackPage('?code=abc&state=xyz');

    await waitFor(() => expect(assignedHref).toBe(deepLink), APP_TIMEOUT);
    expect(localStorage.getItem('openeverestToken')).toBe(openeverestToken);
    expect(sessionStorage.getItem(POST_LOGIN_REDIRECT_KEY)).toBeNull();
  });

  it('returns to the login page after a reload interrupted the exchange', async () => {
    sessionStorage.setItem(OIDC_USER_KEY, oidcUser.toStorageString());

    await openCallbackPage('?code=abc&state=xyz');

    await screen.findByText(LoginMessages.ssoLoginError, {}, APP_TIMEOUT);
    expect(router.state.location.pathname).toBe('/login');
    expect(sessionStorage.getItem(OIDC_USER_KEY)).toBeNull();
  });

  it('opens the app when a logged-in user goes back to the callback page', async () => {
    sessionStorage.setItem(OIDC_USER_KEY, oidcUser.toStorageString());
    localStorage.setItem('openeverestToken', openeverestToken);

    await openCallbackPage('?code=abc&state=xyz');

    await screen.findByTestId('user-appbar-button', {}, APP_TIMEOUT);
    expect(router.state.location.pathname).not.toMatch(/^\/login/);
    expect(localStorage.getItem('openeverestToken')).toBe(openeverestToken);
  });

  it('returns to the login page when the IdP denies access', async () => {
    await openCallbackPage('?error=access_denied&state=xyz');

    await screen.findByText(LoginMessages.ssoLoginError, {}, APP_TIMEOUT);
    expect(router.state.location.pathname).toBe('/login');
  });
});

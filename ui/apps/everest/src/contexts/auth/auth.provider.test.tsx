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

import { vi, describe, it, expect, beforeEach, afterEach } from 'vitest';
import {
  fireEvent,
  render,
  act,
  screen,
  waitFor,
} from '@testing-library/react';
import React from 'react';
import { AuthContext } from 'contexts/auth';
import { POST_LOGIN_REDIRECT_KEY } from './auth.utils';

// Mock oidc-react
const mockUserManager = {
  events: {
    addUserLoaded: vi.fn(),
    addAccessTokenExpiring: vi.fn(),
    removeAccessTokenExpiring: vi.fn(),
  },
  signinSilentCallback: vi.fn(),
  signinSilent: vi.fn(),
  clearStaleState: vi.fn(),
  removeUser: vi.fn(),
  getUser: vi.fn(),
};

vi.mock('oidc-react', async (importOriginal) => ({
  hasCodeInUrl: (await importOriginal<typeof import('oidc-react')>())
    .hasCodeInUrl,
  AuthProvider: ({ children }: { children: React.ReactNode }) => (
    <>{children}</>
  ),
  useAuth: () => ({
    signIn: vi.fn(),
    userManager: mockUserManager,
  }),
}));

// Mock api module
vi.mock('api/api', () => ({
  api: { post: vi.fn() },
  addApiErrorInterceptor: vi.fn(),
  removeApiErrorInterceptor: vi.fn(),
  addApiAuthInterceptor: vi.fn(),
  removeApiAuthInterceptor: vi.fn(),
}));

// Mock session-token
const mockRefreshSession = vi.fn();
const mockGetAccessToken = vi.fn();
const mockGetAccessTokenExpiry = vi.fn();
const mockClearAuthorizationSession = vi.fn(() => Promise.resolve());
const mockCommitSsoAccessToken = vi.fn<
  (token: string, lifecycleVersion: number) => boolean
>(() => true);

vi.mock('api/session-token', () => ({
  beginAuthorizationSession: vi.fn(() => 1),
  commitAccessToken: vi.fn(() => true),
  commitSsoAccessToken: (token: string, lifecycleVersion: number) =>
    mockCommitSsoAccessToken(token, lifecycleVersion),
  getAccessToken: (...args: unknown[]) => mockGetAccessToken(...args),
  getAuthToken: () =>
    mockGetAccessToken() || localStorage.getItem('everestToken'),
  getAuthorizationLifecycleVersion: vi.fn(() => 1),
  isAuthorizationLifecycleCurrent: vi.fn(() => true),
  getAuthorizationSessionGeneration: vi.fn(() => 0),
  getAccessTokenExpiry: (...args: unknown[]) =>
    mockGetAccessTokenExpiry(...args),
  clearAccessToken: vi.fn(),
  clearAuthorizationSession: () => mockClearAuthorizationSession(),
  refreshSession: (...args: unknown[]) => mockRefreshSession(...args),
  renewSession: vi.fn(() => Promise.resolve('everest-jwt')),
  setSsoTokenRefresher: vi.fn(),
  subscribeAuthorizationSession: vi.fn(() => vi.fn()),
}));

const mockStartAuthorizationRevisionSync = vi.fn();
const mockStopAuthorizationRevisionSync = vi.fn();
const mockRefreshAuthorizationRevisionSnapshot = vi.fn();
vi.mock('api/authorization-revision-sync', () => ({
  startAuthorizationRevisionSync: () => mockStartAuthorizationRevisionSync(),
  stopAuthorizationRevisionSync: () => mockStopAuthorizationRevisionSync(),
  refreshAuthorizationRevisionSnapshot: () =>
    mockRefreshAuthorizationRevisionSnapshot(),
}));

// Mock notistack
const mockEnqueueSnackbar = vi.fn();
vi.mock('notistack', () => ({
  enqueueSnackbar: (...args: unknown[]) => mockEnqueueSnackbar(...args),
}));

const mockInvalidateSelfAccessReviews = vi.fn();
vi.mock('utils/self-access-reviews/self-access-reviews', () => ({
  invalidateSelfAccessReviews: () => mockInvalidateSelfAccessReviews(),
}));

// Mock consts
vi.mock('consts', () => ({
  DEFAULT_CLUSTER_NAME: 'main',
  EVEREST_JWT_ISSUER: 'everest',
}));

// Mock jwt-decode
vi.mock('jwt-decode', () => ({
  jwtDecode: () => ({ iss: 'everest', sub: 'admin:', exp: 9999999999 }),
}));

const { default: Provider } = await import('./auth.provider');

const initialRedirect = '/settings/namespaces?probe=initial';

const RedirectProbe = () => (
  <AuthContext.Consumer>
    {({ authStatus, redirectRoute, setRedirectRoute }) => (
      <>
        <div data-testid="auth-status">{authStatus}</div>
        <div data-testid="redirect-route">{redirectRoute ?? ''}</div>
        <button onClick={() => setRedirectRoute(initialRedirect)} type="button">
          Set redirect
        </button>
      </>
    )}
  </AuthContext.Consumer>
);

describe('AuthProvider — proactive refresh timer', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    mockGetAccessToken.mockReturnValue(null);
    mockGetAccessTokenExpiry.mockReturnValue(null);
  });

  afterEach(() => {
    vi.useRealTimers();
    window.history.replaceState({}, '', '/');
  });

  function renderProvider(
    children: React.ReactNode = <div data-testid="child" />
  ) {
    return render(<Provider>{children}</Provider>);
  }

  it('schedules refresh at (expiry - 60s), minimum 5s', async () => {
    // Simulate bootstrapSession resolving with an access token
    mockRefreshSession.mockResolvedValue('access-token');
    mockGetAccessToken.mockReturnValue('access-token');
    // Expiry in 120 seconds → delay should be 120 - 60 = 60s
    mockGetAccessTokenExpiry.mockReturnValue(Date.now() + 120 * 1000);

    renderProvider();

    // Wait for bootstrapSession to complete and trigger loggedIn status
    await act(async () => {
      await Promise.resolve();
    });

    // The timer should NOT have fired yet at 59s
    mockRefreshSession.mockClear();
    mockRefreshSession.mockResolvedValue('new-access-token');
    mockGetAccessTokenExpiry.mockReturnValue(Date.now() + 120 * 1000);

    await act(async () => {
      vi.advanceTimersByTime(59_000);
    });
    expect(mockRefreshSession).not.toHaveBeenCalled();

    // At 60s it should fire
    await act(async () => {
      vi.advanceTimersByTime(1_000);
    });
    expect(mockRefreshSession).toHaveBeenCalledTimes(1);
  });

  it('enforces minimum 5s delay when token is about to expire', async () => {
    // Token expiring in 10s → delay should be max(10-60, 5) = 5s
    mockRefreshSession.mockResolvedValue('access-token');
    mockGetAccessToken.mockReturnValue('access-token');
    mockGetAccessTokenExpiry.mockReturnValue(Date.now() + 10 * 1000);

    renderProvider();

    await act(async () => {
      await Promise.resolve();
    });

    mockRefreshSession.mockClear();
    mockRefreshSession.mockResolvedValue('new-token');
    mockGetAccessTokenExpiry.mockReturnValue(Date.now() + 900 * 1000);

    // Should NOT fire at 4s
    await act(async () => {
      vi.advanceTimersByTime(4_000);
    });
    expect(mockRefreshSession).not.toHaveBeenCalled();

    // Should fire at 5s
    await act(async () => {
      vi.advanceTimersByTime(1_000);
    });
    expect(mockRefreshSession).toHaveBeenCalledTimes(1);
  });

  it('calls logout when proactive refresh fails', async () => {
    const currentRedirect = '/settings/general?probe=current';
    window.history.replaceState({}, '', initialRedirect);
    mockRefreshSession.mockResolvedValue('access-token');
    mockGetAccessToken.mockReturnValue('access-token');
    mockGetAccessTokenExpiry.mockReturnValue(Date.now() + 65 * 1000);

    renderProvider(<RedirectProbe />);

    await act(async () => {
      await Promise.resolve();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Set redirect' }));
    window.history.replaceState({}, '', currentRedirect);

    // Proactive refresh will fail
    mockRefreshSession.mockClear();
    mockRefreshSession.mockResolvedValue(null);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });

    expect(mockRefreshSession).toHaveBeenCalledTimes(1);
    expect(mockEnqueueSnackbar).toHaveBeenCalledWith(
      'Your session has expired. Please sign in again.',
      { variant: 'info' }
    );
    expect(screen.getByTestId('redirect-route').textContent).toBe(
      currentRedirect
    );
  });
});

describe('AuthProvider — SSO renewal', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockCommitSsoAccessToken.mockReturnValue(true);
    mockGetAccessToken.mockReturnValue(null);
    mockRefreshSession.mockResolvedValue(null);
  });

  it('waits for a pending credential rotation before revoking logout', async () => {
    let finishClear: (() => void) | undefined;
    mockClearAuthorizationSession.mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          finishClear = resolve;
        })
    );
    mockGetAccessToken.mockReturnValue('access-token');
    const { api } = await import('api/api');
    vi.mocked(api.post).mockResolvedValue({ data: {} });

    render(
      <Provider>
        <AuthContext.Consumer>
          {({ logout }) => (
            <button onClick={() => void logout()}>Log out</button>
          )}
        </AuthContext.Consumer>
      </Provider>
    );

    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Log out' })).toBeVisible()
    );
    vi.mocked(api.post).mockClear();
    fireEvent.click(screen.getByRole('button', { name: 'Log out' }));

    expect(api.post).not.toHaveBeenCalled();
    finishClear?.();
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/auth/revoke',
        {},
        {
          headers: { Authorization: 'Bearer access-token' },
        }
      )
    );
  });

  it('exchanges the IdP ID token, not the access token', async () => {
    const { api } = await import('api/api');
    const { setSsoTokenRefresher } = await import('api/session-token');
    vi.mocked(api.post).mockResolvedValue({
      data: { access_token: 'everest-jwt' },
    });
    mockUserManager.signinSilent.mockResolvedValue({
      access_token: 'idp-access-token',
      id_token: 'idp-id-token',
    });

    render(
      <Provider oidcConfig={{ authority: 'https://idp', clientId: 'everest' }}>
        <div />
      </Provider>
    );
    await act(async () => {
      await Promise.resolve();
    });

    const refresher = vi
      .mocked(setSsoTokenRefresher)
      .mock.calls.map(([fn]) => fn)
      .find((fn) => fn !== null);
    expect(refresher).toBeDefined();
    mockInvalidateSelfAccessReviews.mockClear();

    await expect(refresher?.()).resolves.toBe('everest-jwt');
    expect(api.post).toHaveBeenCalledWith(
      '/auth/token',
      expect.objectContaining({
        subject_token: 'idp-id-token',
        subject_token_type: 'urn:ietf:params:oauth:token-type:id_token',
      })
    );
    expect(mockInvalidateSelfAccessReviews).not.toHaveBeenCalled();
  });

  it('drops an SSO renewal that completes after session invalidation', async () => {
    const { api } = await import('api/api');
    const { setSsoTokenRefresher } = await import('api/session-token');
    mockCommitSsoAccessToken.mockReturnValue(false);
    vi.mocked(api.post).mockResolvedValue({
      data: { access_token: 'late-everest-jwt' },
    });
    mockUserManager.signinSilent.mockResolvedValue({
      id_token: 'idp-id-token',
    });

    render(
      <Provider oidcConfig={{ authority: 'https://idp', clientId: 'everest' }}>
        <div />
      </Provider>
    );
    const refresher = vi
      .mocked(setSsoTokenRefresher)
      .mock.calls.map(([fn]) => fn)
      .find((fn) => fn !== null);

    await act(async () => {
      await expect(refresher?.()).resolves.toBeNull();
    });
    expect(mockCommitSsoAccessToken).toHaveBeenCalledWith(
      'late-everest-jwt',
      1
    );
  });
});

describe('AuthProvider — post-login redirect cleanup', () => {
  const pendingRedirect = '/settings/namespaces?probe=sso';

  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    sessionStorage.clear();
    window.history.replaceState({}, '', '/');
    mockGetAccessToken.mockReturnValue(null);
    mockRefreshSession.mockResolvedValue(null);
  });

  afterEach(() => {
    window.history.replaceState({}, '', '/');
  });

  it('preserves the pending redirect when bootstrap finds no session', async () => {
    sessionStorage.setItem(POST_LOGIN_REDIRECT_KEY, pendingRedirect);

    render(
      <Provider oidcConfig={{ authority: 'https://idp', clientId: 'everest' }}>
        <div />
      </Provider>
    );

    await waitFor(() =>
      expect(mockUserManager.removeUser).toHaveBeenCalledOnce()
    );

    expect(sessionStorage.getItem(POST_LOGIN_REDIRECT_KEY)).toBe(
      pendingRedirect
    );
  });

  it('clears the pending redirect on explicit logout', async () => {
    render(
      <Provider oidcConfig={{ authority: 'https://idp', clientId: 'everest' }}>
        <>
          <RedirectProbe />
          <AuthContext.Consumer>
            {({ logout }) => (
              <button onClick={() => void logout()}>Log out</button>
            )}
          </AuthContext.Consumer>
        </>
      </Provider>
    );

    await waitFor(() =>
      expect(mockUserManager.removeUser).toHaveBeenCalledOnce()
    );
    fireEvent.click(screen.getByRole('button', { name: 'Set redirect' }));
    sessionStorage.setItem(POST_LOGIN_REDIRECT_KEY, pendingRedirect);

    fireEvent.click(screen.getByRole('button', { name: 'Log out' }));

    await waitFor(() =>
      expect(sessionStorage.getItem(POST_LOGIN_REDIRECT_KEY)).toBeNull()
    );
    expect(screen.getByTestId('redirect-route').textContent).toBe('');
  });
});

describe('AuthProvider — cross-tab logout redirect', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    sessionStorage.clear();
    mockGetAccessToken.mockReturnValue('access-token');
    mockGetAccessTokenExpiry.mockReturnValue(null);
    mockRefreshSession.mockResolvedValue(null);
    vi.stubGlobal('BroadcastChannel', undefined);
    window.history.replaceState({}, '', initialRedirect);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    window.history.replaceState({}, '', '/');
  });

  const dispatchCrossTabLogout = () => {
    window.dispatchEvent(
      new StorageEvent('storage', {
        key: 'everest-auth-sync',
        newValue: JSON.stringify({
          type: 'logout',
          sender: 'another-tab',
          ts: Date.now(),
        }),
      })
    );
  };

  it('refreshes the revision snapshot after cross-tab credential rotation', async () => {
    render(
      <Provider>
        <RedirectProbe />
      </Provider>
    );

    await waitFor(() =>
      expect(screen.getByTestId('auth-status').textContent).toBe('loggedIn')
    );
    await act(async () => {
      window.dispatchEvent(
        new StorageEvent('storage', {
          key: 'everestToken',
          newValue: 'rotated-token',
        })
      );
      await Promise.resolve();
    });

    expect(mockRefreshAuthorizationRevisionSnapshot).toHaveBeenCalledOnce();
  });

  it('updates the destination to the current protected URL on cross-tab logout', async () => {
    const currentRedirect = '/settings/general?probe=current';

    render(
      <Provider>
        <RedirectProbe />
      </Provider>
    );

    await waitFor(() =>
      expect(screen.getByTestId('auth-status').textContent).toBe('loggedIn')
    );
    expect(mockStartAuthorizationRevisionSync).toHaveBeenCalledOnce();
    fireEvent.click(screen.getByRole('button', { name: 'Set redirect' }));
    window.history.replaceState({}, '', currentRedirect);

    await act(async () => {
      dispatchCrossTabLogout();
      await Promise.resolve();
    });

    expect(screen.getByTestId('redirect-route').textContent).toBe(
      currentRedirect
    );
    expect(mockStopAuthorizationRevisionSync).toHaveBeenCalledOnce();
  });

  it.each(['/login', '/login-callback'])(
    'does not capture %s on cross-tab logout',
    async (loginPath) => {
      render(
        <Provider>
          <RedirectProbe />
        </Provider>
      );

      await waitFor(() =>
        expect(screen.getByTestId('auth-status').textContent).toBe('loggedIn')
      );
      fireEvent.click(screen.getByRole('button', { name: 'Set redirect' }));
      window.history.replaceState({}, '', loginPath);

      await act(async () => {
        dispatchCrossTabLogout();
        await Promise.resolve();
      });

      expect(screen.getByTestId('redirect-route').textContent).toBe(
        initialRedirect
      );
    }
  );
});

describe('AuthProvider — SSO callback page', () => {
  const ssoConfig = { authority: 'https://idp', clientId: 'everest' };

  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    sessionStorage.clear();
    mockGetAccessToken.mockReturnValue(null);
    mockRefreshSession.mockResolvedValue(null);
  });

  afterEach(() => {
    window.history.replaceState({}, '', '/');
  });

  // Regression for #4032: logging out here invalidated the authorization lifecycle
  // that onSignIn commits the exchanged token against, so SSO login always failed.
  it('leaves the session alone while the authorization response is processed', async () => {
    window.history.replaceState({}, '', '/login-callback?code=abc&state=xyz');

    render(
      <Provider oidcConfig={ssoConfig}>
        <RedirectProbe />
      </Provider>
    );

    await act(async () => {
      await Promise.resolve();
    });

    expect(mockRefreshSession).not.toHaveBeenCalled();
    expect(mockClearAuthorizationSession).not.toHaveBeenCalled();
    expect(mockUserManager.removeUser).not.toHaveBeenCalled();
    expect(screen.getByTestId('auth-status').textContent).toBe('unknown');
  });

  it('bootstraps the callback page when it carries no authorization code', async () => {
    window.history.replaceState(
      {},
      '',
      '/login-callback?error=access_denied&state=xyz'
    );

    render(
      <Provider oidcConfig={ssoConfig}>
        <RedirectProbe />
      </Provider>
    );

    await waitFor(() =>
      expect(screen.getByTestId('auth-status').textContent).toBe('loggedOut')
    );
    expect(mockRefreshSession).toHaveBeenCalledOnce();
  });

  it('bootstraps the callback page when SSO is not enabled', async () => {
    window.history.replaceState({}, '', '/login-callback?code=abc&state=xyz');

    render(
      <Provider>
        <RedirectProbe />
      </Provider>
    );

    await waitFor(() =>
      expect(screen.getByTestId('auth-status').textContent).toBe('loggedOut')
    );
    expect(mockRefreshSession).toHaveBeenCalledOnce();
  });
});

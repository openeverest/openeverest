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

import type { ReactNode } from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { POST_LOGIN_REDIRECT_KEY } from 'contexts/auth/auth.utils';
import App from './App';

const { mockUserManager, mockRefreshSession, mockApiPost } = vi.hoisted(() => ({
  mockUserManager: {
    events: {
      addAccessTokenExpiring: vi.fn(),
      removeAccessTokenExpiring: vi.fn(),
    },
    clearStaleState: vi.fn(),
    removeUser: vi.fn(),
    signinSilent: vi.fn(),
    getUser: vi.fn(),
  },
  mockRefreshSession: vi.fn().mockResolvedValue(null),
  mockApiPost: vi.fn().mockResolvedValue({
    data: { access_token: 'everest-token' },
  }),
}));

vi.mock('oidc-react', () => ({
  AuthProvider: ({
    children,
    onSignIn,
  }: {
    children: ReactNode;
    onSignIn?: (user: { id_token: string }) => Promise<void>;
  }) => (
    <>
      {children}
      <button
        onClick={() => void onSignIn?.({ id_token: 'idp-id-token' })}
        type="button"
      >
        Complete SSO callback
      </button>
    </>
  ),
  useAuth: () => ({
    signIn: vi.fn(),
    userManager: mockUserManager,
  }),
}));

vi.mock('api/api', () => ({
  api: { post: mockApiPost },
  addApiErrorInterceptor: vi.fn(),
  removeApiErrorInterceptor: vi.fn(),
  addApiAuthInterceptor: vi.fn(),
  removeApiAuthInterceptor: vi.fn(),
}));

vi.mock('api/session-token', () => ({
  setAccessToken: vi.fn(),
  commitSsoAccessToken: vi.fn(() => true),
  getAccessToken: vi.fn(() => null),
  getAuthToken: vi.fn(() => null),
  getAuthorizationLifecycleVersion: vi.fn(() => 0),
  getAuthorizationSessionGeneration: vi.fn(() => 0),
  clearAuthorizationSession: vi.fn(),
  subscribeAuthorizationSession: vi.fn(() => vi.fn()),
  getAccessTokenExpiry: vi.fn(() => null),
  clearAccessToken: vi.fn(),
  refreshSession: mockRefreshSession,
  setSsoTokenRefresher: vi.fn(),
}));

vi.mock('api/authorization-revision-sync', () => ({
  startAuthorizationRevisionSync: vi.fn(),
  stopAuthorizationRevisionSync: vi.fn(),
  refreshAuthorizationRevisionSnapshot: vi.fn(),
}));

vi.mock('utils/rbac', () => ({
  initializeAuthorizerFetchLoop: vi.fn(),
  stopAuthorizerFetchLoop: vi.fn(),
}));

vi.mock('consts', () => ({
  DEFAULT_CLUSTER_NAME: 'main',
  EVEREST_JWT_ISSUER: 'everest',
}));

vi.mock('jwt-decode', () => ({
  jwtDecode: () => ({ iss: 'everest', sub: 'admin:', exp: 9999999999 }),
}));

vi.mock('api/everestConfigs', () => ({
  getEverestConfigs: vi.fn().mockResolvedValue({
    oidcConfig: {
      clientId: 'everest-client',
      issuerURL: 'https://idp.example',
      scopes: ['openid'],
    },
  }),
}));

vi.mock('@mui/x-date-pickers/LocalizationProvider', () => ({
  LocalizationProvider: ({ children }: { children: ReactNode }) => (
    <>{children}</>
  ),
}));

vi.mock('@emotion/react', () => ({
  CacheProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

vi.mock('@percona/design', () => ({
  ThemeContextProvider: ({ children }: { children: ReactNode }) => (
    <>{children}</>
  ),
  everestThemeOptions: {},
}));

vi.mock('@percona/ui-lib', () => ({
  NotistackMuiSnackbar: () => null,
}));

vi.mock('notistack', () => ({
  SnackbarProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  enqueueSnackbar: vi.fn(),
}));

vi.mock('@tanstack/react-query', () => ({
  QueryClient: class QueryClient {
    getQueryCache = () => ({
      subscribe: vi.fn(() => vi.fn()),
      findAll: vi.fn(() => []),
    });
    invalidateQueries = vi.fn();
    removeQueries = vi.fn();
  },
  QueryClientProvider: ({ children }: { children: ReactNode }) => (
    <>{children}</>
  ),
}));

vi.mock('@tanstack/react-query-devtools', () => ({
  ReactQueryDevtools: () => null,
}));

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return { ...actual, RouterProvider: () => null };
});

vi.mock('router', () => ({ default: {} }));

vi.mock('contexts/drawer/drawer.context', () => ({
  DrawerContextProvider: ({ children }: { children: ReactNode }) => (
    <>{children}</>
  ),
}));

vi.mock('contexts/upgrade-everest/upgrade-everest.provider', () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

vi.mock('contexts/plugins', () => ({
  PluginProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

vi.mock('components/loading-page-skeleton/LoadingPageSkeleton', () => ({
  default: () => null,
}));

describe('App SSO redirect callback', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    sessionStorage.clear();
    window.history.replaceState({}, '', '/login-callback');
  });

  afterEach(() => {
    vi.restoreAllMocks();
    localStorage.clear();
    sessionStorage.clear();
    window.history.replaceState({}, '', '/');
  });

  it('consumes and navigates to the deep link preserved by no-session bootstrap', async () => {
    const pendingRedirect = '/settings/namespaces?probe=sso';
    let assignedHref: string | undefined;
    const browserLocation = new Proxy(window.location, {
      set(target, property, value) {
        if (property === 'href') {
          assignedHref = String(value);
          return true;
        }
        return Reflect.set(target, property, value, target);
      },
    });
    const locationSpy = vi
      .spyOn(window, 'location', 'get')
      .mockReturnValue(browserLocation);

    sessionStorage.setItem(POST_LOGIN_REDIRECT_KEY, pendingRedirect);

    render(<App />);

    await waitFor(() =>
      expect(mockUserManager.removeUser).toHaveBeenCalledOnce()
    );
    expect(sessionStorage.getItem(POST_LOGIN_REDIRECT_KEY)).toBe(
      pendingRedirect
    );

    fireEvent.click(
      await screen.findByRole('button', { name: 'Complete SSO callback' })
    );

    await waitFor(() => expect(assignedHref).toBe(pendingRedirect));
    expect(sessionStorage.getItem(POST_LOGIN_REDIRECT_KEY)).toBeNull();
    expect(mockApiPost).toHaveBeenCalledWith(
      '/auth/token',
      expect.objectContaining({ subject_token: 'idp-id-token' })
    );

    locationSpy.mockRestore();
  });
});

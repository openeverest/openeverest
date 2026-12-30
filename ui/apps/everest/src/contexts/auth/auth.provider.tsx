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

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AuthProvider as OidcAuthProvider,
  AuthProviderProps as OidcAuthProviderProps,
  useAuth as useOidcAuth,
} from 'oidc-react';
import { AxiosError } from 'axios';
import { jwtDecode } from 'jwt-decode';
import {
  api,
  addApiErrorInterceptor,
  removeApiErrorInterceptor,
  addApiAuthInterceptor,
  removeApiAuthInterceptor,
} from 'api/api';
import {
  getAccessToken,
  getAccessTokenExpiry,
  clearAccessToken,
  clearAuthorizationSession,
  beginAuthorizationSession,
  commitAccessToken,
  commitSsoAccessToken,
  getAuthorizationLifecycleVersion,
  isAuthorizationLifecycleCurrent,
  getAuthToken,
  refreshSession,
  renewSession,
  setSsoTokenRefresher,
  getAuthorizationSessionGeneration,
} from 'api/session-token';
import { enqueueSnackbar } from 'notistack';
import AuthContext from './auth.context';
import { EVEREST_JWT_ISSUER } from 'consts';
import {
  refreshAuthorizationRevisionSnapshot,
  startAuthorizationRevisionSync,
  stopAuthorizationRevisionSync,
} from 'api/authorization-revision-sync';
import {
  AuthMode,
  AuthProviderProps,
  ManualAuthArgs,
  UserAuthStatus,
} from './auth.context.types';
import {
  logAuthError,
  isRunningInIframe,
  exchangeSsoToken,
  withSsoRenewLock,
  isReusableToken,
  isSsoCallbackInProgress,
  POST_LOGIN_REDIRECT_KEY,
} from './auth.utils';
import type { HttpApi } from '@generated/api-types';

const LOGOUT_SYNC_CHANNEL = 'openeverest-auth-sync';
const LOGOUT_SYNC_STORAGE_KEY = 'openeverest-auth-sync';

const Provider = ({
  oidcConfig,
  children,
}: {
  oidcConfig?: OidcAuthProviderProps;
  children: React.ReactNode;
}) => {
  const authProvider = useMemo(
    () => (
      <AuthProvider
        isSsoEnabled={!!oidcConfig?.authority && !!oidcConfig?.clientId}
      >
        {children}
      </AuthProvider>
    ),
    [children, oidcConfig]
  );
  return <OidcAuthProvider {...oidcConfig}>{authProvider}</OidcAuthProvider>;
};

const AuthProvider = ({ children, isSsoEnabled }: AuthProviderProps) => {
  const [authStatus, setAuthStatus] = useState<UserAuthStatus>('unknown');
  const [redirect, setRedirect] = useState<string | null>(null);
  const logoutSyncRef = useRef<BroadcastChannel | null>(null);
  const tabIdRef = useRef(`tab-${Math.random().toString(36).slice(2)}`);

  const { signIn, userManager } = useOidcAuth();

  const login = async (mode: AuthMode, manualAuthArgs?: ManualAuthArgs) => {
    const lifecycleVersion = beginAuthorizationSession();
    setAuthStatus('loggingIn');
    if (mode === 'sso') {
      // React state does not survive the IdP round-trip; persist for onSignIn.
      if (redirect) {
        sessionStorage.setItem(POST_LOGIN_REDIRECT_KEY, redirect);
      }
      await signIn();
    } else {
      const { username, password } = manualAuthArgs!;
      try {
        const response = await api.post<
          HttpApi.components['schemas']['AuthTokenResponse']
        >('/auth/token', {
          grant_type: 'password',
          username,
          password,
          // The refresh token is delivered as an HttpOnly cookie, never
          // exposed to JS. The access token is kept in memory only.
          refresh_token_delivery: 'cookie',
        } satisfies HttpApi.components['schemas']['AuthTokenRequest']);
        if (
          !commitAccessToken(
            response.data.access_token,
            response.data.expires_in,
            lifecycleVersion
          )
        ) {
          return;
        }
        setLoggedInStatus();
      } catch (error) {
        if (error instanceof AxiosError) {
          const errorStatus = error.response?.status;
          let errorMsg = 'Something went wrong';

          if (errorStatus === 401) {
            errorMsg = 'Invalid credentials';
          } else if (errorStatus === 429) {
            errorMsg =
              "Looks like you've made too many attempts. Try again later.";
          } else if (errorStatus === 503) {
            errorMsg =
              'The server is busy logging other users in. Try again in a few seconds.';
          }
          enqueueSnackbar(errorMsg, {
            variant: 'error',
          });
        }
        setLogoutStatus();
        return;
      }
    }
  };

  const broadcastLogoutSync = useCallback(() => {
    const payload = {
      type: 'logout',
      sender: tabIdRef.current,
      ts: Date.now(),
    };

    if (logoutSyncRef.current) {
      logoutSyncRef.current.postMessage(payload);
      return;
    }

    // Fallback for environments without BroadcastChannel support.
    localStorage.setItem(LOGOUT_SYNC_STORAGE_KEY, JSON.stringify(payload));
  }, []);

  const logout = async () => {
    const credential = getAuthToken();
    const localLogout = setLogoutStatus(true);
    broadcastLogoutSync();
    try {
      // Revokes the refresh token (carried by the HttpOnly cookie) and
      // blocklists the current access JWT.
      await localLogout;
    } catch (error) {
      logAuthError('local session cleanup failed', error);
    }
    try {
      await api.post(
        '/auth/revoke',
        {},
        {
          headers: credential
            ? { Authorization: `Bearer ${credential}` }
            : undefined,
        }
      );
    } catch {
      // Best-effort: local session state is cleared regardless.
    }
  };

  const setRedirectRoute = (route: string) => {
    setRedirect(route);
  };

  const setLoggedInStatus = () => {
    setAuthStatus('loggedIn');
    addApiErrorInterceptor();
    addApiAuthInterceptor();
    startAuthorizationRevisionSync();
  };

  // clearRedirect defaults to false so session bootstrap / expiry / failed login
  // keep a deep-link saved by ProtectedRoute for post-login navigation.
  const setLogoutStatus = useCallback(
    async (clearRedirect = false) => {
      setAuthStatus('loggedOut');
      const pendingRefreshes = clearAuthorizationSession();
      const pendingRedirect = sessionStorage.getItem(POST_LOGIN_REDIRECT_KEY);
      sessionStorage.clear();
      if (!clearRedirect && pendingRedirect !== null) {
        sessionStorage.setItem(POST_LOGIN_REDIRECT_KEY, pendingRedirect);
      }
      if (clearRedirect) {
        setRedirect(null);
      } else if (!window.location.pathname.startsWith('/login')) {
        setRedirect(window.location.pathname + window.location.search);
      }
      removeApiErrorInterceptor();
      removeApiAuthInterceptor();
      stopAuthorizationRevisionSync();
      await pendingRefreshes;
      if (isSsoEnabled) {
        await userManager.clearStaleState();
        await userManager.removeUser();
      }
    },
    [isSsoEnabled, userManager]
  );

  // Renews the Everest JWT from a still-valid IdP session, returning the new token
  // or null if renewal is no longer possible. Also used by the 401 handler (see api.ts).
  const refreshEverestToken = useCallback(async (): Promise<string | null> => {
    const lifecycleVersion = getAuthorizationLifecycleVersion();
    const tokenBeforeLock = localStorage.getItem('openeverestToken');
    return withSsoRenewLock(async () => {
      if (!isAuthorizationLifecycleCurrent(lifecycleVersion)) {
        return null;
      }
      // Another tab may have renewed while this one waited for the lock.
      const currentToken = localStorage.getItem('openeverestToken');
      if (currentToken !== tokenBeforeLock && isReusableToken(currentToken)) {
        return currentToken;
      }
      try {
        const newLoggedUser = await userManager.signinSilent();
        if (newLoggedUser?.id_token) {
          const openeverestToken = await exchangeSsoToken(
            newLoggedUser.id_token
          );
          return commitSsoAccessToken(openeverestToken, lifecycleVersion)
            ? openeverestToken
            : null;
        }
        return null;
      } catch (error) {
        logAuthError('silent token renewal failed', error);
        return null;
      }
    });
  }, [userManager]);

  const silentlyRenewToken = useCallback(async () => {
    const lifecycleVersion = getAuthorizationLifecycleVersion();
    const openeverestToken = await renewSession();
    if (
      !openeverestToken &&
      isAuthorizationLifecycleCurrent(lifecycleVersion)
    ) {
      await setLogoutStatus();
    }
    return openeverestToken;
  }, [setLogoutStatus]);

  useEffect(() => {
    if (typeof BroadcastChannel !== 'undefined') {
      logoutSyncRef.current = new BroadcastChannel(LOGOUT_SYNC_CHANNEL);
    }

    const handleSyncLogout = async () => {
      await setLogoutStatus();
    };

    const handleChannelMessage = async (event: MessageEvent) => {
      if (event.data?.type !== 'logout') {
        return;
      }

      if (event.data.sender === tabIdRef.current) {
        return;
      }

      await handleSyncLogout();
    };

    const handleStorageEvent = async (event: StorageEvent) => {
      if (event.key === 'openeverestToken') {
        getAuthorizationSessionGeneration();
        refreshAuthorizationRevisionSnapshot();
        return;
      }
      if (event.key !== LOGOUT_SYNC_STORAGE_KEY || !event.newValue) {
        return;
      }

      try {
        const payload = JSON.parse(event.newValue);
        if (payload?.type === 'logout' && payload.sender !== tabIdRef.current) {
          localStorage.removeItem(LOGOUT_SYNC_STORAGE_KEY);
          await handleSyncLogout();
        }
      } catch {
        // Ignore malformed sync payloads.
      }
    };

    logoutSyncRef.current?.addEventListener('message', handleChannelMessage);
    window.addEventListener('storage', handleStorageEvent);

    return () => {
      logoutSyncRef.current?.removeEventListener(
        'message',
        handleChannelMessage
      );
      window.removeEventListener('storage', handleStorageEvent);
      logoutSyncRef.current?.close();
      logoutSyncRef.current = null;
    };
  }, [setLogoutStatus]);

  useEffect(() => {
    if (!isSsoEnabled) {
      return;
    }

    // The token exchange has a single owner per path — onSignIn (login, see App.tsx) and
    // silentlyRenewToken (renew). addUserLoaded must NOT exchange too, or every login/renew
    // hits the rate-limited exchange endpoint twice and the two calls race.
    const handleTokenExpiring = () => {
      silentlyRenewToken();
    };

    userManager.events.addAccessTokenExpiring(handleTokenExpiring);

    // signinSilentCallback() must only run inside the hidden silent-renew
    // iframe. In the main window it races with oidc-react's own
    // signinCallback() (fired on the /login-callback redirect) for the same
    // stored auth state, which makes one of the two calls fail with
    // "No matching state found in storage" and leaves the user on a blank
    // page after an SSO redirect.
    if (isRunningInIframe()) {
      userManager.signinSilentCallback().catch((error) => {
        logAuthError('silent renew callback failed', error);
      });
    }

    return () => {
      userManager.events.removeAccessTokenExpiring(handleTokenExpiring);
    };
  }, [isSsoEnabled, silentlyRenewToken, userManager]);

  useEffect(() => {
    if (!isSsoEnabled) {
      return;
    }
    // Let the 401 handler renew the short-lived Everest JWT instead of logging out.
    setSsoTokenRefresher(refreshEverestToken);
    return () => setSsoTokenRefresher(null);
  }, [isSsoEnabled, refreshEverestToken]);

  useEffect(() => {
    if (isRunningInIframe()) {
      // This is running in the iframe, so we are renewing the token silently
      return;
    }

    if (
      authStatus === 'loggedIn' ||
      authStatus === 'loggingIn' ||
      authStatus === 'loggedOut'
    ) {
      return;
    }

    // SSO sessions keep the Everest JWT from the token exchange in localStorage.
    const oidcAuthRoutine = async (token: string) => {
      try {
        // The Everest SSO JWT is short-lived and expires independently of the IdP
        // session, so renew it from the IdP session before giving up.
        if (!isReusableToken(token)) {
          const renewedToken = await silentlyRenewToken();
          if (renewedToken) {
            setLoggedInStatus();
          }
          return;
        }

        const user = await userManager.getUser();

        if (!user) {
          setLogoutStatus();
        } else {
          setLoggedInStatus();
        }
      } catch (error) {
        logout();
      }
    };

    const bootstrapSession = async () => {
      // The SSO callback page belongs to onSignIn (App.tsx), which exchanges the ID token and
      // then leaves the page. Bootstrapping here would find no session yet and log out,
      // invalidating the authorization lifecycle that onSignIn commits the new token against.
      if (isSsoEnabled && (await isSsoCallbackInProgress(userManager))) {
        return;
      }

      // Try to restore an internal session: the in-memory access token is
      // lost on reload, but the HttpOnly refresh token cookie (if present)
      // can be exchanged for a fresh token pair.
      const accessToken = getAccessToken() || (await refreshSession());
      if (accessToken) {
        try {
          const decoded = jwtDecode(accessToken);
          if (decoded.iss === EVEREST_JWT_ISSUER) {
            setLoggedInStatus();
            return;
          }
        } catch {
          clearAccessToken();
        }
      }

      const savedToken = localStorage.getItem('openeverestToken');

      if (!savedToken) {
        setLogoutStatus();
        return;
      }

      oidcAuthRoutine(savedToken);
    };

    bootstrapSession();
  }, [authStatus, isSsoEnabled, silentlyRenewToken, userManager]);

  // Proactively rotates internal sessions shortly before the access token
  // expires, so requests rarely hit a 401.
  useEffect(() => {
    if (authStatus !== 'loggedIn' || !getAccessToken()) {
      return;
    }

    let timer: ReturnType<typeof setTimeout>;
    const schedule = () => {
      const expiry = getAccessTokenExpiry();
      if (!expiry) {
        return;
      }
      const delay = Math.max(expiry - Date.now() - 60 * 1000, 5 * 1000);
      timer = setTimeout(async () => {
        const lifecycleVersion = getAuthorizationLifecycleVersion();
        const token = await refreshSession();
        if (token) {
          schedule();
        } else if (isAuthorizationLifecycleCurrent(lifecycleVersion)) {
          enqueueSnackbar('Your session has expired. Please sign in again.', {
            variant: 'info',
          });
          await setLogoutStatus();
        }
      }, delay);
    };
    schedule();

    return () => clearTimeout(timer);
  }, [authStatus, setLogoutStatus]);

  return (
    <AuthContext.Provider
      value={{
        login,
        logout,
        authStatus,
        redirectRoute: redirect,
        setRedirectRoute,
        isSsoEnabled,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
};

export default Provider;

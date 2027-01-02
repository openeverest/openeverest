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

// Session token management for internal (username/password) logins.
//
// The short-lived access JWT is kept in memory only (never persisted), limiting
// exposure to XSS. The long-lived refresh token is carried by an HttpOnly cookie
// set by the API server (never accessible to JS). On page reload the access
// token is recovered with a silent refresh against /v1/auth/token.
//
// OIDC (SSO) sessions keep the Everest JWT obtained from the token-exchange
// grant in the 'openeverestToken' localStorage entry. No refresh token is issued for
// them; they are renewed through the IdP session (see setSsoTokenRefresher).

import axios from 'axios';
import { jwtDecode } from 'jwt-decode';
import type { HttpApi } from '@generated/api-types';

type AuthTokenRequest = HttpApi.components['schemas']['AuthTokenRequest'];
type AuthTokenResponse = HttpApi.components['schemas']['AuthTokenResponse'];

// Bare client without interceptors to avoid recursion from the api module's
// 401-handling interceptor.
const authClient = axios.create({ baseURL: '/v1/', withCredentials: true });

let accessToken: string | null = null;
let accessTokenExpiry: number | null = null; // epoch ms
let authorizationLifecycleVersion = 0;
let authorizationSessionActive = true;
let authorizationSessionGeneration = 0;
let authorizationIdentityKey: string | null = null;
const authorizationSessionSubscribers = new Set<(generation: number) => void>();
const authorizationCredentialSubscribers = new Set<() => void>();

interface AuthorizationTokenClaims {
  iss?: string;
  oidc_issuer?: string;
  sub?: string;
  groups?: unknown;
}

const identityKeyFromToken = (token: string | null): string | null => {
  if (!token) {
    return null;
  }
  try {
    const claims = jwtDecode<AuthorizationTokenClaims>(token);
    if (!claims.sub) {
      return null;
    }
    const issuer = claims.oidc_issuer ?? claims.iss ?? '';
    const groups = Array.isArray(claims.groups)
      ? [
          ...new Set(
            claims.groups.filter(
              (group): group is string => typeof group === 'string'
            )
          ),
        ].sort()
      : [];
    return JSON.stringify({
      issuer,
      subject: claims.sub,
      groups,
    });
  } catch {
    return null;
  }
};

const syncAuthorizationIdentity = () => {
  const nextIdentityKey = identityKeyFromToken(getAuthToken());
  if (authorizationIdentityKey !== nextIdentityKey) {
    authorizationIdentityKey = nextIdentityKey;
    authorizationSessionGeneration++;
    authorizationSessionSubscribers.forEach((subscriber) =>
      subscriber(authorizationSessionGeneration)
    );
  }
};

const setAccessToken = (token: string, expiresInSeconds: number) => {
  accessToken = token;
  accessTokenExpiry = Date.now() + expiresInSeconds * 1000;
  authorizationSessionActive = true;
  syncAuthorizationIdentity();
  authorizationCredentialSubscribers.forEach((subscriber) => subscriber());
};

export const getAuthorizationLifecycleVersion = () =>
  authorizationLifecycleVersion;

export const isAuthorizationLifecycleCurrent = (version: number) =>
  authorizationSessionActive && version === authorizationLifecycleVersion;

export const commitAccessToken = (
  token: string,
  expiresInSeconds: number,
  lifecycleVersion: number
) => {
  if (!isAuthorizationLifecycleCurrent(lifecycleVersion)) {
    return false;
  }
  setAccessToken(token, expiresInSeconds);
  return true;
};

export const beginAuthorizationSession = () => {
  authorizationLifecycleVersion++;
  authorizationSessionActive = true;
  return authorizationLifecycleVersion;
};

export const getAccessToken = () => accessToken;

export const getAccessTokenExpiry = () => accessTokenExpiry;

export const clearAccessToken = () => {
  accessToken = null;
  accessTokenExpiry = null;
  syncAuthorizationIdentity();
};

// Returns the credential for API requests: the in-memory access token for
// internal sessions, falling back to localStorage for OIDC sessions.
// TODO: Remove localStorage fallback once OIDC is migrated to the same
// cookie-based token mechanism (requires backend support).
export const getAuthToken = () =>
  accessToken || localStorage.getItem('openeverestToken');

export const getAuthorizationSessionGeneration = (): number => {
  syncAuthorizationIdentity();
  return authorizationSessionGeneration;
};

// Side-effect free, for render: getAuthorizationSessionGeneration also notices
// a token another tab changed, and notifies subscribers when it did.
export const readAuthorizationSessionGeneration = (): number =>
  authorizationSessionGeneration;

const setSsoAccessToken = (token: string) => {
  localStorage.setItem('openeverestToken', token);
  authorizationSessionActive = true;
  syncAuthorizationIdentity();
  authorizationCredentialSubscribers.forEach((subscriber) => subscriber());
};

export const commitSsoAccessToken = (
  token: string,
  lifecycleVersion: number
) => {
  if (!isAuthorizationLifecycleCurrent(lifecycleVersion)) {
    return false;
  }
  setSsoAccessToken(token);
  return true;
};

let refreshPromise: Promise<string | null> | null = null;
let refreshController: AbortController | null = null;
let ssoRefreshPromise: Promise<string | null> | null = null;

export const clearAuthorizationSession = async () => {
  const pendingRefresh = refreshPromise;
  authorizationLifecycleVersion++;
  authorizationSessionActive = false;
  refreshController?.abort();
  refreshController = null;
  refreshPromise = null;
  ssoRefreshPromise = null;
  localStorage.removeItem('openeverestToken');
  clearAccessToken();
  await pendingRefresh;
};

export const subscribeAuthorizationSession = (
  subscriber: (generation: number) => void
) => {
  authorizationSessionSubscribers.add(subscriber);
  return () => authorizationSessionSubscribers.delete(subscriber);
};

export const subscribeAuthorizationCredential = (subscriber: () => void) => {
  authorizationCredentialSubscribers.add(subscriber);
  return () => authorizationCredentialSubscribers.delete(subscriber);
};

// Exchanges the refresh token cookie for a new token pair (single-flight: all
// concurrent callers share one request). The refresh token is rotated by the
// server. Returns the new access token, or null if the session cannot be
// refreshed.
export const refreshSession = (): Promise<string | null> => {
  if (!authorizationSessionActive) {
    return Promise.resolve(null);
  }
  if (!refreshPromise) {
    const lifecycleVersion = authorizationLifecycleVersion;
    const controller = new AbortController();
    refreshController = controller;
    const payload: AuthTokenRequest = {
      grant_type: 'refresh_token',
      refresh_token_delivery: 'cookie',
    };
    const request = authClient
      .post<AuthTokenResponse>('/auth/token', payload, {
        signal: controller.signal,
      })
      .then(({ data }) => {
        if (
          commitAccessToken(
            data.access_token,
            data.expires_in,
            lifecycleVersion
          )
        ) {
          return data.access_token;
        }
        return null;
      })
      .catch(() => {
        if (isAuthorizationLifecycleCurrent(lifecycleVersion)) {
          clearAccessToken();
        }
        return null;
      });
    const trackedRequest = request.finally(() => {
      if (refreshPromise === trackedRequest) {
        refreshPromise = null;
        refreshController = null;
      }
    });
    refreshPromise = trackedRequest;
  }
  return refreshPromise;
};

// Returns a fresh Everest token, or null if the session can no longer be renewed.
type TokenRefresher = () => Promise<string | null>;

let ssoTokenRefresher: TokenRefresher | null = null;

// Registered by the auth provider when SSO is enabled, so that SSO sessions
// renew their short-lived Everest JWT through the IdP instead of logging out.
export const setSsoTokenRefresher = (fn: TokenRefresher | null) => {
  ssoTokenRefresher = fn;
};

// Renews whichever session is active after the API rejected `rejectedToken`:
// internal sessions through the refresh token cookie, SSO sessions through the
// registered IdP renewal (single-flight).
export const renewSession = (
  rejectedToken?: string
): Promise<string | null> => {
  if (!authorizationSessionActive) {
    return Promise.resolve(null);
  }
  const currentToken = getAuthToken();
  if (rejectedToken && !currentToken) {
    return Promise.resolve(null);
  }
  if (rejectedToken && currentToken && currentToken !== rejectedToken) {
    const currentIdentity = identityKeyFromToken(currentToken);
    return currentIdentity !== null &&
      currentIdentity === identityKeyFromToken(rejectedToken)
      ? Promise.resolve(currentToken)
      : Promise.resolve(null);
  }
  if (accessToken || !ssoTokenRefresher) {
    return refreshSession();
  }
  if (!ssoRefreshPromise) {
    const lifecycleVersion = authorizationLifecycleVersion;
    const request = ssoTokenRefresher();
    const trackedRequest = request
      .then((token) =>
        token && isAuthorizationLifecycleCurrent(lifecycleVersion)
          ? token
          : null
      )
      .finally(() => {
        if (ssoRefreshPromise === trackedRequest) {
          ssoRefreshPromise = null;
        }
      });
    ssoRefreshPromise = trackedRequest;
  }
  return ssoRefreshPromise;
};

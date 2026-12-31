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

const mockPost = vi.fn();

vi.mock('axios', () => ({
  default: {
    create: () => ({ post: mockPost }),
  },
}));

// Import after mocking so that the module picks up our mocked axios.create
const {
  refreshSession,
  renewSession,
  beginAuthorizationSession,
  getAuthorizationLifecycleVersion,
  commitAccessToken,
  commitSsoAccessToken,
  setSsoTokenRefresher,
  getAccessToken,
  clearAccessToken,
  clearAuthorizationSession,
  getAuthorizationSessionGeneration,
  subscribeAuthorizationSession,
  subscribeAuthorizationCredential,
} = await import('./session-token');

const jwt = (claims: Record<string, unknown>) =>
  `${btoa(JSON.stringify({ alg: 'none' }))}.${btoa(
    JSON.stringify(claims)
  )}.signature`;

const setAccessToken = (token: string, expiresInSeconds: number) => {
  commitAccessToken(
    token,
    expiresInSeconds,
    getAuthorizationLifecycleVersion()
  );
};

const setSsoAccessToken = (token: string) => {
  commitSsoAccessToken(token, getAuthorizationLifecycleVersion());
};

describe('session-token', () => {
  beforeEach(async () => {
    mockPost.mockReset();
    await clearAuthorizationSession();
    beginAuthorizationSession();
    setSsoTokenRefresher(null);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe('authorization session generation', () => {
    it('notifies on identity changes but not credential-only rotation', () => {
      const listener = vi.fn();
      const unsubscribe = subscribeAuthorizationSession(listener);
      setAccessToken(
        jwt({ iss: 'openeverest', sub: 'alice:login', exp: 100, jti: 'a' }),
        900
      );
      const first = getAuthorizationSessionGeneration();
      listener.mockClear();

      setAccessToken(
        jwt({ iss: 'openeverest', sub: 'alice:login', exp: 200, jti: 'b' }),
        900
      );
      expect(listener).not.toHaveBeenCalled();
      expect(getAuthorizationSessionGeneration()).toBe(first);

      clearAccessToken();
      expect(listener).toHaveBeenLastCalledWith(first + 1);
      unsubscribe();
    });

    it('stays stable when only credential claims rotate', () => {
      const credentialListener = vi.fn();
      const unsubscribe = subscribeAuthorizationCredential(credentialListener);
      setAccessToken(
        jwt({ iss: 'openeverest', sub: 'alice:login', exp: 100, jti: 'a' }),
        900
      );
      const first = getAuthorizationSessionGeneration();

      setAccessToken(
        jwt({ iss: 'openeverest', sub: 'alice:login', exp: 200, jti: 'b' }),
        900
      );

      expect(getAuthorizationSessionGeneration()).toBe(first);
      expect(credentialListener).toHaveBeenCalledTimes(2);
      unsubscribe();
    });

    it('normalizes SSO groups while detecting effective identity changes', () => {
      setAccessToken(
        jwt({
          iss: 'openeverest',
          oidc_issuer: 'https://idp.example.com',
          sub: 'alice',
          groups: ['operators', 'auditors', 'operators'],
        }),
        900
      );
      const first = getAuthorizationSessionGeneration();

      setAccessToken(
        jwt({
          iss: 'openeverest',
          oidc_issuer: 'https://idp.example.com',
          sub: 'alice',
          groups: ['auditors', 'operators'],
        }),
        900
      );
      expect(getAuthorizationSessionGeneration()).toBe(first);

      setAccessToken(
        jwt({
          iss: 'openeverest',
          oidc_issuer: 'https://idp.example.com',
          sub: 'alice',
          groups: ['operators', 'admins'],
        }),
        900
      );
      expect(getAuthorizationSessionGeneration()).not.toBe(first);
    });

    it('changes generation for an explicit same-subject logout and login', () => {
      const token = jwt({ iss: 'openeverest', sub: 'alice:login' });
      setAccessToken(token, 900);
      const first = getAuthorizationSessionGeneration();

      clearAccessToken();
      setAccessToken(token, 900);

      expect(getAuthorizationSessionGeneration()).not.toBe(first);
    });

    it('keeps generation stable when an SSO credential rotates', () => {
      setSsoAccessToken(
        jwt({
          iss: 'openeverest',
          oidc_issuer: 'https://idp.example.com',
          sub: 'alice',
          groups: ['operators'],
          exp: 100,
          jti: 'a',
        })
      );
      const first = getAuthorizationSessionGeneration();

      setSsoAccessToken(
        jwt({
          iss: 'openeverest',
          oidc_issuer: 'https://idp.example.com',
          sub: 'alice',
          groups: ['operators'],
          exp: 200,
          jti: 'b',
        })
      );

      expect(getAuthorizationSessionGeneration()).toBe(first);
    });

    it('changes generation after an explicit SSO logout and login', () => {
      const token = jwt({
        iss: 'openeverest',
        oidc_issuer: 'https://idp.example.com',
        sub: 'alice',
        groups: ['operators'],
      });
      setSsoAccessToken(token);
      const first = getAuthorizationSessionGeneration();

      clearAuthorizationSession();
      setSsoAccessToken(token);

      expect(getAuthorizationSessionGeneration()).not.toBe(first);
    });

    it('detects an SSO identity change written through the session boundary', () => {
      setSsoAccessToken(
        jwt({
          iss: 'openeverest',
          oidc_issuer: 'https://idp.example.com',
          sub: 'alice',
          groups: ['operators'],
        })
      );
      const first = getAuthorizationSessionGeneration();

      setSsoAccessToken(
        jwt({
          iss: 'openeverest',
          oidc_issuer: 'https://idp.example.com',
          sub: 'alice',
          groups: ['operators', 'admins'],
        })
      );

      expect(getAuthorizationSessionGeneration()).not.toBe(first);
    });
  });

  describe('refreshSession — single-flight', () => {
    it('aborts and drains an internal refresh when the session ends', async () => {
      let signal: AbortSignal | undefined;
      mockPost.mockImplementationOnce(
        (_url: string, _body: unknown, config: { signal?: AbortSignal }) =>
          new Promise((_resolve, reject) => {
            signal = config.signal;
            signal?.addEventListener('abort', () => {
              reject(new DOMException('Aborted', 'AbortError'));
            });
          })
      );

      const refresh = refreshSession();
      await clearAuthorizationSession();

      expect(signal?.aborted).toBe(true);
      await expect(refresh).resolves.toBeNull();
    });

    it('does not commit a refresh completed after the session ended', async () => {
      let finishRefresh: ((value: unknown) => void) | undefined;
      mockPost.mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishRefresh = resolve;
          })
      );

      const refresh = refreshSession();
      const endedSession = clearAuthorizationSession();
      finishRefresh?.({
        data: {
          access_token: 'stale-token',
          token_type: 'Bearer',
          expires_in: 900,
        },
      });
      await endedSession;

      await expect(refresh).resolves.toBeNull();
      expect(getAccessToken()).toBeNull();
    });

    it('does not let an old refresh failure clear a newer login', async () => {
      let failRefresh: ((error: Error) => void) | undefined;
      mockPost.mockImplementationOnce(
        () =>
          new Promise((_resolve, reject) => {
            failRefresh = reject;
          })
      );

      const refresh = refreshSession();
      const endedSession = clearAuthorizationSession();
      beginAuthorizationSession();
      setAccessToken('new-session-token', 900);
      failRefresh?.(new Error('old refresh failed'));
      await endedSession;

      await expect(refresh).resolves.toBeNull();
      expect(getAccessToken()).toBe('new-session-token');
    });

    it('deduplicates concurrent calls into a single network request', async () => {
      mockPost.mockResolvedValueOnce({
        data: {
          access_token: 'new-token',
          token_type: 'Bearer',
          expires_in: 900,
        },
      });

      // Fire 5 concurrent refreshes
      const results = await Promise.all([
        refreshSession(),
        refreshSession(),
        refreshSession(),
        refreshSession(),
        refreshSession(),
      ]);

      // All should resolve to the same token
      results.forEach((token) => {
        expect(token).toBe('new-token');
      });

      // Only 1 actual network request was made
      expect(mockPost).toHaveBeenCalledTimes(1);
    });

    it('stores the new access token after successful refresh', async () => {
      mockPost.mockResolvedValueOnce({
        data: {
          access_token: 'refreshed-token',
          token_type: 'Bearer',
          expires_in: 900,
        },
      });

      await refreshSession();

      expect(getAccessToken()).toBe('refreshed-token');
    });

    it('returns null and clears token on refresh failure', async () => {
      setAccessToken('old-token', 900);
      mockPost.mockRejectedValueOnce(new Error('401'));

      const result = await refreshSession();

      expect(result).toBeNull();
      expect(getAccessToken()).toBeNull();
    });

    it('allows a new request after the previous one completes', async () => {
      mockPost
        .mockResolvedValueOnce({
          data: {
            access_token: 'first',
            token_type: 'Bearer',
            expires_in: 900,
          },
        })
        .mockResolvedValueOnce({
          data: {
            access_token: 'second',
            token_type: 'Bearer',
            expires_in: 900,
          },
        });

      const first = await refreshSession();
      expect(first).toBe('first');

      const second = await refreshSession();
      expect(second).toBe('second');

      expect(mockPost).toHaveBeenCalledTimes(2);
    });
  });

  describe('renewSession', () => {
    it('refreshes internal sessions through the refresh token cookie', async () => {
      const ssoRefresher = vi.fn();
      setSsoTokenRefresher(ssoRefresher);
      setAccessToken('internal-token', 900);
      mockPost.mockResolvedValueOnce({
        data: {
          access_token: 'rotated',
          token_type: 'Bearer',
          expires_in: 900,
        },
      });

      await expect(renewSession('internal-token')).resolves.toBe('rotated');
      expect(ssoRefresher).not.toHaveBeenCalled();
    });

    it('renews SSO sessions through the IdP, once for concurrent callers', async () => {
      localStorage.setItem('openeverestToken', 'expired-sso-token');
      const ssoRefresher = vi.fn().mockResolvedValue('renewed-sso-token');
      setSsoTokenRefresher(ssoRefresher);

      const results = await Promise.all([
        renewSession('expired-sso-token'),
        renewSession('expired-sso-token'),
      ]);

      expect(results).toEqual(['renewed-sso-token', 'renewed-sso-token']);
      expect(ssoRefresher).toHaveBeenCalledTimes(1);
      expect(mockPost).not.toHaveBeenCalled();
    });

    it('reuses an SSO token that already replaced the rejected one', async () => {
      const oldToken = jwt({
        iss: 'openeverest',
        oidc_issuer: 'https://idp.example.com',
        sub: 'alice',
        groups: ['operators'],
      });
      const newToken = jwt({
        iss: 'openeverest',
        oidc_issuer: 'https://idp.example.com',
        sub: 'alice',
        groups: ['operators'],
        jti: 'rotated',
      });
      localStorage.setItem('openeverestToken', newToken);
      const ssoRefresher = vi.fn();
      setSsoTokenRefresher(ssoRefresher);

      await expect(renewSession(oldToken)).resolves.toBe(newToken);
      expect(ssoRefresher).not.toHaveBeenCalled();
    });

    it('does not reuse a token from a different authorization identity', async () => {
      const oldToken = jwt({
        iss: 'openeverest',
        oidc_issuer: 'https://idp.example.com',
        sub: 'alice',
        groups: ['operators'],
      });
      const newToken = jwt({
        iss: 'openeverest',
        oidc_issuer: 'https://idp.example.com',
        sub: 'bob',
        groups: ['operators'],
      });
      localStorage.setItem('openeverestToken', newToken);
      const ssoRefresher = vi.fn();
      setSsoTokenRefresher(ssoRefresher);

      await expect(renewSession(oldToken)).resolves.toBeNull();
      expect(ssoRefresher).not.toHaveBeenCalled();
    });

    it('rejects an SSO token committed after session invalidation', () => {
      const lifecycleVersion = getAuthorizationLifecycleVersion();

      void clearAuthorizationSession();

      expect(commitSsoAccessToken('late-token', lifecycleVersion)).toBe(false);
      expect(localStorage.getItem('openeverestToken')).toBeNull();
    });
  });
});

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
import { api, addApiErrorInterceptor, removeApiErrorInterceptor } from './api';

// Mock session-token module
vi.mock('./session-token', () => ({
  getAuthToken: vi.fn(() => 'valid-token'),
  getAuthorizationLifecycleVersion: vi.fn(() => 1),
  isAuthorizationLifecycleCurrent: vi.fn(() => true),
  renewSession: vi.fn(),
}));

// Mock notistack
vi.mock('notistack', () => ({
  enqueueSnackbar: vi.fn(),
}));

const mockInvalidateAuthorizationReviews = vi.fn();
const mockUpdateAuthorizationReviewRevision = vi.fn();
vi.mock('./authorization-revision-source', () => ({
  invalidateAuthorizationReviews: () => mockInvalidateAuthorizationReviews(),
}));
vi.mock('./authorization-revision-sync', () => ({
  observeAuthorizationRevisionHeader: (revision: string) =>
    mockUpdateAuthorizationReviewRevision(revision),
}));

import { renewSession } from './session-token';
import { isAuthorizationLifecycleCurrent } from './session-token';
import { enqueueSnackbar } from 'notistack';

type AdapterConfig = {
  url?: string;
  headers?: Record<string, string>;
  retriedAfterRefresh?: boolean;
  authorizationLifecycleVersion?: number;
};

const buildAxiosError = (
  config: AdapterConfig,
  status: number,
  message: string,
  headers: Record<string, string> = {}
) => ({
  isAxiosError: true,
  config,
  response: {
    status,
    data: { message },
    headers,
    config,
  },
  toJSON: () => ({}),
});

const adapterMock = vi.fn();
const originalAdapter = api.defaults.adapter;

describe('api interceptor', () => {
  beforeEach(() => {
    adapterMock.mockReset();
    api.defaults.adapter = adapterMock as never;
    vi.clearAllMocks();
    vi.mocked(isAuthorizationLifecycleCurrent).mockReturnValue(true);
    addApiErrorInterceptor();
  });

  afterEach(() => {
    removeApiErrorInterceptor();
    api.defaults.adapter = originalAdapter;
  });

  describe('skip retry for /auth/ URLs', () => {
    it('does NOT attempt refresh when /auth/token returns 401', async () => {
      adapterMock.mockImplementation((config: AdapterConfig) =>
        Promise.reject(buildAxiosError(config, 401, 'invalid'))
      );

      await expect(
        api.post('/auth/token', { grant_type: 'refresh_token' })
      ).rejects.toMatchObject({
        response: { status: 401 },
      });

      expect(renewSession).not.toHaveBeenCalled();
    });

    it('does NOT attempt refresh when /auth/revoke returns 401', async () => {
      adapterMock.mockImplementation((config: AdapterConfig) =>
        Promise.reject(buildAxiosError(config, 401, 'unauthorized'))
      );

      await expect(api.post('/auth/revoke', {})).rejects.toMatchObject({
        response: { status: 401 },
      });

      expect(renewSession).not.toHaveBeenCalled();
    });
  });

  describe('retry for non-auth 401s', () => {
    it('does not renew or retry a response from a previous session', async () => {
      vi.mocked(isAuthorizationLifecycleCurrent).mockReturnValue(false);
      adapterMock.mockImplementation((config: AdapterConfig) =>
        Promise.reject(
          buildAxiosError(
            { ...config, authorizationLifecycleVersion: 1 },
            401,
            'invalid or expired jwt'
          )
        )
      );

      await api.get('/data').catch(() => {});

      expect(renewSession).not.toHaveBeenCalled();
      expect(adapterMock).toHaveBeenCalledTimes(1);
    });

    it('attempts refresh and retries original request on 401', async () => {
      vi.mocked(renewSession).mockResolvedValueOnce('new-token');

      // First call returns 401, retry (with refreshed token) returns 200.
      let calls = 0;
      adapterMock.mockImplementation((config: AdapterConfig) => {
        calls += 1;
        if (calls === 1) {
          return Promise.reject(
            buildAxiosError(config, 401, 'invalid or expired jwt')
          );
        }
        return Promise.resolve({
          data: { version: '1.0.0' },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        });
      });

      const response = await api.get('/version');

      expect(renewSession).toHaveBeenCalledTimes(1);
      expect(response.data).toEqual({ version: '1.0.0' });
    });

    it('redirects to /logout when refresh fails', async () => {
      vi.mocked(renewSession).mockResolvedValueOnce(null);
      adapterMock.mockImplementation((config: AdapterConfig) =>
        Promise.reject(buildAxiosError(config, 401, 'invalid or expired jwt'))
      );

      // Mock location.href
      const locationSpy = vi
        .spyOn(window, 'location', 'get')
        .mockReturnValue({ ...window.location, href: '' } as Location);

      await api.get('/version').catch(() => {});

      expect(renewSession).toHaveBeenCalledTimes(1);
      expect(enqueueSnackbar).toHaveBeenCalledWith(
        'Your session has expired. Please sign in again.',
        { variant: 'info' }
      );

      locationSpy.mockRestore();
    });

    it('does NOT retry more than once (prevents infinite loops)', async () => {
      vi.mocked(renewSession).mockResolvedValue('still-bad-token');

      // Both original and retried requests return 401.
      adapterMock.mockImplementation((config: AdapterConfig) =>
        Promise.reject(buildAxiosError(config, 401, 'invalid or expired jwt'))
      );

      const locationSpy = vi
        .spyOn(window, 'location', 'get')
        .mockReturnValue({ ...window.location, href: '' } as Location);

      await api.get('/data').catch(() => {});

      // renewSession called only once (first 401), not on the retry's 401
      expect(renewSession).toHaveBeenCalledTimes(1);

      locationSpy.mockRestore();
    });
  });

  it('invalidates access-review cache after a real request is forbidden', async () => {
    adapterMock.mockImplementation((config: AdapterConfig) =>
      Promise.reject(buildAxiosError(config, 403, 'forbidden'))
    );

    await api.get('/clusters/main/instances/orders').catch(() => {});

    expect(mockInvalidateAuthorizationReviews).toHaveBeenCalledTimes(1);
  });

  it('does not invalidate access reviews for a plugin backend 403', async () => {
    adapterMock.mockImplementation((config: AdapterConfig) =>
      Promise.reject(buildAxiosError(config, 403, 'plugin forbidden'))
    );

    await api
      .get('/clusters/main/plugins/sql-explorer/api/query')
      .catch(() => {});

    expect(mockInvalidateAuthorizationReviews).not.toHaveBeenCalled();
  });

  it('invalidates access reviews for a host plugin-proxy 403', async () => {
    adapterMock.mockImplementation((config: AdapterConfig) =>
      Promise.reject(
        buildAxiosError(config, 403, 'plugin forbidden', {
          'openeverest-authz-revision': 'revision-a',
        })
      )
    );

    await api
      .get('/clusters/main/plugins/sql-explorer/api/query')
      .catch(() => {});

    expect(mockInvalidateAuthorizationReviews).toHaveBeenCalledTimes(1);
  });

  it('publishes authorization revisions from successful responses', async () => {
    adapterMock.mockImplementation((config: AdapterConfig) =>
      Promise.resolve({
        data: {},
        status: 200,
        statusText: 'OK',
        headers: { 'openeverest-authz-revision': 'revision-2' },
        config,
      })
    );

    await api.get('/clusters/main/namespaces/default/instances');

    expect(mockUpdateAuthorizationReviewRevision).toHaveBeenCalledWith(
      'revision-2'
    );
  });

  it('leaves review response revisions to the review client', async () => {
    adapterMock.mockImplementation((config: AdapterConfig) =>
      Promise.resolve({
        data: {},
        status: 200,
        statusText: 'OK',
        headers: { 'openeverest-authz-revision': 'revision-a' },
        config,
      })
    );

    await api.post('/self-access-reviews', { items: [] });

    expect(mockUpdateAuthorizationReviewRevision).not.toHaveBeenCalled();
  });

  it('does not loop when the review endpoint itself is forbidden', async () => {
    adapterMock.mockImplementation((config: AdapterConfig) =>
      Promise.reject(buildAxiosError(config, 403, 'forbidden'))
    );

    await api.post('/self-access-reviews', { items: [] }).catch(() => {});

    expect(mockInvalidateAuthorizationReviews).not.toHaveBeenCalled();
  });
});

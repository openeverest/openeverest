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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mockUpdateRevision = vi.fn();
const mockResetRevision = vi.fn();
const mockRenewSession = vi.fn();
const mockUnsubscribeCredential = vi.fn();
const mockUnsubscribeSession = vi.fn();
let mockCredentialSubscriber: (() => void) | undefined;
let mockSessionSubscriber: (() => void) | undefined;
let mockToken: string | null = 'token-a';
let mockLifecycleVersion = 1;

vi.mock('./authorization-revision-source', () => ({
  updateAuthorizationReviewRevision: (...args: unknown[]) =>
    mockUpdateRevision(...args),
  resetAuthorizationRevision: (...args: unknown[]) =>
    mockResetRevision(...args),
  getAuthorizationRevisionSnapshot: () => ({
    revisionVersion: 7,
    kind: 'known',
  }),
  invalidateAuthorizationReviews: vi.fn(),
}));

vi.mock('./session-token', () => ({
  getAuthToken: () => mockToken,
  getAuthorizationLifecycleVersion: () => mockLifecycleVersion,
  renewSession: (...args: unknown[]) => mockRenewSession(...args),
  subscribeAuthorizationCredential: (subscriber: () => void) => {
    mockCredentialSubscriber = subscriber;
    return mockUnsubscribeCredential;
  },
  subscribeAuthorizationSession: (subscriber: () => void) => {
    mockSessionSubscriber = subscriber;
    return mockUnsubscribeSession;
  },
}));

const {
  observeAuthorizationRevisionHeader,
  startAuthorizationRevisionSync,
  stopAuthorizationRevisionSync,
} = await import('./authorization-revision-sync');

describe('authorization revision sync', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockToken = 'token-a';
    mockLifecycleVersion = 1;
  });

  afterEach(() => {
    stopAuthorizationRevisionSync();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('uses the revision snapshot response and remembers its ETag', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(null, {
          headers: {
            'everest-authz-revision': 'revision-a',
            etag: '"revision-a"',
          },
        })
      )
      .mockResolvedValueOnce(new Response(null, { status: 304 }));
    vi.stubGlobal('fetch', fetchMock);

    startAuthorizationRevisionSync();
    await vi.waitFor(() =>
      expect(mockUpdateRevision).toHaveBeenCalledWith(
        'revision-a',
        'snapshot',
        7
      )
    );
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/authorization/revision');

    mockCredentialSubscriber?.();
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(fetchMock.mock.calls[1][1]).toMatchObject({
      headers: { 'If-None-Match': '"revision-a"' },
    });
    expect(mockUpdateRevision).toHaveBeenCalledTimes(1);
  });

  it('treats an empty snapshot as no news', async () => {
    const fetchMock = vi.fn(() =>
      Promise.resolve(
        new Response('{}', {
          headers: { 'content-type': 'application/json' },
        })
      )
    );
    vi.stubGlobal('fetch', fetchMock);

    startAuthorizationRevisionSync();
    await vi.waitFor(() =>
      expect(mockUpdateRevision).toHaveBeenCalledWith(undefined, 'snapshot', 7)
    );
  });

  it('drops the ETag after an authorization session change', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(null, {
          headers: {
            'everest-authz-revision': 'revision-a',
            etag: '"session-a"',
          },
        })
      )
      .mockResolvedValueOnce(
        new Response(null, {
          headers: { 'everest-authz-revision': 'revision-b' },
        })
      );
    vi.stubGlobal('fetch', fetchMock);

    startAuthorizationRevisionSync();
    await vi.waitFor(() => expect(mockUpdateRevision).toHaveBeenCalledOnce());
    mockSessionSubscriber?.();
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(fetchMock.mock.calls[1][1]).toMatchObject({
      headers: { Authorization: 'Bearer token-a' },
    });
    expect(fetchMock.mock.calls[1][1]?.headers).not.toHaveProperty(
      'If-None-Match'
    );
    expect(mockResetRevision).toHaveBeenCalledWith('session');
  });

  it('renews an expired token and lets the credential event refetch', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(() => Promise.resolve(new Response(null, { status: 401 })))
    );
    mockRenewSession.mockResolvedValue('token-b');

    startAuthorizationRevisionSync();
    await vi.waitFor(() =>
      expect(mockRenewSession).toHaveBeenCalledWith('token-a')
    );
  });

  it('does not publish a snapshot completed after the session changed', async () => {
    let finishFetch: ((response: Response) => void) | undefined;
    vi.stubGlobal(
      'fetch',
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            finishFetch = resolve;
          })
      )
    );

    startAuthorizationRevisionSync();
    mockLifecycleVersion = 2;
    mockToken = 'token-b';
    finishFetch?.(
      new Response(null, {
        headers: {
          'everest-authz-revision': 'revision-a',
          etag: '"stale-session"',
        },
      })
    );

    await Promise.resolve();
    expect(mockUpdateRevision).not.toHaveBeenCalled();
  });

  it('polls only after thirty seconds without a revision-bearing response', async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(() =>
      Promise.resolve(
        new Response(null, {
          headers: { 'everest-authz-revision': 'revision-a' },
        })
      )
    );
    vi.stubGlobal('fetch', fetchMock);

    startAuthorizationRevisionSync();
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    observeAuthorizationRevisionHeader('revision-a');
    await vi.advanceTimersByTimeAsync(29_999);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('cleans up credential, session, and browser listeners on stop', () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(() => Promise.resolve(new Response(null, { status: 304 })))
    );

    startAuthorizationRevisionSync();
    stopAuthorizationRevisionSync();

    expect(mockUnsubscribeCredential).toHaveBeenCalledOnce();
    expect(mockUnsubscribeSession).toHaveBeenCalledOnce();
  });
});

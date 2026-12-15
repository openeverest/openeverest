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

import { afterEach, describe, expect, it, vi } from 'vitest';
import { getAuthorizationRevisionSnapshot } from './authorization-revision-source';

const mockRenewSession = vi.fn<() => Promise<string | null>>();
const mockUnsubscribeAuthorizationSession = vi.fn();
const mockSubscribeAuthorizationSession = vi.fn(
  (subscriber: (generation: number) => void) => {
    mockSessionSubscriber = subscriber;
    return mockUnsubscribeAuthorizationSession;
  }
);
let mockSessionSubscriber: ((generation: number) => void) | undefined;

vi.mock('./session-token', () => ({
  getAuthToken: () => 'access-token',
  renewSession: () => mockRenewSession(),
  subscribeAuthorizationSession: (subscriber: (generation: number) => void) =>
    mockSubscribeAuthorizationSession(subscriber),
}));

const {
  consumeAuthorizationReviewEventStream,
  startAuthorizationReviewEventStream,
  stopAuthorizationReviewEventStream,
} = await import('./authorization-review-stream');

const responseFrom = (chunks: string[], headers?: HeadersInit) => {
  const encoder = new TextEncoder();
  return new Response(
    new ReadableStream<Uint8Array>({
      start(controller) {
        chunks.forEach((chunk) => controller.enqueue(encoder.encode(chunk)));
        controller.close();
      },
    }),
    { headers }
  );
};

describe('authorization review event stream', () => {
  afterEach(() => {
    stopAuthorizationReviewEventStream();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    mockRenewSession.mockReset();
    mockSubscribeAuthorizationSession.mockClear();
    mockUnsubscribeAuthorizationSession.mockClear();
    mockSessionSubscriber = undefined;
  });

  it('publishes fragmented authz revisions through the typed bus', async () => {
    await consumeAuthorizationReviewEventStream(
      responseFrom(['event: auth', 'z\ndata: {"revision":"revision-b"}\n\n'], {
        'everest-authz-revision': 'revision-a',
      })
    );

    expect(getAuthorizationRevisionSnapshot()).toMatchObject({
      kind: 'known',
      revision: 'revision-b',
      source: 'event-stream',
    });
  });

  it('rejects a malformed authz event', async () => {
    await expect(
      consumeAuthorizationReviewEventStream(
        responseFrom(['event: authz\ndata: {"revision":42}\n\n'])
      )
    ).rejects.toThrow('Malformed authz event');
  });

  it('uses bounded revision fallback while the stream is unavailable', async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn((input: RequestInfo | URL) => {
      if (String(input).includes('/whoami')) {
        return Promise.resolve(
          new Response(null, {
            headers: { 'everest-authz-revision': 'revision-fallback' },
          })
        );
      }
      return Promise.reject(new Error('network down'));
    });
    vi.stubGlobal('fetch', fetchMock);
    startAuthorizationReviewEventStream('main');
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled());
    await vi.advanceTimersByTimeAsync(30_100);

    expect(getAuthorizationRevisionSnapshot()).toMatchObject({
      kind: 'known',
      revision: 'revision-fallback',
      source: 'fallback-poll',
    });
    expect(
      fetchMock.mock.calls.some(([url]) => String(url).includes('/whoami'))
    ).toBe(true);
    expect(fetchMock.mock.calls.length).toBeLessThanOrEqual(7);
    stopAuthorizationReviewEventStream();
    const callsAfterStop = fetchMock.mock.calls.length;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetchMock).toHaveBeenCalledTimes(callsAfterStop);
  });

  it('restarts the stream after an authorization session change', async () => {
    const fetchMock = vi.fn(
      (_input: RequestInfo | URL, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener(
            'abort',
            () => reject(new DOMException('Aborted', 'AbortError')),
            { once: true }
          );
        })
    );
    vi.stubGlobal('fetch', fetchMock);

    startAuthorizationReviewEventStream('main');
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    mockSessionSubscriber?.(2);

    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(mockSubscribeAuthorizationSession).toHaveBeenCalledTimes(1);
    expect(mockUnsubscribeAuthorizationSession).not.toHaveBeenCalled();

    stopAuthorizationReviewEventStream();
    expect(mockUnsubscribeAuthorizationSession).toHaveBeenCalledOnce();
  });
});

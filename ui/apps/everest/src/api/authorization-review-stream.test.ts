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
import {
  subscribeAuthorizationReviewEvents,
  type AuthorizationReviewEvent,
} from './authorization-review-events';

const mockRenewSession = vi.fn<() => Promise<string | null>>();

vi.mock('./session-token', () => ({
  getAuthToken: () => 'access-token',
  renewSession: () => mockRenewSession(),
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
  });

  it('publishes fragmented authz revisions through the typed bus', async () => {
    const events: AuthorizationReviewEvent[] = [];
    const unsubscribe = subscribeAuthorizationReviewEvents((event) =>
      events.push(event)
    );

    await consumeAuthorizationReviewEventStream(
      responseFrom(['event: auth', 'z\ndata: {"revision":"revision-b"}\n\n'], {
        'everest-authz-revision': 'revision-a',
      })
    );

    expect(events).toEqual([
      {
        type: 'revision',
        revision: 'revision-a',
        source: 'event-stream',
      },
      {
        type: 'revision',
        revision: 'revision-b',
        source: 'event-stream',
      },
    ]);
    unsubscribe();
  });

  it('rejects a malformed authz event', async () => {
    await expect(
      consumeAuthorizationReviewEventStream(
        responseFrom(['event: authz\ndata: {"revision":42}\n\n'])
      )
    ).rejects.toThrow('Malformed authz event');
  });

  it('bounds review polling while the stream is unavailable', async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(() => Promise.reject(new Error('network down')));
    vi.stubGlobal('fetch', fetchMock);
    const events: AuthorizationReviewEvent[] = [];
    const unsubscribe = subscribeAuthorizationReviewEvents((event) =>
      events.push(event)
    );

    startAuthorizationReviewEventStream('main');
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    await vi.advanceTimersByTimeAsync(30_100);

    const fallbackEvents = events.filter(
      (event) => event.type === 'invalidate'
    );
    expect(fallbackEvents.length).toBeGreaterThanOrEqual(1);
    expect(fallbackEvents.length).toBeLessThanOrEqual(2);
    expect(fetchMock.mock.calls.length).toBeLessThanOrEqual(7);
    stopAuthorizationReviewEventStream();
    const callsAfterStop = fetchMock.mock.calls.length;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetchMock).toHaveBeenCalledTimes(callsAfterStop);
    unsubscribe();
  });
});

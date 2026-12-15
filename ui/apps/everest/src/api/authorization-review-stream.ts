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

import { z } from 'zod';
import { updateAuthorizationReviewRevision } from './authorization-revision-source';
import {
  getAuthToken,
  renewSession,
  subscribeAuthorizationSession,
} from './session-token';

const AUTHORIZATION_REVISION_HEADER = 'everest-authz-revision';
const INITIAL_RECONNECT_DELAY_MS = 1_000;
const MAX_RECONNECT_DELAY_MS = 30_000;
const FALLBACK_POLL_INTERVAL_MS = 30_000;

const authzEventSchema = z.object({
  revision: z.string().min(1),
});

const streamErrorSchema = z.object({
  code: z.number().int(),
  message: z.string(),
});

interface ServerSentEvent {
  event: string;
  data: string;
}

class EventStreamError extends Error {
  constructor(
    message: string,
    readonly status?: number
  ) {
    super(message);
    this.name = 'EventStreamError';
  }
}

const parseEvent = (message: string): ServerSentEvent | null => {
  let event = 'message';
  const data: string[] = [];
  message.split(/\r?\n/).forEach((line) => {
    if (line.startsWith(':')) {
      return;
    }
    const separator = line.indexOf(':');
    const field = separator === -1 ? line : line.slice(0, separator);
    const rawValue = separator === -1 ? '' : line.slice(separator + 1);
    const value = rawValue.startsWith(' ') ? rawValue.slice(1) : rawValue;
    if (field === 'event') {
      event = value;
    } else if (field === 'data') {
      data.push(value);
    }
  });
  return data.length === 0 ? null : { event, data: data.join('\n') };
};

async function* readServerSentEvents(
  stream: ReadableStream<Uint8Array>
): AsyncGenerator<ServerSentEvent> {
  const reader = stream.getReader();
  try {
    const decoder = new TextDecoder();
    let buffer = '';
    const flush = () => {
      const chunks = buffer.split(/\r?\n\r?\n/);
      buffer = chunks.pop() ?? '';
      return chunks.flatMap((chunk) => {
        const event = parseEvent(chunk);
        return event ? [event] : [];
      });
    };
    for (;;) {
      const { done, value } = await reader.read();
      buffer += decoder.decode(value, { stream: !done });
      for (const event of flush()) {
        yield event;
      }
      if (done) {
        const event = parseEvent(buffer);
        if (event) {
          yield event;
        }
        return;
      }
    }
  } finally {
    reader.releaseLock();
  }
}

const publishEvent = (event: ServerSentEvent) => {
  const data: unknown = JSON.parse(event.data);
  if (event.event === 'authz') {
    const parsed = authzEventSchema.safeParse(data);
    if (!parsed.success) {
      throw new EventStreamError('Malformed authz event');
    }
    updateAuthorizationReviewRevision(parsed.data.revision, 'event-stream');
    return;
  }
  if (event.event === 'error') {
    const parsed = streamErrorSchema.safeParse(data);
    if (!parsed.success) {
      throw new EventStreamError('Malformed event stream error');
    }
    throw new EventStreamError(parsed.data.message, parsed.data.code);
  }
};

export const consumeAuthorizationReviewEventStream = async (
  response: Response
) => {
  const revision = response.headers.get(AUTHORIZATION_REVISION_HEADER);
  if (revision) {
    updateAuthorizationReviewRevision(revision, 'event-stream');
  }
  if (!response.body) {
    throw new EventStreamError('The event stream has no response body');
  }
  for await (const event of readServerSentEvents(response.body)) {
    publishEvent(event);
  }
};

const wait = (milliseconds: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    const finish = () => {
      window.clearTimeout(timer);
      signal.removeEventListener('abort', finish);
      resolve();
    };
    const timer = window.setTimeout(finish, milliseconds);
    signal.addEventListener('abort', finish, { once: true });
  });

const waitUntilAvailable = async (signal: AbortSignal) => {
  if (!document.hidden && navigator.onLine !== false) {
    return;
  }
  await new Promise<void>((resolve) => {
    const finish = () => {
      if (!document.hidden && navigator.onLine !== false) {
        cleanup();
      }
    };
    const cleanup = () => {
      document.removeEventListener('visibilitychange', finish);
      window.removeEventListener('online', finish);
      signal.removeEventListener('abort', cleanup);
      resolve();
    };
    document.addEventListener('visibilitychange', finish);
    window.addEventListener('online', finish);
    signal.addEventListener('abort', cleanup);
  });
};

const openEventStream = (cluster: string, token: string, signal: AbortSignal) =>
  fetch(`/v1/clusters/${encodeURIComponent(cluster)}/events?watch=true`, {
    headers: {
      Accept: 'text/event-stream',
      Authorization: `Bearer ${token}`,
    },
    signal,
  });

const readRevisionFallback = async (token: string, signal: AbortSignal) => {
  const response = await fetch('/v1/whoami', {
    headers: { Authorization: `Bearer ${token}` },
    signal,
  });
  if (!response.ok) {
    throw new EventStreamError(
      `The authorization revision fallback returned HTTP ${response.status}`,
      response.status
    );
  }
  updateAuthorizationReviewRevision(
    response.headers.get(AUTHORIZATION_REVISION_HEADER) ?? undefined,
    'fallback-poll'
  );
};

let activeCluster: string | null = null;
let activeController: AbortController | null = null;
let unsubscribeAuthorizationSession: (() => void) | null = null;

const runEventStream = async (cluster: string, signal: AbortSignal) => {
  let reconnectDelay = INITIAL_RECONNECT_DELAY_MS;
  let nextFallbackPoll = 0;
  while (!signal.aborted) {
    await waitUntilAvailable(signal);
    if (signal.aborted) {
      return;
    }
    const token = getAuthToken();
    if (!token) {
      return;
    }
    try {
      const response = await openEventStream(cluster, token, signal);
      if (!response.ok) {
        throw new EventStreamError(
          `The event stream returned HTTP ${response.status}`,
          response.status
        );
      }
      reconnectDelay = INITIAL_RECONNECT_DELAY_MS;
      await consumeAuthorizationReviewEventStream(response);
      throw new EventStreamError('The event stream ended');
    } catch (error) {
      if (signal.aborted) {
        return;
      }
      if (error instanceof EventStreamError && error.status === 401) {
        const renewedToken = await renewSession(token);
        if (!renewedToken) {
          return;
        }
        continue;
      }
      const now = Date.now();
      if (now >= nextFallbackPoll) {
        try {
          await readRevisionFallback(token, signal);
        } catch (fallbackError) {
          if (signal.aborted) {
            continue;
          }
          if (
            fallbackError instanceof EventStreamError &&
            fallbackError.status === 401
          ) {
            const renewedToken = await renewSession(token);
            if (!renewedToken) {
              return;
            }
            continue;
          }
        }
        nextFallbackPoll = now + FALLBACK_POLL_INTERVAL_MS;
      }
      await wait(reconnectDelay, signal);
      reconnectDelay = Math.min(reconnectDelay * 2, MAX_RECONNECT_DELAY_MS);
    }
  }
};

const restartAuthorizationReviewEventStream = () => {
  const cluster = activeCluster;
  if (!cluster || !getAuthToken()) {
    return;
  }
  activeController?.abort();
  const controller = new AbortController();
  activeController = controller;
  void runEventStream(cluster, controller.signal);
};

export const startAuthorizationReviewEventStream = (cluster: string) => {
  stopAuthorizationReviewEventStream();
  activeCluster = cluster;
  unsubscribeAuthorizationSession = subscribeAuthorizationSession(
    restartAuthorizationReviewEventStream
  );
  restartAuthorizationReviewEventStream();
};

export const stopAuthorizationReviewEventStream = () => {
  activeController?.abort();
  activeController = null;
  activeCluster = null;
  unsubscribeAuthorizationSession?.();
  unsubscribeAuthorizationSession = null;
};

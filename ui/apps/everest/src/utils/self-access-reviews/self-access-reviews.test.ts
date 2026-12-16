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

import { AxiosError, AxiosHeaders } from 'axios';
import type { AxiosResponse } from 'axios';
import { AuthorizationRevisionSource } from 'api/authorization-revision-source';
import type {
  SelfAccessReviewAnswer,
  SelfAccessReviewItem,
  SelfAccessReviewRequest,
  SelfAccessReviewResponse,
} from 'api/self-access-reviews';
import {
  SelfAccessReviewAnswerError,
  SelfAccessReviewConvergenceError,
  SelfAccessReviewContractError,
  SelfAccessReviewSessionError,
} from './self-access-reviews.errors';
import { SelfAccessReviewClient } from './self-access-review-client';
import type {
  OperationReviewRequest,
  SelfAccessReviewTransport,
} from './self-access-reviews.types';

const allowed = (id: string): SelfAccessReviewAnswer => ({
  id,
  decision: 'allowed',
});

const respond = (
  request: SelfAccessReviewRequest,
  revision = 'revision-a'
): SelfAccessReviewResponse => ({
  revision,
  items: request.items.map(({ id }) => allowed(id)),
});

const revisionVersions = new WeakMap<SelfAccessReviewClient, number>();
const observeRevision = (reviews: SelfAccessReviewClient, revision: string) => {
  const version = (revisionVersions.get(reviews) ?? 0) + 1;
  revisionVersions.set(reviews, version);
  reviews.observeAuthorizationRevision({
    version,
    kind: 'known',
    revision,
  });
};

const client = (
  transport: SelfAccessReviewTransport,
  getSessionGeneration: () => number = () => 1
) =>
  new SelfAccessReviewClient({
    transport,
    getSessionGeneration,
    wait: async () => {},
  });

const request = (name: string, expand?: string): OperationReviewRequest => ({
  operation: 'getInstance',
  params: { cluster: 'main', namespace: 'dev', instance: name },
  expand,
});

describe('SelfAccessReviewClient', () => {
  it('deduplicates equal questions from one render', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve(respond(body))
    );
    const reviews = client(transport);

    const [first, second, third] = await Promise.all([
      reviews.review(request('orders')),
      reviews.review({
        operation: 'getInstance',
        params: { instance: 'orders', namespace: 'dev', cluster: 'main' },
      }),
      reviews.review(request('orders')),
    ]);

    expect(first).toEqual(second);
    expect(second).toEqual(third);
    expect(transport).toHaveBeenCalledTimes(1);
    expect(transport.mock.calls[0][0].items).toHaveLength(1);

    await reviews.review(request('orders'));
    expect(transport).toHaveBeenCalledTimes(2);
  });

  it('batches different questions, then matches reordered answers by id', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve({
        revision: 'revision-a',
        items: body.items.map(({ id }) => allowed(id)).reverse(),
      })
    );
    const reviews = client(transport);

    const [orders, customers] = await Promise.all([
      reviews.review(request('orders')),
      reviews.review(request('customers')),
    ]);

    expect(transport).toHaveBeenCalledTimes(1);
    const ids = transport.mock.calls[0][0].items.map(({ id }) => id);
    expect(orders).toEqual(allowed(ids[0]));
    expect(customers).toEqual(allowed(ids[1]));
  });

  it('shares an in-flight question that arrives after the batch was sent', async () => {
    let finish: ((response: SelfAccessReviewResponse) => void) | undefined;
    const transport = vi.fn<SelfAccessReviewTransport>(
      () =>
        new Promise<SelfAccessReviewResponse>((resolve) => {
          finish = resolve;
        })
    );
    const reviews = client(transport);

    const first = reviews.review(request('orders'));
    await Promise.resolve();
    const second = reviews.review(request('orders'));
    const body = transport.mock.calls[0][0];
    finish?.(respond(body));

    await Promise.all([first, second]);

    expect(transport).toHaveBeenCalledTimes(1);
  });

  it('splits 257 questions into bounded sequential requests', async () => {
    const calls: SelfAccessReviewItem[][] = [];
    const transport = vi.fn<SelfAccessReviewTransport>((body) => {
      calls.push(body.items);
      return Promise.resolve(respond(body));
    });
    const reviews = client(transport);

    const results = Array.from({ length: 257 }, (_, index) =>
      reviews.review(request(`instance-${index}`))
    );
    await Promise.all(results);

    expect(calls.map(({ length }) => length)).toEqual([256, 1]);
    expect(transport).toHaveBeenCalledTimes(2);
  });

  it('rechecks the complete logical batch after revision invalidation', async () => {
    let finishFirst: ((response: SelfAccessReviewResponse) => void) | undefined;
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockImplementationOnce(
        () =>
          new Promise<SelfAccessReviewResponse>((resolve) => {
            finishFirst = resolve;
          })
      )
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      maxItems: 1,
      wait: async () => {},
    });

    const answers = [
      reviews.review(request('orders')),
      reviews.review(request('customers')),
    ];
    await Promise.resolve();
    const firstBody = transport.mock.calls[0][0];
    reviews.invalidateRevision();
    finishFirst?.(respond(firstBody));

    await expect(Promise.all(answers)).resolves.toHaveLength(2);
    expect(transport).toHaveBeenCalledTimes(3);
  });

  it('rechecks a multi-chunk batch with mixed known and unknown revisions', async () => {
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockResolvedValueOnce({
        items: [{ id: 'review-1', decision: 'allowed' }],
      })
      .mockResolvedValueOnce({
        revision: 'revision-a',
        items: [{ id: 'review-2', decision: 'allowed' }],
      })
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      maxItems: 1,
      wait: async () => {},
    });

    await Promise.all([
      reviews.review(request('orders')),
      reviews.review(request('customers')),
    ]);

    expect(transport).toHaveBeenCalledTimes(4);
  });

  it('releases the scheduler after bounded convergence failure', async () => {
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockResolvedValueOnce({
        items: [{ id: 'review-1', decision: 'allowed' }],
      })
      .mockResolvedValueOnce({
        revision: 'revision-a',
        items: [{ id: 'review-2', decision: 'allowed' }],
      })
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      maxItems: 1,
      maxRechecks: 0,
      wait: async () => {},
    });

    await expect(
      Promise.all([
        reviews.review(request('orders')),
        reviews.review(request('customers')),
      ])
    ).rejects.toBeInstanceOf(SelfAccessReviewConvergenceError);
    await expect(reviews.review(request('payments'))).resolves.toMatchObject({
      decision: 'allowed',
    });

    expect(transport).toHaveBeenCalledTimes(3);
  });

  it('releases the scheduler when one transport request never settles', async () => {
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockImplementationOnce(() => new Promise(() => {}))
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      requestTimeoutMs: 10,
      wait: async () => {},
    });

    const first = reviews.review(request('orders'));
    await Promise.resolve();
    const second = reviews.review(request('customers'));

    await expect(first).rejects.toMatchObject({
      name: 'SelfAccessReviewTimeoutError',
    });
    await expect(second).resolves.toMatchObject({ decision: 'allowed' });
    expect(transport).toHaveBeenCalledTimes(2);
  });

  it('splits five expand items at the request limit', async () => {
    const calls: SelfAccessReviewItem[][] = [];
    const transport = vi.fn<SelfAccessReviewTransport>((body) => {
      calls.push(body.items);
      return Promise.resolve(respond(body));
    });
    const reviews = client(transport);

    await Promise.all(
      Array.from({ length: 5 }, (_, index) =>
        reviews.review(request(`instance-${index}`, 'namespace'))
      )
    );

    expect(calls.map(({ length }) => length)).toEqual([4, 1]);
  });

  it('does not cache an item-level error', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve({
        revision: 'revision-a',
        items: body.items.map(({ id }) => ({
          id,
          decision: 'error',
          error: { reason: 'Unavailable', message: 'try later' },
        })),
      })
    );
    const reviews = client(transport);

    await expect(reviews.review(request('orders'))).rejects.toBeInstanceOf(
      SelfAccessReviewAnswerError
    );
    await expect(reviews.review(request('orders'))).rejects.toBeInstanceOf(
      SelfAccessReviewAnswerError
    );

    expect(transport).toHaveBeenCalledTimes(2);
  });

  it('does not cache an answer without an authorization revision', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve({
        items: body.items.map(({ id }) => allowed(id)),
      })
    );
    const reviews = client(transport);

    await reviews.review(request('orders'));
    await reviews.review(request('orders'));

    expect(transport).toHaveBeenCalledTimes(2);
  });

  it('rejects missing, duplicate, or ambiguous response IDs', async () => {
    const variants: unknown[] = [
      [],
      [
        { id: 'review-1', decision: 'allowed' },
        { id: 'review-1', decision: 'allowed' },
      ],
      [{ id: 'review-1', decision: 'allowed', scope: 'all' }],
    ];

    for (const answers of variants) {
      const transport = vi.fn<SelfAccessReviewTransport>(() =>
        Promise.resolve({ revision: 'revision-a', items: answers })
      );
      const reviews = client(transport);
      await expect(reviews.review(request('orders'))).rejects.toBeInstanceOf(
        SelfAccessReviewContractError
      );
    }
  });

  it('rejects incomplete decision payloads', async () => {
    const variants: unknown[] = [
      [{ id: 'review-1', decision: 'denied' }],
      [{ id: 'review-1', decision: 'conditional' }],
      [{ id: 'review-1', decision: 'error' }],
      [
        {
          id: 'review-1',
          decision: 'allowed',
          reasons: [{ reason: 'MissingPermission' }],
        },
      ],
      [
        {
          id: 'review-1',
          scope: 'all',
          error: { reason: 'Unavailable', message: 'try later' },
        },
      ],
    ];

    for (const items of variants) {
      const transport = vi.fn<SelfAccessReviewTransport>(() =>
        Promise.resolve({ revision: 'revision-a', items })
      );
      const reviews = client(transport);
      await expect(reviews.review(request('orders'))).rejects.toBeInstanceOf(
        SelfAccessReviewContractError
      );
    }
  });

  it.each([
    [
      'APIErrorCause',
      {
        id: 'review-1',
        decision: 'denied',
        reasons: [
          {
            reason: 'MissingPermission',
            required: [{ resource: 'instances', action: 'read' }],
          },
        ],
      },
    ],
    [
      'SelfAccessReviewCondition',
      {
        id: 'review-1',
        decision: 'conditional',
        conditions: [
          {
            scope: 'everywhere',
            required: [{ resource: 'instances', action: 'read' }],
          },
        ],
      },
    ],
    [
      'SelfAccessReviewError',
      {
        id: 'review-1',
        decision: 'error',
        error: { reason: 'Unavailable', message: 42 },
      },
    ],
    [
      'unknown create metadata',
      {
        id: 'review-1',
        scope: 'none',
        create: {
          mode: 'presetOnly',
          names: 'restricted',
        },
      },
    ],
  ])('rejects malformed nested %s', async (_name, answer) => {
    const transport = vi.fn<SelfAccessReviewTransport>(() =>
      Promise.resolve({ revision: 'revision-a', items: [answer] })
    );
    const reviews = client(transport);

    await expect(reviews.review(request('orders'))).rejects.toBeInstanceOf(
      SelfAccessReviewContractError
    );
  });

  it('accepts create mode metadata on a scope answer', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve({
        revision: 'revision-a',
        items: body.items.map(({ id }) => ({
          id,
          scope: 'none',
          create: {
            mode: 'presetOnly',
          },
        })),
      })
    );
    const reviews = client(transport);

    await expect(
      reviews.review({
        operation: 'createInstance',
        params: { cluster: 'main', namespace: 'dev' },
      })
    ).resolves.toMatchObject({
      scope: 'none',
      create: { mode: 'presetOnly' },
    });
  });

  it('rejects invalid or misplaced create metadata', async () => {
    const variants: unknown[] = [
      [
        {
          id: 'review-1',
          decision: 'allowed',
          create: { mode: 'full' },
        },
      ],
      [
        {
          id: 'review-1',
          scope: 'none',
          create: { mode: 'none', unknown: true },
        },
      ],
      [
        {
          id: 'review-1',
          scope: 'none',
          create: { mode: 'invalid' },
        },
      ],
    ];

    for (const items of variants) {
      const transport = vi.fn<SelfAccessReviewTransport>(() =>
        Promise.resolve({ revision: 'revision-a', items })
      );
      const reviews = client(transport);
      await expect(
        reviews.review({
          operation: 'createInstance',
          params: { cluster: 'main', namespace: 'dev' },
        })
      ).rejects.toBeInstanceOf(SelfAccessReviewContractError);
    }
  });

  it('does not apply a revision from a malformed response', async () => {
    let revision = 'revision-a';
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockResolvedValueOnce({ revision: 'revision-b', items: [] })
      .mockImplementation((body) => Promise.resolve(respond(body, revision)));
    const reviews = client(transport);

    await expect(reviews.review(request('orders'))).rejects.toBeInstanceOf(
      SelfAccessReviewContractError
    );
    await reviews.review(request('customers'));
    revision = 'revision-a';
    await reviews.review(request('orders'));

    expect(transport).toHaveBeenCalledTimes(3);
  });

  it('retries 429 once after Retry-After and succeeds', async () => {
    const response: AxiosResponse = {
      data: { message: 'busy' },
      status: 429,
      statusText: 'Too Many Requests',
      headers: new AxiosHeaders({ 'retry-after': '2' }),
      config: { headers: new AxiosHeaders() },
    };
    const throttled = new AxiosError(
      'busy',
      undefined,
      undefined,
      undefined,
      response
    );
    const waits: number[] = [];
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockRejectedValueOnce(throttled)
      .mockImplementationOnce((body) => Promise.resolve(respond(body)));
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      wait: async (milliseconds) => {
        waits.push(milliseconds);
      },
    });

    await reviews.review(request('orders'));

    expect(waits).toEqual([2_000]);
    expect(transport).toHaveBeenCalledTimes(2);
  });

  it('does not retry a throttled request after the session was invalidated', async () => {
    const response: AxiosResponse = {
      data: { message: 'busy' },
      status: 429,
      statusText: 'Too Many Requests',
      headers: new AxiosHeaders({ 'retry-after': '2' }),
      config: { headers: new AxiosHeaders() },
    };
    const throttled = new AxiosError(
      'busy',
      undefined,
      undefined,
      undefined,
      response
    );
    let releaseWait: (() => void) | undefined;
    const waiting = new Promise<void>((resolve) => {
      releaseWait = resolve;
    });
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockRejectedValueOnce(throttled);
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      wait: async () => waiting,
    });

    const answer = reviews.review(request('orders'));
    await Promise.resolve();
    reviews.invalidate();
    releaseWait?.();

    await expect(answer).rejects.toBeInstanceOf(SelfAccessReviewSessionError);
    expect(transport).toHaveBeenCalledTimes(1);
  });

  it('starts a new-session review without waiting for the old Retry-After', async () => {
    const response: AxiosResponse = {
      data: { message: 'busy' },
      status: 429,
      statusText: 'Too Many Requests',
      headers: new AxiosHeaders({ 'retry-after': '30' }),
      config: { headers: new AxiosHeaders() },
    };
    const throttled = new AxiosError(
      'busy',
      undefined,
      undefined,
      undefined,
      response
    );
    let sessionGeneration = 1;
    let releaseWait: (() => void) | undefined;
    const waiting = new Promise<void>((resolve) => {
      releaseWait = resolve;
    });
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockRejectedValueOnce(throttled)
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => sessionGeneration,
      wait: async () => waiting,
    });

    const oldAnswer = reviews.review(request('orders'));
    await Promise.resolve();
    sessionGeneration = 2;
    reviews.invalidate();
    const newAnswer = reviews.review(request('customers'));

    await expect(oldAnswer).rejects.toBeInstanceOf(
      SelfAccessReviewSessionError
    );
    await expect(newAnswer).resolves.toMatchObject({ decision: 'allowed' });
    expect(transport).toHaveBeenCalledTimes(2);
    releaseWait?.();
  });

  it('drops the cache and rejects late answers when the session changes', async () => {
    let sessionGeneration = 1;
    let finish: ((response: SelfAccessReviewResponse) => void) | undefined;
    const transport = vi.fn<SelfAccessReviewTransport>(
      () =>
        new Promise<SelfAccessReviewResponse>((resolve) => {
          finish = resolve;
        })
    );
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => sessionGeneration,
      wait: async () => {},
    });
    const oldAnswer = reviews.review(request('orders'));
    await Promise.resolve();
    const body = transport.mock.calls[0][0];

    sessionGeneration = 2;
    reviews.invalidate();
    finish?.(respond(body));

    await expect(oldAnswer).rejects.toBeInstanceOf(
      SelfAccessReviewSessionError
    );
  });

  it('keeps an active review when only the credential rotates', async () => {
    let credential = 'token-a';
    let finish: ((response: SelfAccessReviewResponse) => void) | undefined;
    const transport = vi.fn<SelfAccessReviewTransport>(
      () =>
        new Promise<SelfAccessReviewResponse>((resolve) => {
          finish = resolve;
        })
    );
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () =>
        credential === 'token-a' || credential === 'token-b' ? 1 : 3,
      wait: async () => {},
    });
    const answer = reviews.review(request('orders'));
    await Promise.resolve();
    const body = transport.mock.calls[0][0];

    credential = 'token-b';
    reviews.observeSessionGeneration(1);
    finish?.(respond(body));

    await expect(answer).resolves.toMatchObject({ decision: 'allowed' });
  });

  it('rejects an active review when the authorization identity changes', async () => {
    let sessionGeneration = 1;
    let finish: ((response: SelfAccessReviewResponse) => void) | undefined;
    const transport = vi.fn<SelfAccessReviewTransport>(
      () =>
        new Promise<SelfAccessReviewResponse>((resolve) => {
          finish = resolve;
        })
    );
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => sessionGeneration,
      wait: async () => {},
    });
    const answer = reviews.review(request('orders'));
    await Promise.resolve();
    const body = transport.mock.calls[0][0];

    sessionGeneration = 2;
    reviews.observeSessionGeneration(sessionGeneration);
    finish?.(respond(body));

    await expect(answer).rejects.toBeInstanceOf(SelfAccessReviewSessionError);
  });

  it('does not publish a revision if the session changes before publication', async () => {
    let sessionGeneration = 1;
    let finish: ((response: SelfAccessReviewResponse) => void) | undefined;
    const publishAuthorizationRevision = vi.fn();
    const transport = vi.fn<SelfAccessReviewTransport>(
      () =>
        new Promise<SelfAccessReviewResponse>((resolve) => {
          finish = resolve;
        })
    );
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => sessionGeneration,
      publishAuthorizationRevision,
      wait: async () => {},
    });
    const answer = reviews.review(request('orders'));
    await Promise.resolve();
    const body = transport.mock.calls[0][0];

    sessionGeneration = 2;
    finish?.(respond(body, 'revision-from-old-session'));

    await expect(answer).rejects.toBeInstanceOf(
      SelfAccessReviewSessionError
    );
    expect(publishAuthorizationRevision).not.toHaveBeenCalled();
  });

  it('rechecks older answers when the revision changes', async () => {
    let revision = 'revision-a';
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve(respond(body, revision))
    );
    const reviews = client(transport);

    await reviews.review(request('orders'));
    revision = 'revision-b';
    await reviews.review(request('customers'));
    await reviews.review(request('orders'));

    expect(transport).toHaveBeenCalledTimes(3);
  });

  it('rechecks after another response reports a newer revision', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve(respond(body))
    );
    const reviews = client(transport);

    await reviews.review(request('orders'));
    observeRevision(reviews, 'revision-b');
    await reviews.review(request('orders'));

    expect(transport).toHaveBeenCalledTimes(3);
  });

  it('publishes stable review revisions into the shared source', async () => {
    const source = new AuthorizationRevisionSource();
    let responseRevision = 'revision-a';
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve(respond(body, responseRevision))
    );
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      publishAuthorizationRevision: (revision) =>
        source.updateRevision(revision, 'review'),
    });
    source.setConsumer(reviews.observeAuthorizationRevision);

    await reviews.review(request('orders'));
    expect(source.getSnapshot()).toMatchObject({
      kind: 'known',
      revision: 'revision-a',
      source: 'review',
    });

    responseRevision = 'revision-b';
    await reviews.review(request('customers'));
    expect(source.getSnapshot()).toMatchObject({
      kind: 'known',
      revision: 'revision-b',
      source: 'review',
    });

    source.updateRevision('revision-a', 'http-response');
    responseRevision = 'revision-a';
    await reviews.review(request('orders'));
    expect(source.getSnapshot()).toMatchObject({
      revision: 'revision-a',
      source: 'http-response',
    });
    expect(transport).toHaveBeenCalledTimes(4);
  });

  it('keeps the revision during an invalidation and drops it when unknown', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve(respond(body, 'revision-a'))
    );
    const reviews = client(transport);

    await reviews.review(request('orders'));
    observeRevision(reviews, 'revision-a');
    reviews.observeAuthorizationRevision({
      version: 2,
      kind: 'invalidation',
      revision: 'revision-a',
    });
    await reviews.review(request('orders'));
    reviews.observeAuthorizationRevision({
      version: 3,
      kind: 'unknown',
    });
    await reviews.review(request('orders'));

    expect(transport).toHaveBeenCalledTimes(3);
  });

  it('discards an A response after revision B was observed', async () => {
    let finishFirst: ((response: SelfAccessReviewResponse) => void) | undefined;
    const waits: number[] = [];
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockImplementationOnce(
        () =>
          new Promise<SelfAccessReviewResponse>((resolve) => {
            finishFirst = resolve;
          })
      )
      .mockImplementationOnce((body) =>
        Promise.resolve(respond(body, 'revision-b'))
      )
      .mockImplementation((body) =>
        Promise.resolve(respond(body, 'revision-b'))
      );
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      wait: async (milliseconds) => {
        waits.push(milliseconds);
      },
    });
    observeRevision(reviews, 'revision-a');

    const answer = reviews.review(request('orders'));
    await Promise.resolve();
    const firstBody = transport.mock.calls[0][0];
    observeRevision(reviews, 'revision-b');
    finishFirst?.(respond(firstBody, 'revision-a'));

    await expect(answer).resolves.toMatchObject({ decision: 'allowed' });
    expect(transport).toHaveBeenCalledTimes(2);
    expect(waits).toEqual([1_000]);
  });

  it('does not publish a response if revision changes before publication', async () => {
    let generationReads = 0;
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockImplementationOnce((body) =>
        Promise.resolve(respond(body, 'revision-a'))
      )
      .mockImplementation((body) =>
        Promise.resolve(respond(body, 'revision-b'))
      );
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => {
        generationReads++;
        if (generationReads === 2) {
          observeRevision(reviews, 'revision-b');
        }
        return 1;
      },
      wait: async () => {},
    });
    observeRevision(reviews, 'revision-a');

    const answer = reviews.review(request('orders'));

    await expect(answer).resolves.toMatchObject({ decision: 'allowed' });
    expect(transport).toHaveBeenCalledTimes(2);
  });

  it('coalesces A to B to A into one trailing logical batch', async () => {
    let finishFirst: ((response: SelfAccessReviewResponse) => void) | undefined;
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockImplementationOnce(
        () =>
          new Promise<SelfAccessReviewResponse>((resolve) => {
            finishFirst = resolve;
          })
      )
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = new SelfAccessReviewClient({
      transport,
      getSessionGeneration: () => 1,
      wait: async () => {},
    });
    observeRevision(reviews, 'revision-a');

    const answer = reviews.review(request('orders'));
    await Promise.resolve();
    const firstBody = transport.mock.calls[0][0];
    observeRevision(reviews, 'revision-b');
    observeRevision(reviews, 'revision-a');
    finishFirst?.(respond(firstBody, 'revision-a'));

    await expect(answer).resolves.toMatchObject({ decision: 'allowed' });
    expect(transport).toHaveBeenCalledTimes(2);
  });
});

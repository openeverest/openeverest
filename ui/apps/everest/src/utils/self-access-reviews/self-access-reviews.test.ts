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
import type {
  SelfAccessReviewAnswer,
  SelfAccessReviewItem,
  SelfAccessReviewRequest,
  SelfAccessReviewResponse,
} from 'api/self-access-reviews';
import {
  SelfAccessReviewAnswerError,
  SelfAccessReviewContractError,
  SelfAccessReviewSessionError,
} from './self-access-reviews.errors';
import { SelfAccessReviewClient } from './self-access-review-client';
import type {
  OperationReviewRequest,
  SelfAccessReviewClientOptions,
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

const client = (
  transport: SelfAccessReviewTransport,
  options: Partial<SelfAccessReviewClientOptions> = {}
) =>
  new SelfAccessReviewClient({
    transport,
    getSessionGeneration: () => 1,
    wait: async () => {},
    ...options,
  });

const held = () => {
  const responses: ((response: SelfAccessReviewResponse) => void)[] = [];
  const transport = vi.fn<SelfAccessReviewTransport>(
    () =>
      new Promise<SelfAccessReviewResponse>((resolve) => {
        responses.push(resolve);
      })
  );
  return { transport, responses };
};

const request = (name: string, expand?: string): OperationReviewRequest => ({
  operation: 'getInstance',
  params: { cluster: 'main', namespace: 'dev', instance: name },
  expand,
});

describe('SelfAccessReviewClient', () => {
  it('asks equal questions from one task once', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve(respond(body))
    );
    const reviews = client(transport);

    const [first, second] = await Promise.all([
      reviews.review(request('orders')),
      reviews.review({
        operation: 'getInstance',
        params: { instance: 'orders', namespace: 'dev', cluster: 'main' },
      }),
    ]);

    expect(first).toEqual(second);
    expect(transport).toHaveBeenCalledTimes(1);
    expect(transport.mock.calls[0][0].items).toHaveLength(1);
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
    expect(orders).toEqual({ answer: allowed(ids[0]), revision: 'revision-a' });
    expect(customers).toEqual({
      answer: allowed(ids[1]),
      revision: 'revision-a',
    });
  });

  it('splits 257 questions and 5 expand items at the request limits', async () => {
    const calls: SelfAccessReviewItem[][] = [];
    const transport = vi.fn<SelfAccessReviewTransport>((body) => {
      calls.push(body.items);
      return Promise.resolve(respond(body));
    });
    const reviews = client(transport);

    await Promise.all(
      Array.from({ length: 257 }, (_, index) =>
        reviews.review(request(`instance-${index}`))
      )
    );
    await Promise.all(
      Array.from({ length: 5 }, (_, index) =>
        reviews.review(request(`expanded-${index}`, 'namespace'))
      )
    );

    expect(calls.map(({ length }) => length)).toEqual([256, 1, 4, 1]);
  });

  it('answers each chunk on its own, with the revision it carries', async () => {
    const { transport, responses } = held();
    const reviews = client(transport, { maxItems: 1 });

    const orders = reviews.review(request('orders'));
    const customers = reviews.review(request('customers'));
    await Promise.resolve();
    expect(transport).toHaveBeenCalledTimes(2);
    responses[1](respond(transport.mock.calls[1][0], 'revision-b'));

    await expect(customers).resolves.toMatchObject({ revision: 'revision-b' });
    responses[0](respond(transport.mock.calls[0][0], 'revision-a'));
    await expect(orders).resolves.toMatchObject({ revision: 'revision-a' });
  });

  it('does not let a request that never answers hold back the others', async () => {
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockImplementationOnce(() => new Promise(() => {}))
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = client(transport, { requestTimeoutMs: 10 });

    const first = reviews.review(request('orders'));
    await Promise.resolve();
    const second = reviews.review(request('customers'));

    await expect(second).resolves.toMatchObject({
      answer: { decision: 'allowed' },
    });
    await expect(first).rejects.toMatchObject({
      name: 'SelfAccessReviewTimeoutError',
    });
  });

  it('rejects an item-level error with its answer', async () => {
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

    const answer = client(transport).review(request('orders'));

    await expect(answer).rejects.toBeInstanceOf(SelfAccessReviewAnswerError);
    await expect(answer).rejects.toMatchObject({ retryable: true });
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
      answer: { scope: 'none', create: { mode: 'presetOnly' } },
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

  it('publishes the revision of a validated response only', async () => {
    const publishRevision = vi.fn();
    const transport = vi
      .fn<SelfAccessReviewTransport>()
      .mockResolvedValueOnce({ revision: 'revision-b', items: [] })
      .mockImplementation((body) => Promise.resolve(respond(body)));
    const reviews = client(transport, { trackRevision: () => publishRevision });

    await expect(reviews.review(request('orders'))).rejects.toBeInstanceOf(
      SelfAccessReviewContractError
    );
    await reviews.review(request('orders'));

    expect(publishRevision.mock.calls).toEqual([['revision-a']]);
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

  it('discards an answer, and its revision, that arrives after the subject changed', async () => {
    let session = 1;
    const publishRevision = vi.fn();
    const { transport, responses } = held();
    const reviews = client(transport, {
      getSessionGeneration: () => session,
      trackRevision: () => publishRevision,
    });

    const answer = reviews.review(request('orders'));
    await Promise.resolve();
    session = 2;
    responses[0](respond(transport.mock.calls[0][0], 'old-subject'));

    await expect(answer).rejects.toBeInstanceOf(SelfAccessReviewSessionError);
    expect(publishRevision).not.toHaveBeenCalled();
  });

  it('never asks for a subject that is no longer signed in', async () => {
    const transport = vi.fn<SelfAccessReviewTransport>((body) =>
      Promise.resolve(respond(body))
    );
    const reviews = client(transport, { getSessionGeneration: () => 2 });

    await expect(reviews.review(request('orders'), 1)).rejects.toBeInstanceOf(
      SelfAccessReviewSessionError
    );
    expect(transport).not.toHaveBeenCalled();
  });
});

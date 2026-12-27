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
import { AuthorizationRevisionSource } from './authorization-revision-source';

describe('AuthorizationRevisionSource', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('deduplicates the same revision and records revision transitions', () => {
    const source = new AuthorizationRevisionSource();
    const subscriber = vi.fn();
    source.subscribe(subscriber);

    source.updateRevision('revision-a', 'snapshot');
    source.updateRevision('revision-a', 'http-response');
    source.updateRevision('revision-b', 'snapshot');
    source.updateRevision('revision-a', 'snapshot');

    expect(subscriber.mock.calls.map(([snapshot]) => snapshot.version)).toEqual(
      [1, 2, 3]
    );
    expect(source.getSnapshot()).toMatchObject({
      kind: 'known',
      revision: 'revision-a',
    });
  });

  it('publishes invalidation without turning an unknown revision into a change', () => {
    const source = new AuthorizationRevisionSource();
    source.updateRevision('revision-a', 'snapshot');
    const subscriber = vi.fn();
    source.subscribe(subscriber);

    source.invalidate('http-403');
    source.updateRevision('revision-a', 'http-response');

    expect(subscriber.mock.calls).toEqual([
      [
        expect.objectContaining({
          version: 2,
          revisionVersion: 1,
          kind: 'invalidation',
          revision: 'revision-a',
          source: 'http-403',
        }),
      ],
    ]);
  });

  it('treats a response without a revision as no news', () => {
    const source = new AuthorizationRevisionSource();
    source.updateRevision('revision-a', 'snapshot');

    source.updateRevision(undefined, 'snapshot');

    expect(source.getSnapshot()).toMatchObject({ revision: 'revision-a' });
  });

  it('ignores the revision of a request that left before the revision changed', () => {
    const source = new AuthorizationRevisionSource();
    source.updateRevision('revision-a', 'snapshot');
    const sentAtVersion = source.getSnapshot().version;

    source.updateRevision('revision-b', 'http-response');
    source.updateRevision('revision-a', 'review', sentAtVersion);

    expect(source.getSnapshot()).toMatchObject({ revision: 'revision-b' });
  });

  it('does not let a 403 make a later request revision fail compare-and-set', () => {
    const source = new AuthorizationRevisionSource();
    source.updateRevision('revision-a', 'snapshot');
    const sentAtRevisionVersion = source.getSnapshot().revisionVersion;

    source.invalidate('http-403', 'get:/forbidden:revision-a');
    source.updateRevision('revision-b', 'http-response', sentAtRevisionVersion);

    expect(source.getSnapshot()).toMatchObject({
      kind: 'known',
      revision: 'revision-b',
    });
  });

  it('reports subscriber failures without failing the producer', () => {
    const source = new AuthorizationRevisionSource();
    const error = new Error('subscriber failed');
    const reportError = vi.fn();
    vi.stubGlobal('reportError', reportError);
    const next = vi.fn();
    source.subscribe(() => {
      throw error;
    });
    source.subscribe(next);

    expect(() => source.updateRevision('revision-a', 'snapshot')).not.toThrow();
    expect(reportError).toHaveBeenCalledWith(error);
    expect(next).toHaveBeenCalledOnce();
  });
});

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

import { describe, expect, it, vi } from 'vitest';
import { AuthorizationRevisionSource } from './authorization-revision-source';

describe('AuthorizationRevisionSource', () => {
  it('deduplicates the same revision and records revision transitions', () => {
    const source = new AuthorizationRevisionSource();
    const subscriber = vi.fn();
    source.subscribe(subscriber);

    source.updateRevision('revision-a', 'event-stream');
    source.updateRevision('revision-a', 'http-response');
    source.updateRevision('revision-b', 'event-stream');
    source.updateRevision('revision-a', 'fallback-poll');

    expect(subscriber.mock.calls.map(([snapshot]) => snapshot.version)).toEqual(
      [1, 2, 3]
    );
    expect(source.getSnapshot()).toMatchObject({
      version: 3,
      kind: 'revision',
      revision: 'revision-a',
      source: 'fallback-poll',
    });
  });

  it('publishes invalidation without turning an unknown revision into a change', () => {
    const source = new AuthorizationRevisionSource();
    source.updateRevision('revision-a', 'event-stream');
    const subscriber = vi.fn();
    source.subscribe(subscriber);

    source.invalidate('http-403');

    expect(subscriber).toHaveBeenCalledWith({
      version: 2,
      kind: 'invalidation',
      revision: 'revision-a',
      source: 'http-403',
    });
  });

  it('represents a lost known revision as unknown', () => {
    const source = new AuthorizationRevisionSource();
    source.updateRevision('revision-a', 'event-stream');

    source.updateRevision(undefined, 'fallback-poll');

    expect(source.getSnapshot()).toEqual({
      version: 2,
      kind: 'revision',
      revision: undefined,
      source: 'fallback-poll',
    });
  });
});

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
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('deduplicates the same revision and records revision transitions', () => {
    const source = new AuthorizationRevisionSource();
    const subscriber = vi.fn();
    source.setConsumer(subscriber);

    source.updateRevision('revision-a', 'snapshot');
    source.updateRevision('revision-a', 'http-response');
    source.updateRevision('revision-b', 'snapshot');
    source.updateRevision('revision-a', 'snapshot');

    expect(subscriber.mock.calls.map(([snapshot]) => snapshot.version)).toEqual(
      [1, 2, 3]
    );
    expect(source.getSnapshot()).toMatchObject({
      version: 3,
      kind: 'known',
      revision: 'revision-a',
      source: 'snapshot',
    });
  });

  it('publishes invalidation without turning an unknown revision into a change', () => {
    const source = new AuthorizationRevisionSource();
    source.updateRevision('revision-a', 'snapshot');
    const subscriber = vi.fn();
    source.setConsumer(subscriber);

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
    source.updateRevision('revision-a', 'snapshot');

    source.updateRevision(undefined, 'snapshot');

    expect(source.getSnapshot()).toEqual({
      version: 1,
      kind: 'known',
      revision: 'revision-a',
      source: 'snapshot',
    });
  });

  it('rejects multiple consumers', () => {
    const source = new AuthorizationRevisionSource();
    source.setConsumer(vi.fn());

    expect(() => source.setConsumer(vi.fn())).toThrow('already has a consumer');
  });

  it('reports consumer failures without failing the producer', () => {
    const source = new AuthorizationRevisionSource();
    const error = new Error('consumer failed');
    const reportError = vi.fn();
    vi.stubGlobal('reportError', reportError);
    source.setConsumer(() => {
      throw error;
    });

    expect(() => source.updateRevision('revision-a', 'snapshot')).not.toThrow();
    expect(reportError).toHaveBeenCalledWith(error);
  });

  it('coalesces header changes into at most one event per five seconds', () => {
    vi.useFakeTimers();
    const source = new AuthorizationRevisionSource();
    const consumer = vi.fn();
    source.setConsumer(consumer);

    source.updateRevision('revision-a', 'http-response');
    source.updateRevision('revision-b', 'http-response');
    source.updateRevision('revision-c', 'http-response');

    expect(consumer).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(5_000);

    expect(consumer).toHaveBeenCalledTimes(2);
    expect(source.getSnapshot()).toMatchObject({ revision: 'revision-c' });
  });

  it('lets an unchanged snapshot cancel a pending header change', () => {
    vi.useFakeTimers();
    const source = new AuthorizationRevisionSource();
    const consumer = vi.fn();
    source.setConsumer(consumer);

    source.updateRevision('revision-a', 'http-response');
    source.updateRevision('revision-b', 'http-response');
    source.updateRevision('revision-a', 'snapshot');
    vi.advanceTimersByTime(5_000);

    expect(consumer).toHaveBeenCalledTimes(1);
    expect(source.getSnapshot()).toMatchObject({ revision: 'revision-a' });
  });

  it('clears pending headers when the authorization session resets', () => {
    vi.useFakeTimers();
    const source = new AuthorizationRevisionSource();
    const consumer = vi.fn();
    source.setConsumer(consumer);

    source.updateRevision('revision-a', 'http-response');
    source.updateRevision('revision-b', 'http-response');
    source.reset('session');
    vi.advanceTimersByTime(5_000);

    expect(consumer).toHaveBeenCalledTimes(2);
    expect(source.getSnapshot()).toEqual({
      version: 2,
      kind: 'unknown',
      source: 'session',
    });
  });

  it('notifies passive subscribers without replacing the scheduler consumer', () => {
    const source = new AuthorizationRevisionSource();
    const consumer = vi.fn();
    const observer = vi.fn();
    source.setConsumer(consumer);
    source.subscribe(observer);

    source.updateRevision('revision-a', 'snapshot');

    expect(consumer).toHaveBeenCalledOnce();
    expect(observer).toHaveBeenCalledOnce();
  });
});

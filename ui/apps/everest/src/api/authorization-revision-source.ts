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

export type AuthorizationRevisionChangeSource =
  | 'http-response'
  | 'event-stream'
  | 'fallback-poll'
  | 'http-403'
  | 'browser-focus'
  | 'browser-online';

export interface AuthorizationRevisionSnapshot {
  readonly version: number;
  readonly kind: 'revision' | 'invalidation';
  readonly revision?: string;
  readonly source?: AuthorizationRevisionChangeSource;
}

type AuthorizationRevisionSubscriber = (
  snapshot: AuthorizationRevisionSnapshot
) => void;

export class AuthorizationRevisionSource {
  private snapshot: AuthorizationRevisionSnapshot = {
    version: 0,
    kind: 'revision',
  };
  private readonly subscribers = new Set<AuthorizationRevisionSubscriber>();

  getSnapshot = (): AuthorizationRevisionSnapshot => this.snapshot;

  subscribe = (subscriber: AuthorizationRevisionSubscriber) => {
    this.subscribers.add(subscriber);
    return () => this.subscribers.delete(subscriber);
  };

  updateRevision = (
    revision: string | undefined,
    source: AuthorizationRevisionChangeSource
  ) => {
    if (this.snapshot.revision === revision) {
      return;
    }
    this.publish({ ...this.nextSnapshot(source, 'revision'), revision });
  };

  invalidate = (source: AuthorizationRevisionChangeSource) => {
    this.publish(this.nextSnapshot(source, 'invalidation'));
  };

  private nextSnapshot = (
    source: AuthorizationRevisionChangeSource,
    kind: AuthorizationRevisionSnapshot['kind']
  ): AuthorizationRevisionSnapshot => ({
    version: this.snapshot.version + 1,
    kind,
    revision: this.snapshot.revision,
    source,
  });

  private publish = (snapshot: AuthorizationRevisionSnapshot) => {
    this.snapshot = snapshot;
    this.subscribers.forEach((subscriber) => subscriber(snapshot));
  };
}

const authorizationRevisionSource = new AuthorizationRevisionSource();

export const getAuthorizationRevisionSnapshot =
  authorizationRevisionSource.getSnapshot;

export const subscribeAuthorizationRevision =
  authorizationRevisionSource.subscribe;

export const invalidateAuthorizationReviews = (
  source: AuthorizationRevisionChangeSource = 'http-403'
) => authorizationRevisionSource.invalidate(source);

export const updateAuthorizationReviewRevision = (
  revision: string | undefined,
  source: AuthorizationRevisionChangeSource = 'http-response'
) => authorizationRevisionSource.updateRevision(revision, source);

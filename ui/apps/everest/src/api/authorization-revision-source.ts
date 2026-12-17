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
  | 'review'
  | 'snapshot'
  | 'http-403'
  | 'periodic'
  | 'session';

export interface AuthorizationRevisionSnapshot {
  readonly version: number;
  readonly kind: 'known' | 'unknown' | 'invalidation';
  readonly revision?: string;
  readonly source?: AuthorizationRevisionChangeSource;
  readonly revisionVersion: number;
  readonly invalidationKey?: string;
}

type AuthorizationRevisionSubscriber = (
  snapshot: AuthorizationRevisionSnapshot
) => void;

// Holds the latest revision the server reported for the signed-in subject.
// It decides nothing: when to revalidate is the review revalidation's job.
export class AuthorizationRevisionSource {
  private snapshot: AuthorizationRevisionSnapshot = {
    version: 0,
    revisionVersion: 0,
    kind: 'unknown',
  };
  private subscribers = new Set<AuthorizationRevisionSubscriber>();

  getSnapshot = (): AuthorizationRevisionSnapshot => this.snapshot;

  subscribe = (subscriber: AuthorizationRevisionSubscriber) => {
    this.subscribers.add(subscriber);
    return () => {
      this.subscribers.delete(subscriber);
    };
  };

  // `sentAtVersion` is the snapshot version when the request left: a response
  // to a request that left before the revision last changed is stale and says
  // nothing about the current revision (spec 013 §4.10).
  updateRevision = (
    revision: string | undefined,
    source: AuthorizationRevisionChangeSource,
    sentAtRevisionVersion?: number
  ) => {
    if (
      revision === undefined ||
      (sentAtRevisionVersion !== undefined &&
        sentAtRevisionVersion !== this.snapshot.revisionVersion)
    ) {
      return;
    }
    if (this.snapshot.revision === revision) {
      return;
    }
    this.publish({
      version: this.snapshot.version + 1,
      revisionVersion: this.snapshot.revisionVersion + 1,
      kind: 'known',
      revision,
      source,
    });
  };

  invalidate = (
    source: AuthorizationRevisionChangeSource,
    invalidationKey?: string
  ) => {
    this.publish({
      version: this.snapshot.version + 1,
      revisionVersion: this.snapshot.revisionVersion,
      kind: 'invalidation',
      revision: this.snapshot.revision,
      source,
      invalidationKey,
    });
  };

  reset = (source: AuthorizationRevisionChangeSource = 'session') => {
    this.publish({
      version: this.snapshot.version + 1,
      revisionVersion: this.snapshot.revisionVersion + 1,
      kind: 'unknown',
      source,
    });
  };

  private publish = (snapshot: AuthorizationRevisionSnapshot) => {
    this.snapshot = snapshot;
    this.subscribers.forEach((subscriber) => {
      try {
        subscriber(snapshot);
      } catch (error) {
        reportSubscriberError(error);
      }
    });
  };
}

const reportSubscriberError = (error: unknown) => {
  const reportError = globalThis.reportError;
  if (typeof reportError === 'function') {
    reportError(error);
  } else {
    queueMicrotask(() => {
      throw error;
    });
  }
};

const authorizationRevisionSource = new AuthorizationRevisionSource();

export const getAuthorizationRevisionSnapshot =
  authorizationRevisionSource.getSnapshot;

export const subscribeAuthorizationRevision =
  authorizationRevisionSource.subscribe;

export const resetAuthorizationRevision = authorizationRevisionSource.reset;

export const invalidateAuthorizationReviews = (
  source: AuthorizationRevisionChangeSource = 'http-403',
  invalidationKey?: string
) => authorizationRevisionSource.invalidate(source, invalidationKey);

export const updateAuthorizationReviewRevision = (
  revision: string | undefined,
  source: AuthorizationRevisionChangeSource = 'http-response',
  sentAtVersion?: number
) =>
  authorizationRevisionSource.updateRevision(revision, source, sentAtVersion);

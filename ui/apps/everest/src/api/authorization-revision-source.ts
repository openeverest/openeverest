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
  | 'session';

export interface AuthorizationRevisionSnapshot {
  readonly version: number;
  readonly kind: 'known' | 'unknown' | 'invalidation';
  readonly revision?: string;
  readonly source?: AuthorizationRevisionChangeSource;
}

type AuthorizationRevisionSubscriber = (
  snapshot: AuthorizationRevisionSnapshot
) => void;

export class AuthorizationRevisionSource {
  private snapshot: AuthorizationRevisionSnapshot = {
    version: 0,
    kind: 'unknown',
  };
  private consumer: AuthorizationRevisionSubscriber | null = null;
  private subscribers = new Set<() => void>();
  private headerCooldownTimer: ReturnType<typeof setTimeout> | undefined;
  private pendingHeaderRevision: string | undefined;

  getSnapshot = (): AuthorizationRevisionSnapshot => this.snapshot;

  setConsumer = (consumer: AuthorizationRevisionSubscriber) => {
    if (this.consumer !== null) {
      throw new Error('AuthorizationRevisionSource already has a consumer');
    }
    this.consumer = consumer;
    return () => {
      if (this.consumer === consumer) {
        this.consumer = null;
      }
    };
  };

  subscribe = (subscriber: () => void) => {
    this.subscribers.add(subscriber);
    return () => this.subscribers.delete(subscriber);
  };

  updateRevision = (
    revision: string | undefined,
    source: AuthorizationRevisionChangeSource
  ) => {
    if (revision === undefined) {
      return;
    }
    if (this.snapshot.kind === 'known' && this.snapshot.revision === revision) {
      if (
        source === 'http-response' &&
        this.pendingHeaderRevision === revision
      ) {
        this.pendingHeaderRevision = undefined;
      }
      if (source !== 'http-response') {
        this.pendingHeaderRevision = undefined;
      }
      return;
    }
    if (source !== 'http-response' || this.headerCooldownTimer === undefined) {
      if (source !== 'http-response') {
        this.pendingHeaderRevision = undefined;
      }
      this.publishKnownRevision(revision, source);
      return;
    }
    this.pendingHeaderRevision = revision;
  };

  invalidate = (source: AuthorizationRevisionChangeSource) => {
    this.publish(this.nextSnapshot(source, 'invalidation'));
  };

  reset = (source: AuthorizationRevisionChangeSource = 'session') => {
    if (this.headerCooldownTimer !== undefined) {
      clearTimeout(this.headerCooldownTimer);
      this.headerCooldownTimer = undefined;
    }
    this.pendingHeaderRevision = undefined;
    this.publish({
      version: this.snapshot.version + 1,
      kind: 'unknown',
      source,
    });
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

  private publishKnownRevision = (
    revision: string,
    source: AuthorizationRevisionChangeSource
  ) => {
    this.publish({ ...this.nextSnapshot(source, 'known'), revision });
    if (source === 'http-response') {
      this.startHeaderCooldown();
    }
  };

  private startHeaderCooldown = () => {
    this.headerCooldownTimer = setTimeout(() => {
      this.headerCooldownTimer = undefined;
      const pending = this.pendingHeaderRevision;
      this.pendingHeaderRevision = undefined;
      if (pending !== undefined && pending !== this.snapshot.revision) {
        this.publishKnownRevision(pending, 'http-response');
      }
    }, 5_000);
  };

  private publish = (snapshot: AuthorizationRevisionSnapshot) => {
    this.snapshot = snapshot;
    [this.consumer, ...this.subscribers].forEach((subscriber) =>
      this.notifySubscriber(subscriber, snapshot)
    );
  };

  private notifySubscriber = (
    subscriber: AuthorizationRevisionSubscriber | (() => void) | null,
    snapshot: AuthorizationRevisionSnapshot
  ) => {
    try {
      subscriber?.(snapshot);
    } catch (error) {
      const reportError = globalThis.reportError;
      if (typeof reportError === 'function') {
        reportError(error);
      } else {
        queueMicrotask(() => {
          throw error;
        });
      }
    }
  };
}

const authorizationRevisionSource = new AuthorizationRevisionSource();

export const getAuthorizationRevisionSnapshot =
  authorizationRevisionSource.getSnapshot;

export const setAuthorizationRevisionConsumer =
  authorizationRevisionSource.setConsumer;

export const subscribeAuthorizationRevision =
  authorizationRevisionSource.subscribe;

export const resetAuthorizationRevision = authorizationRevisionSource.reset;

export const invalidateAuthorizationReviews = (
  source: AuthorizationRevisionChangeSource = 'http-403'
) => authorizationRevisionSource.invalidate(source);

export const updateAuthorizationReviewRevision = (
  revision: string | undefined,
  source: AuthorizationRevisionChangeSource = 'http-response'
) => authorizationRevisionSource.updateRevision(revision, source);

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

export type AuthorizationReviewEvent =
  | {
      type: 'invalidate';
      source: 'http-403' | 'fallback-poll';
    }
  | {
      type: 'revision';
      revision: string;
      source: 'http-response' | 'event-stream';
    };

type AuthorizationReviewEventSubscriber = (
  event: AuthorizationReviewEvent
) => void;

const subscribers = new Set<AuthorizationReviewEventSubscriber>();

export const subscribeAuthorizationReviewEvents = (
  subscriber: AuthorizationReviewEventSubscriber
) => {
  subscribers.add(subscriber);
  return () => subscribers.delete(subscriber);
};

const publishAuthorizationReviewEvent = (event: AuthorizationReviewEvent) => {
  subscribers.forEach((subscriber) => subscriber(event));
};

export const invalidateAuthorizationReviews = (
  source: Extract<
    AuthorizationReviewEvent,
    { type: 'invalidate' }
  >['source'] = 'http-403'
) => {
  publishAuthorizationReviewEvent({ type: 'invalidate', source });
};

export const updateAuthorizationReviewRevision = (
  revision: string,
  source: Extract<
    AuthorizationReviewEvent,
    { type: 'revision' }
  >['source'] = 'http-response'
) => {
  publishAuthorizationReviewEvent({ type: 'revision', revision, source });
};

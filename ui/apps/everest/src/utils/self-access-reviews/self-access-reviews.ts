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

import {
  getAuthorizationRevisionSnapshot,
  invalidateAuthorizationReviews,
  setAuthorizationRevisionConsumer,
} from 'api/authorization-revision-source';
import { createSelfAccessReview } from 'api/self-access-reviews';
import type { SelfAccessReviewAnswer } from 'api/self-access-reviews';
import {
  getAuthorizationSessionGeneration,
  subscribeAuthorizationSession,
} from 'api/session-token';
import { SelfAccessReviewClient } from './self-access-review-client';
import type { OperationReviewRequest } from './self-access-reviews.types';

export const selfAccessReviewClient = new SelfAccessReviewClient({
  transport: createSelfAccessReview,
  getSessionGeneration: getAuthorizationSessionGeneration,
});
let pendingAuthorizationSnapshot = getAuthorizationRevisionSnapshot();
const publishAuthorizationSnapshot = () => {
  selfAccessReviewClient.observeAuthorizationRevision(
    pendingAuthorizationSnapshot
  );
};
setAuthorizationRevisionConsumer((snapshot) => {
  pendingAuthorizationSnapshot = snapshot;
  if (typeof document === 'undefined' || !document.hidden) {
    publishAuthorizationSnapshot();
  }
});
subscribeAuthorizationSession(selfAccessReviewClient.observeSessionGeneration);
if (typeof window !== 'undefined') {
  selfAccessReviewClient.observeAuthorizationRevision(
    pendingAuthorizationSnapshot
  );
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) {
      publishAuthorizationSnapshot();
    }
  });
  window.addEventListener('focus', () =>
    invalidateAuthorizationReviews('browser-focus')
  );
  window.addEventListener('online', () =>
    invalidateAuthorizationReviews('browser-online')
  );
}

export const reviewOperation = (
  request: OperationReviewRequest
): Promise<SelfAccessReviewAnswer> => selfAccessReviewClient.review(request);

export const invalidateSelfAccessReviews = () =>
  selfAccessReviewClient.invalidate();

export const selfAccessReviewSessionVersion =
  selfAccessReviewClient.getSessionVersion;

export const selfAccessReviewCacheVersion =
  selfAccessReviewClient.getCacheVersion;

export const subscribeSelfAccessReviewSession =
  selfAccessReviewClient.subscribeSession;

export const subscribeSelfAccessReviewCache =
  selfAccessReviewClient.subscribeCache;

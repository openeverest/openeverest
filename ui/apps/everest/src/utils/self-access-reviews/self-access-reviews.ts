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
  updateAuthorizationReviewRevision,
} from 'api/authorization-revision-source';
import { observeAuthorizationReviewActivity } from 'api/authorization-revision-sync';
import { createSelfAccessReview } from 'api/self-access-reviews';
import { getAuthorizationSessionGeneration } from 'api/session-token';
import { SelfAccessReviewClient } from './self-access-review-client';

const selfAccessReviewClient = new SelfAccessReviewClient({
  transport: createSelfAccessReview,
  getSessionGeneration: getAuthorizationSessionGeneration,
  getRevision: () => getAuthorizationRevisionSnapshot().revision,
  trackRevision: () => {
    const { revisionVersion } = getAuthorizationRevisionSnapshot();
    return (revision) => {
      observeAuthorizationReviewActivity();
      updateAuthorizationReviewRevision(revision, 'review', revisionVersion);
    };
  },
});

export const reviewOperationResult = selfAccessReviewClient.review;

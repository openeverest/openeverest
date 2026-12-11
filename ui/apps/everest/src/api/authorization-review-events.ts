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

const subscribers = new Set<() => void>();
const revisionSubscribers = new Set<(revision: string) => void>();

export const subscribeAuthorizationReviewInvalidation = (
  callback: () => void
) => {
  subscribers.add(callback);
  return () => subscribers.delete(callback);
};

export const invalidateAuthorizationReviews = () => {
  subscribers.forEach((subscriber) => subscriber());
};

export const subscribeAuthorizationReviewRevision = (
  callback: (revision: string) => void
) => {
  revisionSubscribers.add(callback);
  return () => revisionSubscribers.delete(callback);
};

export const updateAuthorizationReviewRevision = (revision: string) => {
  revisionSubscribers.forEach((subscriber) => subscriber(revision));
};

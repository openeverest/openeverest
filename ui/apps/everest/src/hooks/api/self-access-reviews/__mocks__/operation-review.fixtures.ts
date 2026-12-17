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

import type { SelfAccessReviewAnswer } from 'api/self-access-reviews';
import { toOperationReview } from '../useOperationReview';
import type { OperationReview } from '../useOperationReview';

// Reviews as the facade maps real answers, for mocking useOperationReview.
// The server answers a review that binds every param of the operation's object
// with a decision, and one that leaves such a param unbound, such as a list or
// a create with no name, with a scope (spec 013 §4.10). Pick the kind the
// mocked request really gets.

type Decision = NonNullable<SelfAccessReviewAnswer['decision']>;
type Scope = NonNullable<SelfAccessReviewAnswer['scope']>;
type AnswerDetails = Omit<SelfAccessReviewAnswer, 'id' | 'decision' | 'scope'>;

const answered = (answer: SelfAccessReviewAnswer): OperationReview =>
  toOperationReview({ state: 'answered', answer, isRevalidating: false }, () =>
    Promise.resolve(answer)
  );

export const decisionReview = (
  decision: Decision,
  details: AnswerDetails = {}
): OperationReview => answered({ id: 'review', decision, ...details });

export const scopeReview = (
  scope: Scope,
  details: AnswerDetails = {}
): OperationReview => answered({ id: 'review', scope, ...details });

export const loadingReview = (): OperationReview =>
  toOperationReview({ state: 'loading' }, () =>
    Promise.reject(new Error('the review is still loading'))
  );

export const failedReview = (): OperationReview =>
  toOperationReview(
    { state: 'error', error: new Error('review unavailable') },
    () => Promise.reject(new Error('review unavailable'))
  );

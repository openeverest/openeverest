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
import { SelfAccessReviewAnswerError } from 'utils/self-access-reviews/self-access-reviews.errors';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import {
  useFreshSelfAccessReview,
  useSelfAccessReview,
  useSelfAccessReviews,
  type SelfAccessReviewState,
} from './useSelfAccessReview';

interface UseOperationReviewOptions {
  enabled?: boolean;
}

export type OperationReviewAnswerKind = 'none' | 'decision' | 'scope';

export interface OperationReview {
  state: SelfAccessReviewState['state'];
  answerKind: OperationReviewAnswerKind;
  // The answer in effect: fresh, or stale while it is revalidated.
  answer?: SelfAccessReviewAnswer;
  decision?: NonNullable<SelfAccessReviewAnswer['decision']>;
  scope?: NonNullable<SelfAccessReviewAnswer['scope']>;
  // How a createInstance scope lets the caller create, as its own answer.
  createMode?: NonNullable<SelfAccessReviewAnswer['create']>['mode'];
  isAllowed: boolean;
  canOpenForm: boolean;
  isDenied: boolean;
  isConditional: boolean;
  isLoading: boolean;
  isRevalidating: boolean;
  isError: boolean;
  // The review failed, or its revalidation did while the stale answer stays.
  error?: Error;
  answerError?: NonNullable<SelfAccessReviewAnswer['error']>;
  // Asks the server again; call it before opening a multi-step flow.
  ensureFresh: () => Promise<SelfAccessReviewAnswer>;
}

// Whether the operation is available, whichever kind of answer the server
// gave: a review that leaves a param of the operation's object unbound, such
// as a list or a create with no name, gets a scope and never a decision. Use
// it for reads and for opening a flow; an immediate action on a bound object
// needs isAllowed.
export const isOperationReviewAvailable = (review: OperationReview) =>
  review.canOpenForm || review.scope === 'all' || review.scope === 'some';

// A createInstance scope says how the caller may create: its create mode
// enables a flow, from a preset only included, even on a none scope.
export const isOperationCreateAvailable = (review: OperationReview) =>
  review.createMode === undefined
    ? isOperationReviewAvailable(review)
    : review.createMode !== 'none';

export const isOperationCreateDenied = (review: OperationReview) =>
  review.isDenied || review.createMode === 'none';

// A none scope without a create mode breaks the contract, so it is unknown.
export const isOperationCreateUnknown = (review: OperationReview) =>
  review.isError ||
  (review.answerKind === 'scope' &&
    review.scope === 'none' &&
    review.createMode === undefined);

export const toOperationReview = (
  review: SelfAccessReviewState,
  ensureFresh: () => Promise<SelfAccessReviewAnswer>
): OperationReview => {
  const answer = review.state === 'answered' ? review.answer : undefined;
  const error =
    review.state === 'error'
      ? review.error
      : review.state === 'answered'
        ? review.revalidationError
        : undefined;
  const decision = answer?.decision;
  const isConditional = decision === 'conditional';

  return {
    state: review.state,
    answerKind:
      decision !== undefined
        ? 'decision'
        : answer?.scope !== undefined
          ? 'scope'
          : 'none',
    answer,
    decision,
    scope: answer?.scope,
    createMode: answer?.create?.mode,
    isAllowed: decision === 'allowed',
    canOpenForm: decision === 'allowed' || isConditional,
    isDenied: decision === 'denied',
    isConditional,
    isLoading: review.state === 'loading',
    isRevalidating: review.state === 'answered' && review.isRevalidating,
    isError: review.state === 'error',
    error,
    answerError:
      review.state === 'error' &&
      review.error instanceof SelfAccessReviewAnswerError
        ? review.error.answer.error
        : undefined,
    ensureFresh,
  };
};

export const useOperationReview = (
  request: OperationReviewRequest,
  { enabled = true }: UseOperationReviewOptions = {}
): OperationReview => {
  const review = useSelfAccessReview(request, enabled);
  const fresh = useFreshSelfAccessReview();
  return toOperationReview(review, () => fresh(request));
};

export const useOperationReviews = (
  requests: OperationReviewRequest[],
  { enabled = true }: UseOperationReviewOptions = {}
): OperationReview[] => {
  const reviews = useSelfAccessReviews(requests, enabled);
  const fresh = useFreshSelfAccessReview();
  return reviews.map((review, index) =>
    toOperationReview(review, () => fresh(requests[index]))
  );
};

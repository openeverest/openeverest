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

export const useOperationReview = (
  request: OperationReviewRequest,
  { enabled = true }: UseOperationReviewOptions = {}
): OperationReview => {
  const review = useSelfAccessReview(request, enabled);
  const fresh = useFreshSelfAccessReview();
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
    ensureFresh: () => fresh(request),
  };
};

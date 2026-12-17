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
import type { OperationReview } from './useOperationReview';
import type { SelfAccessReviewState } from './useSelfAccessReview';

// Maps a review's state to what consumers act on. Kept apart from the hooks
// so test fixtures map answers exactly as the facade does.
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

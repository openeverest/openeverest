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
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import { useSelfAccessReview } from './useSelfAccessReview';

interface UseOperationReviewOptions {
  enabled?: boolean;
}

export type OperationReviewAnswerKind = 'none' | 'decision' | 'scope';

export interface OperationReview {
  state: 'idle' | 'loading' | 'revalidating' | 'authoritative' | 'error';
  answerKind: OperationReviewAnswerKind;
  answer?: SelfAccessReviewAnswer;
  previousAnswer?: SelfAccessReviewAnswer;
  effectiveAnswer?: SelfAccessReviewAnswer;
  decision?: NonNullable<SelfAccessReviewAnswer['decision']>;
  scope?: NonNullable<SelfAccessReviewAnswer['scope']>;
  isAllowed: boolean;
  canOpenForm: boolean;
  isDenied: boolean;
  isConditional: boolean;
  isLoading: boolean;
  isRevalidating: boolean;
  isError: boolean;
  transportError?: Error;
  answerError?: SelfAccessReviewAnswer['error'];
}

export const useOperationReview = (
  request: OperationReviewRequest,
  { enabled = true }: UseOperationReviewOptions = {}
): OperationReview => {
  const review = useSelfAccessReview(request, enabled);
  const answer = review.state === 'authoritative' ? review.answer : undefined;
  const previousAnswer =
    review.state === 'revalidating' || review.state === 'error'
      ? review.previousAnswer
      : undefined;
  const effectiveAnswer =
    review.state === 'revalidating' ? previousAnswer : answer;
  const answerKind: OperationReviewAnswerKind =
    effectiveAnswer?.decision !== undefined
      ? 'decision'
      : effectiveAnswer?.scope !== undefined
        ? 'scope'
        : 'none';
  const decision = effectiveAnswer?.decision;
  const scope = effectiveAnswer?.scope;
  const answerError = effectiveAnswer?.error;
  const state = decision === 'error' ? 'error' : review.state;
  const isConditional = decision === 'conditional';

  return {
    state,
    answerKind,
    answer,
    previousAnswer,
    effectiveAnswer,
    decision,
    scope,
    isAllowed: decision === 'allowed',
    canOpenForm: decision === 'allowed' || isConditional,
    isDenied: decision === 'denied',
    isConditional,
    isLoading: state === 'loading',
    isRevalidating: state === 'revalidating',
    isError: state === 'error',
    transportError: review.state === 'error' ? review.error : undefined,
    answerError: decision === 'error' ? answerError : undefined,
  };
};

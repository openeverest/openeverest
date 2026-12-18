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

import { useMutation } from '@tanstack/react-query';
import type { OperationReview } from './useOperationReview';
import { toOperationReview } from './operation-review.utils';

type ReviewPreflightSuccess = (freshReviews: OperationReview[]) => void;
type SingleReviewPreflightSuccess = (freshReview: OperationReview) => void;

export const useOperationReviewsPreflight = (reviews: OperationReview[]) => {
  const mutation = useMutation({
    mutationFn: () =>
      Promise.all(
        reviews.map(async (review) => {
          const answer = await review.ensureFresh();
          return toOperationReview(
            { state: 'answered', answer, isRevalidating: false },
            async () => answer
          );
        })
      ),
  });

  return {
    preflight: (onSuccess: ReviewPreflightSuccess) =>
      mutation.mutate(undefined, { onSuccess }),
    isPreflighting: mutation.isPending,
    preflightError: mutation.error,
  };
};

export const useOperationReviewPreflight = (review: OperationReview) => {
  const reviewsPreflight = useOperationReviewsPreflight([review]);

  return {
    preflight: (onSuccess: SingleReviewPreflightSuccess) =>
      reviewsPreflight.preflight(([freshReview]) => onSuccess(freshReview)),
    isPreflighting: reviewsPreflight.isPreflighting,
    preflightError: reviewsPreflight.preflightError,
  };
};

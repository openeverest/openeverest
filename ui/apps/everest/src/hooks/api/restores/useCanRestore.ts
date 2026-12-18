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

import { useOperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import { useOperationReviewPreflight } from 'hooks/api/self-access-reviews/useOperationReviewPreflight';
import { useClusterName } from 'hooks/api/useClusterName';

// Reviews an in-place restore from the instance's own data. The operation owns
// the compound restore/create and backup/read requirements.
export const useCanRestore = (namespace: string, instanceName: string) => {
  const cluster = useClusterName();
  const review = useOperationReview(
    {
      operation: 'createRestore',
      params: {
        cluster,
        namespace,
        instance: instanceName,
        sourceInstance: instanceName,
      },
    },
    { enabled: Boolean(namespace && instanceName) }
  );

  const reviewPreflight = useOperationReviewPreflight(review);

  return {
    canRestore: review.isAllowed,
    preflight: (onAvailable: () => void) =>
      reviewPreflight.preflight((freshReview) => {
        if (freshReview.isAllowed) {
          onAvailable();
        }
      }),
    isPreflighting: reviewPreflight.isPreflighting,
    preflightError: reviewPreflight.preflightError,
  };
};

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

import { useOperationReviews } from 'hooks/api/self-access-reviews/useOperationReview';
import { useOperationReviewsPreflight } from 'hooks/api/self-access-reviews/useOperationReviewPreflight';
import { useClusterName } from 'hooks/api/useClusterName';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';

interface CanCreateClusterFromBackupOptions {
  hasSchedules?: boolean;
  monitoringDestinations?: string[];
}

const BACKUP_STORAGES_FIELD = 'spec.backup.storages';
const NO_DESTINATIONS: string[] = [];

const canCreateFromReviews = (
  reviews: ReturnType<typeof useOperationReviews>,
  hasSchedules: boolean | undefined
) => {
  const [review, ...destinationReviews] = reviews;
  const canReadDestinations = destinationReviews.every(
    (destinationReview) => destinationReview.isAllowed
  );
  const hasSchedulableName = !review.answer?.conditions?.some(
    (condition) =>
      condition.field === BACKUP_STORAGES_FIELD && condition.scope === 'none'
  );

  return (
    canReadDestinations &&
    review.answerKind === 'scope' &&
    (review.scope === 'all' || review.scope === 'some') &&
    (!hasSchedules || hasSchedulableName)
  );
};

// A clone form has no target name yet, so the review answers a scope. `some`
// means the user may choose a name the selected operation can authorize.
export const useCanCreateClusterFromBackup = (
  namespace: string,
  instanceName: string,
  options: CanCreateClusterFromBackupOptions = {}
) => {
  const cluster = useClusterName();
  const monitoringDestinations =
    options.monitoringDestinations ?? NO_DESTINATIONS;
  const requests: OperationReviewRequest[] = [
    {
      operation: 'createInstance',
      params: {
        cluster,
        namespace,
        sourceInstance: instanceName,
      },
    },
    ...monitoringDestinations.map<OperationReviewRequest>((name) => ({
      operation: 'getMonitoringDestination',
      params: { cluster, namespace, name },
    })),
  ];
  const reviews = useOperationReviews(requests, {
    enabled: Boolean(namespace && instanceName),
  });
  const reviewPreflight = useOperationReviewsPreflight(reviews);

  return {
    canCreateClusterFromBackup: canCreateFromReviews(
      reviews,
      options.hasSchedules
    ),
    preflight: (onAvailable: () => void) =>
      reviewPreflight.preflight((freshReviews) => {
        if (canCreateFromReviews(freshReviews, options.hasSchedules)) {
          onAvailable();
        }
      }),
    isPreflighting: reviewPreflight.isPreflighting,
    preflightError: reviewPreflight.preflightError,
  };
};

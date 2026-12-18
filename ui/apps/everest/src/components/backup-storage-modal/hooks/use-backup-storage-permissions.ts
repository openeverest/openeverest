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
  isOperationReviewAvailable,
  useOperationReview,
} from 'hooks/api/self-access-reviews/useOperationReview';
import { useNamespaceOperationReviews } from 'hooks/api/self-access-reviews/useNamespaceOperationReviews';
import { useOperationReviewsPreflight } from 'hooks/api/self-access-reviews/useOperationReviewPreflight';
import { useClusterName } from 'hooks/api/useClusterName';
import { BackupStoragePermissions } from '../backup-storage-modal.types';

// Adding a storage needs its class, so a user who can't read storage classes
// adds none. Secret permissions are checked by the form.
export const useBackupStoragePermissions = (): BackupStoragePermissions => {
  const cluster = useClusterName();
  const createReview = useNamespaceOperationReviews(
    (reviewCluster, namespace) => ({
      operation: 'createBackupStorage',
      params: { cluster: reviewCluster, namespace },
    })
  );
  const classesReview = useOperationReview({
    operation: 'listBackupStorageClasses',
    params: { cluster },
  });
  const canReadClasses =
    isOperationReviewAvailable(classesReview) || classesReview.isError;
  const reviewPreflight = useOperationReviewsPreflight([
    ...createReview.namespaceReviews.map(({ review }) => review),
    classesReview,
  ]);

  return {
    createNamespaces: canReadClasses ? createReview.authorizedNamespaces : [],
    preflightCreate: (onAvailable) =>
      reviewPreflight.preflight((freshReviews) => {
        const freshClassesReview = freshReviews[freshReviews.length - 1];
        const freshNamespaces = createReview.namespaceReviews.flatMap(
          ({ namespace }, index) =>
            isOperationReviewAvailable(freshReviews[index]) ? [namespace] : []
        );
        if (
          freshClassesReview &&
          isOperationReviewAvailable(freshClassesReview) &&
          freshNamespaces.length > 0
        ) {
          onAvailable(freshNamespaces);
        }
      }),
    isCreatePreflighting: reviewPreflight.isPreflighting,
    isLoading: createReview.isLoading || classesReview.isLoading,
  };
};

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
import { MonitoringDestinationPermissions } from '../monitoring-destination-modal.types';

// The namespaces the user may add, edit and delete destinations in. Writing
// one needs its class; Secret permissions are checked by the form, and only
// for modes that keep credentials in a Secret.
export const useMonitoringDestinationPermissions =
  (): MonitoringDestinationPermissions => {
    const cluster = useClusterName();
    const createReview = useNamespaceOperationReviews(
      (reviewCluster, namespace) => ({
        operation: 'createMonitoringDestination',
        params: { cluster: reviewCluster, namespace },
      })
    );
    const updateReview = useNamespaceOperationReviews(
      (reviewCluster, namespace) => ({
        operation: 'updateMonitoringDestination',
        params: { cluster: reviewCluster, namespace },
      })
    );
    const deleteReview = useNamespaceOperationReviews(
      (reviewCluster, namespace) => ({
        operation: 'deleteMonitoringDestination',
        params: { cluster: reviewCluster, namespace },
      })
    );
    const classesReview = useOperationReview({
      operation: 'listMonitoringClasses',
      params: { cluster },
    });
    const canReadClasses =
      isOperationReviewAvailable(classesReview) || classesReview.isError;
    const createPreflight = useOperationReviewsPreflight([
      ...createReview.namespaceReviews.map(({ review }) => review),
      classesReview,
    ]);

    return {
      createNamespaces: canReadClasses ? createReview.authorizedNamespaces : [],
      updateNamespaces: canReadClasses ? updateReview.authorizedNamespaces : [],
      deleteNamespaces: deleteReview.authorizedNamespaces,
      preflightCreate: (onAvailable) =>
        createPreflight.preflight((freshReviews) => {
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
      isCreatePreflighting: createPreflight.isPreflighting,
    };
  };

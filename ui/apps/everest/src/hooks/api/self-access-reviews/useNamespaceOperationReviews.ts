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

import { useRef } from 'react';
import {
  isOperationReviewAvailable,
  useOperationReviews,
} from 'hooks/api/self-access-reviews/useOperationReview';
import type { OperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import { useOperationReviewsPreflight } from 'hooks/api/self-access-reviews/useOperationReviewPreflight';
import { useNamespaces } from 'hooks/api/namespaces';
import { useClusterName } from 'hooks/api/useClusterName';
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';

interface NamespaceOperationReviewOptions {
  enabled?: boolean;
  isAvailable?: (review: OperationReview) => boolean;
  isDenied?: (review: OperationReview) => boolean;
  isUnknown?: (review: OperationReview) => boolean;
}

type NamespaceOperationRequestFactory = (
  cluster: string,
  namespace: string
) => OperationReviewRequest;

// The same array while its namespaces are unchanged, so queries and memos
// built from it don't restart on every render.
const useStableNamespaces = (namespaces: string[]) => {
  const ref = useRef<string[]>([]);
  if (
    ref.current.length !== namespaces.length ||
    ref.current.some((namespace, index) => namespace !== namespaces[index])
  ) {
    ref.current = namespaces;
  }
  return ref.current;
};

export const useNamespaceOperationReviews = (
  buildRequest: NamespaceOperationRequestFactory,
  {
    enabled = true,
    isAvailable = isOperationReviewAvailable,
    isDenied = (review) => review.isDenied,
    isUnknown = (review) => review.isError,
  }: NamespaceOperationReviewOptions = {}
) => {
  const cluster = useClusterName();
  const namespaceQuery = useNamespaces();
  const allNamespaces = namespaceQuery.data ?? [];
  const requests = allNamespaces.map((namespace) =>
    buildRequest(cluster, namespace)
  );
  const reviews = useOperationReviews(requests, {
    enabled: enabled && allNamespaces.length > 0,
  });
  const { preflight, isPreflighting, preflightError } =
    useOperationReviewsPreflight(reviews);
  const namespaceReviews = allNamespaces.map((namespace, index) => ({
    namespace,
    review: reviews[index],
  }));
  const nextAuthorizedNamespaces = namespaceReviews
    .filter(({ review }) => review && isAvailable(review))
    .map(({ namespace }) => namespace);
  const deniedNamespaces = namespaceReviews
    .filter(
      ({ review }) =>
        !!review &&
        !isUnknown(review) &&
        (isDenied(review) ||
          (review.state === 'answered' && !isAvailable(review)))
    )
    .map(({ namespace }) => namespace);
  const unknownNamespaces = namespaceReviews
    .filter(({ review }) => review && isUnknown(review))
    .map(({ namespace }) => namespace);
  // Reads may also go to a namespace whose review failed: the endpoint
  // enforces and filters on its own. A write control never uses this.
  const nextQueryableNamespaces = namespaceReviews
    .filter(
      ({ review }) => review && (isAvailable(review) || isUnknown(review))
    )
    .map(({ namespace }) => namespace);
  const authorizedNamespaces = useStableNamespaces(nextAuthorizedNamespaces);
  const queryableNamespaces = useStableNamespaces(nextQueryableNamespaces);

  return {
    allNamespaces,
    authorizedNamespaces,
    queryableNamespaces,
    deniedNamespaces,
    unknownNamespaces,
    namespaceReviews,
    preflight,
    isPreflighting,
    preflightError,
    // Every namespace answered and none allows it: the page has no access,
    // which is not the same as having nothing to show.
    isDenied:
      allNamespaces.length > 0 &&
      deniedNamespaces.length === allNamespaces.length,
    isLoading:
      namespaceQuery.isLoading || reviews.some((review) => review.isLoading),
    isError: namespaceQuery.isError || unknownNamespaces.length > 0,
  };
};

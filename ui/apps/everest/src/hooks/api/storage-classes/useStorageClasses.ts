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

import { useQuery } from '@tanstack/react-query';
import { getStorageClassesFn } from 'api/storageClassesApi';
import type {
  StorageClass,
  StorageClassList,
} from 'shared-types/kubernetes.types';
import { sortDefaultStorageClassesFirst } from './storage-classes.utils';
import {
  isOperationReviewAvailable,
  useOperationReview,
} from 'hooks/api/self-access-reviews/useOperationReview';

const getStorageClassesQueryKey = (clusterName: string) =>
  ['storage-classes', clusterName] as const;

const selectStorageClasses = ({ items }: StorageClassList) =>
  sortDefaultStorageClassesFirst(items);

export const useStorageClassesList = (clusterName: string) => {
  const review = useOperationReview({
    operation: 'listStorageClasses',
    params: { cluster: clusterName },
  });
  const query = useQuery<StorageClassList, unknown, StorageClass[]>({
    queryKey: getStorageClassesQueryKey(clusterName),
    queryFn: () => getStorageClassesFn(clusterName),
    select:
      isOperationReviewAvailable(review) || review.isError
        ? selectStorageClasses
        : () => [],
    enabled: isOperationReviewAvailable(review) || review.isError,
  });
  return { ...query, isLoading: query.isLoading || review.isLoading };
};

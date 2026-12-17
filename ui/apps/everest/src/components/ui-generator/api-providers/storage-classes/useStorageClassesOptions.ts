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

import { useMemo } from 'react';
import { useOperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import { useStorageClassesList } from 'hooks/api/storage-classes/useStorageClasses';
import { Messages } from '../providers.messages';
import type { ProviderOptions, ProviderParams } from '../types';

export const useStorageClassesOptions = ({
  cluster,
}: ProviderParams): ProviderOptions => {
  const { data, isLoading, error } = useStorageClassesList(cluster);
  const review = useOperationReview({
    operation: 'listStorageClasses',
    params: { cluster },
  });

  const options = useMemo(
    () =>
      (data ?? []).flatMap(({ metadata }) =>
        metadata?.name ? [{ label: metadata.name, value: metadata.name }] : []
      ),
    [data]
  );

  const reviewLoading = review.isLoading;
  const isEmpty = !isLoading && !reviewLoading && options.length === 0;
  const lacksReadPermission =
    review.answerKind === 'scope' && review.scope === 'none';

  return {
    options,
    isLoading: isLoading || reviewLoading,
    error,
    isEmpty,
    emptyHint:
      isEmpty && lacksReadPermission
        ? Messages.storageClassesNoReadPermission
        : undefined,
    rawData: data,
  };
};

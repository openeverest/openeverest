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
import { useQuery } from '@tanstack/react-query';
import { getBackupClassFn, getBackupClassesListFn } from 'api/backups';
import {
  BackupClass,
  BackupClassFilters,
  GetBackupClassPayload,
  ListBackupClassesPayload,
} from 'shared-types/backups.types';
import { PerconaQueryOptions } from 'shared-types/query.types';
import { BackupClassUiSchemaSections } from 'shared-types/backups.types';
import {
  isOperationReviewAvailable,
  useOperationReview,
} from 'hooks/api/self-access-reviews/useOperationReview';
import { useClusterName } from 'hooks/api/useClusterName';
import { Instance } from 'shared-types/api.types';
import type { Section } from 'components/ui-generator/ui-generator.types';

export const BACKUP_CLASSES_QUERY_KEY = 'backup-classes';

export const getBackupClassesQueryKey = (clusterName: string) =>
  [BACKUP_CLASSES_QUERY_KEY, clusterName] as const;

export const getFilteredBackupClassesQueryKey = (
  clusterName: string,
  filters: BackupClassFilters
) =>
  [
    BACKUP_CLASSES_QUERY_KEY,
    clusterName,
    'filters',
    filters.provider ?? null,
  ] as const;

export const getBackupClassQueryKey = (
  clusterName: string,
  backupClassName: string
) => [BACKUP_CLASSES_QUERY_KEY, clusterName, backupClassName] as const;

export const useBackupClassesList = (
  clusterName: string,
  filters?: BackupClassFilters,
  options?: PerconaQueryOptions<
    ListBackupClassesPayload,
    unknown,
    BackupClass[]
  >
) => {
  const review = useOperationReview({
    operation: 'listBackupClasses',
    params: { cluster: clusterName },
  });
  const canRead = isOperationReviewAvailable(review) || review.isError;
  const hasFilters = filters?.provider !== undefined;

  const query = useQuery<ListBackupClassesPayload, unknown, BackupClass[]>({
    queryKey: hasFilters
      ? getFilteredBackupClassesQueryKey(clusterName, filters ?? {})
      : getBackupClassesQueryKey(clusterName),
    queryFn: () => getBackupClassesListFn(clusterName, filters),
    select: canRead ? ({ items = [] }) => items : () => [],
    ...options,
    enabled: (options?.enabled ?? true) && canRead,
  });
  return {
    ...query,
    data: canRead ? query.data : undefined,
    isLoading: query.isLoading || review.isLoading,
  };
};

export const useImportBackupClasses = (clusterName: string) => {
  const { data: backupClasses, isLoading } = useBackupClassesList(clusterName);
  const importClasses = useMemo(
    () => (backupClasses ?? []).filter((bc) => bc.spec.supportsImport),
    [backupClasses]
  );

  return {
    data: importClasses,
    isLoading,
  };
};

export const useActiveBackupClass = (
  instance: Instance
): BackupClass | undefined => {
  const clusterName = useClusterName();
  const { data: backupClasses = [] } = useBackupClassesList(clusterName);
  const classRef = instance.spec?.backup?.classRef?.name;

  return useMemo(
    () => backupClasses.find((bc) => bc.metadata?.name === classRef),
    [backupClasses, classRef]
  );
};

export const useGetBackupClass = (
  clusterName: string,
  backupClassName: string,
  options?: PerconaQueryOptions<GetBackupClassPayload, unknown, BackupClass>
) => {
  const review = useOperationReview(
    {
      operation: 'getBackupClass',
      params: { cluster: clusterName, backupClass: backupClassName },
    },
    { enabled: Boolean(backupClassName) }
  );
  const canRead = isOperationReviewAvailable(review) || review.isError;

  const query = useQuery<GetBackupClassPayload, unknown, BackupClass>({
    queryKey: getBackupClassQueryKey(clusterName, backupClassName),
    queryFn: () => getBackupClassFn(clusterName, backupClassName),
    ...options,
    enabled: (options?.enabled ?? true) && canRead,
  });
  return {
    ...query,
    data: canRead ? query.data : undefined,
    isLoading: query.isLoading || review.isLoading,
  };
};

export const useBackupClassUiSchema = (
  backupClass: BackupClass | undefined
): {
  sections: Record<string, Section> | undefined;
  uiSchema: BackupClassUiSchemaSections | undefined;
} => {
  return useMemo(() => {
    if (!backupClass) return { sections: undefined, uiSchema: undefined };

    // The generated CRD types define uiSchema as Record<string, never> (opaque).
    // We cast to our typed alias to access the known runtime shape.
    const uiSchema = backupClass.spec?.uiSchema as unknown as
      | BackupClassUiSchemaSections
      | undefined;

    if (!uiSchema) return { sections: undefined, uiSchema: undefined };

    // Map provider uiSchema sections to UIGenerator section keys: `backup` is
    // exposed as `parameters` (on-demand / schedule fields); `pitr` drives the
    // per-storage PITR config modal. A provider may ship either, both, or none.
    const sections: Record<string, Section> = {};
    if (uiSchema.backup) sections.parameters = uiSchema.backup;
    if (uiSchema.pitr) sections.pitr = uiSchema.pitr;

    return {
      sections: Object.keys(sections).length > 0 ? sections : undefined,
      uiSchema,
    };
  }, [backupClass]);
};

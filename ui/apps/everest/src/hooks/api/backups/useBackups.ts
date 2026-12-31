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

import { useMutation, UseMutationOptions } from '@tanstack/react-query';
import {
  createBackupOnDemandFn,
  deleteBackupFn,
  getBackupFn,
  getBackupsListFn,
  getNamespaceBackupsFn,
} from 'api/backups';
import {
  Backup,
  BackupList,
  BackupListFilter,
  CreateBackupPayload,
  CreateBackupResponse,
  DeleteBackupPayload,
  GetBackupPayload,
} from 'shared-types/backups.types';
import { PerconaQueryOptions } from 'shared-types/query.types';
import { useReviewedQuery } from 'hooks/api/self-access-reviews';

export const BACKUPS_QUERY_KEY = 'backups';

export const getBackupQueryKey = (
  clusterName: string,
  namespace: string,
  backupName: string
) => [BACKUPS_QUERY_KEY, clusterName, namespace, backupName] as const;

export const getBackupListQueryKey = (
  clusterName: string,
  namespace: string,
  instanceName: string
) => [BACKUPS_QUERY_KEY, clusterName, namespace, instanceName, 'list'] as const;

export const getNamespaceBackupsKeyPrefix = (
  clusterName: string,
  namespace: string
) => [BACKUPS_QUERY_KEY, clusterName, namespace, 'namespace-list'] as const;

export const getNamespaceBackupsQueryKey = (
  clusterName: string,
  namespace: string,
  filter: BackupListFilter
) => [...getNamespaceBackupsKeyPrefix(clusterName, namespace), filter] as const;

type DeleteBackupArgType = {
  backupName: string;
  deletionPolicy?: 'Delete' | 'Retain';
};

export const useBackupsList = (
  clusterName: string,
  namespace: string,
  instanceName: string,
  options?: PerconaQueryOptions<BackupList, unknown, Backup[]>
) => {
  return useReviewedQuery<BackupList, unknown, Backup[]>(
    {
      operation: 'listInstanceBackups',
      params: { cluster: clusterName, namespace, instance: instanceName },
    },
    {
      queryKey: getBackupListQueryKey(clusterName, namespace, instanceName),
      queryFn: () => getBackupsListFn(clusterName, namespace, instanceName),
      select: ({ items = [] }) =>
        items.filter(
          (backup) =>
            backup.spec.origin.type === 'Instance' &&
            backup.spec.origin.instanceRef?.name === instanceName
        ),
      ...options,
    },
    { reviewEnabled: Boolean(namespace && instanceName) }
  );
};

export const useNamespaceBackups = (
  clusterName: string,
  namespace: string,
  filter: BackupListFilter,
  options?: PerconaQueryOptions<BackupList, unknown, Backup[]>
) => {
  return useReviewedQuery<BackupList, unknown, Backup[]>(
    {
      operation: 'listBackups',
      params: { cluster: clusterName, namespace },
    },
    {
      queryKey: getNamespaceBackupsQueryKey(clusterName, namespace, filter),
      queryFn: () => getNamespaceBackupsFn(clusterName, namespace, filter),
      select: ({ items = [] }) => items,
      ...options,
    },
    { reviewEnabled: Boolean(namespace) }
  );
};

export const useCreateBackupOnDemand = (
  clusterName: string,
  namespace: string,
  options?: UseMutationOptions<
    CreateBackupResponse,
    unknown,
    CreateBackupPayload,
    unknown
  >
) => {
  return useMutation({
    mutationFn: (payload: CreateBackupPayload) =>
      createBackupOnDemandFn(clusterName, namespace, payload),
    ...options,
    meta: {
      ...(options?.meta ?? {}),
    },
  });
};

export const useDeleteBackup = (
  clusterName: string,
  namespace: string,
  _instanceName: string,
  options?: UseMutationOptions<
    DeleteBackupPayload,
    unknown,
    DeleteBackupArgType,
    unknown
  >
) => {
  return useMutation({
    mutationFn: ({ backupName, deletionPolicy }: DeleteBackupArgType) =>
      deleteBackupFn(clusterName, namespace, backupName, deletionPolicy),
    ...options,
  });
};

export const useGetBackup = (
  clusterName: string,
  namespace: string,
  backupName: string,
  options?: PerconaQueryOptions<GetBackupPayload, unknown, Backup>
) => {
  return useReviewedQuery<GetBackupPayload, unknown, Backup>(
    {
      operation: 'getBackup',
      params: { cluster: clusterName, namespace, backup: backupName },
    },
    {
      queryKey: getBackupQueryKey(clusterName, namespace, backupName),
      queryFn: () => getBackupFn(clusterName, namespace, backupName),
      ...options,
    },
    { reviewEnabled: Boolean(namespace && backupName) }
  );
};

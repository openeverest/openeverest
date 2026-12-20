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
  useMutation,
  useQuery,
  UseMutationOptions,
} from '@tanstack/react-query';
import { createDbInstanceFn, getDbInstanceConnectionFn } from 'api/instanceApi';
import { useClusterName } from 'hooks/api/useClusterName';
import { PerconaQueryOptions } from 'shared-types/query.types';
import {
  InstanceConnectionDetails,
  CreateDbInstancePayload,
  GetDbInstanceConnectionPayload,
} from 'shared-types/api.types';
import { deepMerge } from 'components/ui-generator/utils/object-path/object-path';

export const getDbInstanceCredentialsQueryKey = (
  dbInstanceName: string,
  namespace: string,
  clusterName: string
) => ['instance-credentials', namespace, clusterName, dbInstanceName] as const;

type CreateInstanceHookArgType = {
  formValue: Record<string, unknown>;
  annotations?: Record<string, string>;
};

type CreateInstanceSpec = NonNullable<CreateDbInstancePayload['spec']>;

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null;

const parseDbWizardCore = (
  formValue: Record<string, unknown>
): { dbName: string; namespace: string } => {
  const dbName = formValue.dbName;
  const k8sNamespace = formValue.k8sNamespace;

  if (typeof dbName !== 'string' || dbName.length === 0) {
    throw new Error('Invalid create payload: dbName is required');
  }

  if (
    k8sNamespace !== undefined &&
    k8sNamespace !== null &&
    typeof k8sNamespace !== 'string'
  ) {
    throw new Error('Invalid create payload: k8sNamespace has invalid type');
  }

  return { dbName, namespace: k8sNamespace ?? '' };
};

// Wizard fields that are NOT part of the Instance spec, so they are stripped
// before the remaining form fields are merged into `spec`. Where each one goes:
//   provider     -> spec.providerRef (added explicitly below)
//   dbName       -> the Instance name (metadata.name), set via createDbInstanceFn
//   k8sNamespace -> the request namespace (URL path), not the body
//   spec         -> merged in separately
//   presetId     -> UI-only control, never sent
// Everything else on the form is a ui-generator-produced spec field.
const NON_SPEC_FORM_FIELDS = new Set([
  'provider',
  'dbName',
  'k8sNamespace',
  'spec',
  'presetId',
]);

export const buildCreateInstanceSpec = (
  formValue: Record<string, unknown>
): CreateInstanceSpec => {
  const { provider, spec } = formValue;

  if (typeof provider !== 'string' || provider.length === 0) {
    throw new Error('Invalid create payload: provider is required');
  }

  const specRecord = isRecord(spec) ? spec : {};
  const specFields = Object.fromEntries(
    Object.entries(formValue).filter(([key]) => !NON_SPEC_FORM_FIELDS.has(key))
  );

  return {
    providerRef: { name: provider },
    ...deepMerge(specFields, specRecord),
  };
};

type CreateMutationOptions = UseMutationOptions<
  unknown,
  unknown,
  CreateInstanceHookArgType,
  unknown
> & {
  // Only a caller that renders the refusal itself may silence the 403 toast.
  suppressForbiddenNotifications?: boolean;
};

export const createDbInstance = (
  clusterName: string,
  { formValue, annotations }: CreateInstanceHookArgType,
  suppressForbiddenNotifications = false
) => {
  const { dbName, namespace } = parseDbWizardCore(formValue);

  return createDbInstanceFn(
    clusterName,
    dbName,
    namespace,
    buildCreateInstanceSpec(formValue),
    annotations,
    {
      disableNotifications: (error) =>
        suppressForbiddenNotifications && error.response?.status === 403,
    }
  );
};

export const useCreateDbInstance = ({
  suppressForbiddenNotifications = false,
  ...options
}: CreateMutationOptions = {}) => {
  const clusterName = useClusterName();

  return useMutation({
    mutationFn: (args: CreateInstanceHookArgType) =>
      createDbInstance(clusterName, args, suppressForbiddenNotifications),
    ...options,
  });
};

export const useDbInstanceCredentials = (
  dbInstanceName: string,
  namespace: string,
  options?: PerconaQueryOptions<
    GetDbInstanceConnectionPayload,
    unknown,
    InstanceConnectionDetails
  >
) => {
  // TODO change to global use of cluster name during implementing multicluster feature
  const clusterName = 'main';

  return useQuery<
    GetDbInstanceConnectionPayload,
    unknown,
    InstanceConnectionDetails
  >({
    queryKey: getDbInstanceCredentialsQueryKey(
      dbInstanceName,
      namespace,
      clusterName
    ),
    queryFn: () =>
      getDbInstanceConnectionFn(clusterName, namespace, dbInstanceName),
    ...options,
  });
};

export default useCreateDbInstance;

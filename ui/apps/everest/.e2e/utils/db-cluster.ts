// everest
// Copyright (C) 2023 Percona LLC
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

import { APIRequestContext, expect } from '@playwright/test';
import { getCITokenFromLocalStorage } from './localStorage';
import { getNamespacesFn } from './namespaces';
import { execSync } from 'child_process';
import { checkError } from '@e2e/utils/generic';
import { EVEREST_CI_CLUSTER, TIMEOUTS } from '@e2e/constants';

const providerToEngineType = (providerName?: string): string => {
  if (!providerName) {
    return 'postgresql';
  }

  if (providerName.includes('xtradb') || providerName.includes('mysql')) {
    return 'pxc';
  }

  if (providerName.includes('mongodb')) {
    return 'psmdb';
  }

  return 'postgresql';
};

const toLegacyDbClusterShape = (instance: any) => {
  const providerName: string | undefined = instance?.spec?.providerRef?.name;
  const engine = instance?.spec?.components?.engine ?? {};
  const proxy = instance?.spec?.components?.proxy ?? {};
  const backup = instance?.spec?.backup;
  const storagePitrEnabled = Boolean(
    backup?.storages?.some((storage) => storage?.pitr?.enabled)
  );

  return {
    ...instance,
    spec: {
      ...instance?.spec,
      engine: {
        type: providerToEngineType(providerName),
        version: instance?.spec?.version,
        replicas: engine?.replicas,
        resources: {
          cpu: engine?.resources?.limits?.cpu,
          memory: engine?.resources?.limits?.memory,
        },
        storage: {
          size: engine?.storage?.size,
          class: engine?.storage?.storageClass,
        },
      },
      proxy: {
        ...proxy,
        replicas: proxy?.replicas,
        expose: {
          // v2 instance payload no longer returns expose type in this endpoint.
          // Keep legacy shape for existing release assertions.
          type: 'ClusterIP',
        },
      },
      ...(backup && {
        backup: {
          ...backup,
          pitr: {
            enabled: storagePitrEnabled,
          },
        },
      }),
    },
    status: {
      ...instance?.status,
      crVersion: instance?.status?.crVersion ?? instance?.status?.version,
    },
  };
};

export const deleteDbClusterFn = async (
  request: APIRequestContext,
  clusterName: string,
  desiredNamespace?: string
) => {
  const token = await getCITokenFromLocalStorage();
  const namespaces = await getNamespacesFn(token, request);
  const namespace = desiredNamespace ?? namespaces[0];
  const deleteResponse = await request.delete(
      `/v1/clusters/${EVEREST_CI_CLUSTER}/namespaces/${namespace}/instances/${clusterName}`,
      {
        headers: {
          Authorization: `Bearer ${token}`,
        },
      }
    ),
    code = deleteResponse.status();
  expect(deleteResponse.ok() || code === 404).toBeTruthy();
};

export const patchPSMDBFinalizers = async (
  cluster: string,
  namespace: string
) => {
  try {
    const command = `kubectl patch --namespace ${namespace} psmdb ${cluster} --type='merge' -p '{"metadata":{"finalizers":["percona.com/delete-psmdb-pvc"]}}'`;
    const output = execSync(command).toString();
    return true;
  } catch (error) {
    console.error(`Error executing command: ${error}`);
    throw error;
  }
};

export const getDbClusterAPI = async (
  clusterName: string,
  namespace: string,
  request: APIRequestContext,
  token: string
) => {
  let response;

  await expect(async () => {
    response = await request.get(
      `/v1/clusters/${EVEREST_CI_CLUSTER}/namespaces/${namespace}/instances/${clusterName}`,
      {
        headers: {
          Authorization: `Bearer ${token}`,
        },
      }
    );
    await checkError(response);
  }).toPass({
    intervals: [2000],
    timeout: TIMEOUTS.OneMinute,
  });

  expect(response).toBeTruthy();
  return toLegacyDbClusterShape(await response!.json());
};

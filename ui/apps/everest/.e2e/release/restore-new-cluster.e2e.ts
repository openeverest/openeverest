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

import { APIRequestContext } from '@playwright/test';
import { expect, test } from '@e2e/fixtures/auth';
import {
  EVEREST_CI_CLUSTER,
  EVEREST_CI_NAMESPACES,
  getBucketNamespacesMap,
  TIMEOUTS,
} from '@e2e/constants';
import { getCITokenFromLocalStorage } from '@e2e/utils/localStorage';
import {
  gotoDbClusterBackups,
  gotoDbClusterRestores,
} from '@e2e/utils/db-clusters-list';
import { submitWizard } from '@e2e/utils/db-wizard';
import { clickOnDemandBackup } from '@e2e/pr/db-cluster-details/utils';
import {
  findRowAndClickActions,
  waitForInstanceStatus,
  waitForStatus,
} from '@e2e/utils/table';

const NAMESPACE = EVEREST_CI_NAMESPACES.EVEREST_UI;
const PROVIDER = 'core-e2e-test';
const BACKUP_CLASS = 'core-e2e-test';
const SOURCE_INSTANCE = 'core-e2e-backup-source';
const RESTORED_INSTANCE = 'core-e2e-backup-restored';
const BACKUP = 'core-e2e-backup';
const clusterUrl = `/v1/clusters/${EVEREST_CI_CLUSTER}`;
const instancesUrl = `${clusterUrl}/namespaces/${NAMESPACE}/instances`;
const backupsUrl = `${clusterUrl}/namespaces/${NAMESPACE}/backups`;
const authHeaders = (token: string) => ({ Authorization: `Bearer ${token}` });

type OperationStatus = {
  status?: {
    state?: string;
  };
};

let token: string;
let backupStorage: string;

const getInstanceUrl = (name: string) => `${instancesUrl}/${name}`;
const getBackupUrl = (name: string) => `${backupsUrl}/${name}`;

const getBackupStorage = () => {
  const storage = getBucketNamespacesMap().find(
    ([, namespace]) => namespace === NAMESPACE
  )?.[0];
  if (!storage) {
    throw new Error(`No CI BackupStorage is configured for ${NAMESPACE}`);
  }
  return storage;
};

const deleteInstance = async (request: APIRequestContext, name: string) => {
  const response = await request.delete(getInstanceUrl(name), {
    headers: authHeaders(token),
  });
  expect([204, 404], await response.text()).toContain(response.status());
  await expect
    .poll(
      async () =>
        (
          await request.get(getInstanceUrl(name), {
            headers: authHeaders(token),
          })
        ).status(),
      { timeout: TIMEOUTS.TenMinutes, intervals: [5000] }
    )
    .toBe(404);
};

const deleteBackup = async (request: APIRequestContext, name: string) => {
  const response = await request.delete(getBackupUrl(name), {
    headers: authHeaders(token),
  });
  expect([204, 404], await response.text()).toContain(response.status());
  await expect
    .poll(
      async () =>
        (
          await request.get(getBackupUrl(name), { headers: authHeaders(token) })
        ).status(),
      { timeout: TIMEOUTS.FiveMinutes, intervals: [2000] }
    )
    .toBe(404);
};

const createInstance = async (request: APIRequestContext, name: string) => {
  const response = await request.post(instancesUrl, {
    headers: authHeaders(token),
    data: {
      metadata: { name },
      spec: {
        providerRef: { name: PROVIDER },
        version: '1.0.0',
        topology: { type: 'standalone' },
        components: { engine: { type: 'pause' } },
        backup: {
          enabled: true,
          classRef: { name: BACKUP_CLASS },
          storages: [{ storageRef: { name: backupStorage } }],
        },
      },
    },
  });
  expect(response.ok(), await response.text()).toBeTruthy();
};

const getBackupState = async (request: APIRequestContext, name: string) => {
  const response = await request.get(getBackupUrl(name), {
    headers: authHeaders(token),
  });
  expect(response.status(), await response.text()).toBe(200);
  const backup: OperationStatus = await response.json();
  return backup.status?.state;
};

const waitForBackupState = async (
  request: APIRequestContext,
  name: string,
  state: string
) => {
  await expect
    .poll(() => getBackupState(request, name), {
      timeout: TIMEOUTS.FiveMinutes,
      intervals: [100, 250, 500, 1000],
    })
    .toBe(state);
};

test.describe('Core backup and restore on the test provider', () => {
  test.describe.configure({ mode: 'serial', timeout: TIMEOUTS.ThirtyMinutes });
  test.use({ actionTimeout: TIMEOUTS.ThirtySeconds });

  test.beforeAll(async ({ request }) => {
    token = await getCITokenFromLocalStorage();
    backupStorage = getBackupStorage();
    await deleteInstance(request, RESTORED_INSTANCE);
    await deleteInstance(request, SOURCE_INSTANCE);
    await deleteBackup(request, BACKUP);
  });

  test.afterAll(async ({ request }) => {
    token = await getCITokenFromLocalStorage();
    await deleteInstance(request, RESTORED_INSTANCE);
    await deleteInstance(request, SOURCE_INSTANCE);
    await deleteBackup(request, BACKUP);
  });

  test('writes, restores, and cleans up S3-backed backup data', async ({
    page,
    request,
  }) => {
    await createInstance(request, SOURCE_INSTANCE);
    await page.goto('/instances');
    await waitForInstanceStatus(
      page,
      SOURCE_INSTANCE,
      'Ready',
      TIMEOUTS.FiveMinutes
    );

    await gotoDbClusterBackups(page, SOURCE_INSTANCE);
    await clickOnDemandBackup(page);
    const dialog = page.getByRole('dialog');
    await dialog.getByTestId('text-input-name').fill(BACKUP);
    await dialog.getByRole('button', { name: /^create$/i }).click();
    await waitForBackupState(request, BACKUP, 'Running');
    await waitForStatus(page, BACKUP, 'Succeeded', TIMEOUTS.FiveMinutes);

    await findRowAndClickActions(page, BACKUP, 'Create new instance');
    await expect(page.getByTestId('select-input-backup-name')).not.toBeEmpty();
    await page.getByTestId('form-dialog-create').click();
    await page.waitForURL('**/instances/new');
    await page.getByTestId('text-input-db-name').fill(RESTORED_INSTANCE);
    await submitWizard(page);
    await waitForInstanceStatus(
      page,
      RESTORED_INSTANCE,
      'Restoring',
      TIMEOUTS.FiveMinutes
    );
    await waitForInstanceStatus(
      page,
      RESTORED_INSTANCE,
      'Ready',
      TIMEOUTS.FiveMinutes
    );

    await gotoDbClusterRestores(page, RESTORED_INSTANCE);
    await waitForStatus(
      page,
      RESTORED_INSTANCE,
      'Succeeded',
      TIMEOUTS.FiveMinutes
    );

    await deleteBackup(request, BACKUP);
  });
});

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

import { expect, test } from '@playwright/test';
import { gotoDbClusterBackups } from '@e2e/utils/db-clusters-list';
import { createDbClusterFn, deleteDbClusterFn } from '@e2e/utils/db-cluster';
import { clickOnDemandBackup } from './utils';

const { OPENEVEREST_BUCKETS_NAMESPACES_MAP } = process.env;

test.describe('On-demand backup', async () => {
  const mySQLName = 'on-demand-mysql';

  test.beforeAll(async ({ request }) => {
    await createDbClusterFn(request, {
      dbName: mySQLName,
      dbType: 'mysql',
      numberOfNodes: '1',
      backup: {
        enabled: true,
        schedules: [
          {
            backupStorageName: JSON.parse(
              OPENEVEREST_BUCKETS_NAMESPACES_MAP
            )[0][0],
            enabled: true,
            name: 'backup-1',
            schedule: '0 * * * *',
          },
        ],
      },
    });
  });

  test.afterAll(async ({ request }) => {
    await deleteDbClusterFn(request, mySQLName);
  });

  test('Non-empty backup storage', async ({ page }) => {
    await gotoDbClusterBackups(page, mySQLName);
    await clickOnDemandBackup(page);
    await expect(page.getByTestId('text-input-name')).not.toBeEmpty();
    await expect(
      page.getByTestId('text-input-storage-location')
    ).not.toBeEmpty();
  });

  test('Duplicate name should throw an error', async ({ page }) => {
    await gotoDbClusterBackups(page, mySQLName);
    await clickOnDemandBackup(page);
    const nameInput = page.getByTestId('text-input-name');
    const createBtn = page.getByTestId('form-dialog-create');
    await nameInput.fill('backup-1');
    await expect(createBtn).toBeEnabled();
    await createBtn.click();

    await clickOnDemandBackup(page);
    await nameInput.fill('backup-1');
    await expect(createBtn).not.toBeEnabled();
    await expect(
      page.getByText('You already have a backup with this name')
    ).toBeVisible();
  });
});

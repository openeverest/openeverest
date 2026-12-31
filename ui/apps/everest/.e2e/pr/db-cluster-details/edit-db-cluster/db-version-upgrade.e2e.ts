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
import { getCITokenFromLocalStorage } from '@e2e/utils/localStorage';
import {
  deleteDbCluster,
  findDbAndClickRow,
} from '@e2e/utils/db-clusters-list';
import { getClusterDetailedInfo } from '@e2e/utils/storage-class';
import { moveForward, submitWizard } from '@e2e/utils/db-wizard';
import { waitForStatus, waitForDelete } from '@e2e/utils/table';
import { selectDbEngine } from '@e2e/pr/db-cluster/db-wizard/db-wizard-utils';
import { goToUrl, limitedSuffixedName } from '@e2e/utils/generic';
import { advancedConfigurationSelectFirstStorageClass } from '@e2e/pr/db-cluster/db-wizard/create-db-cluster/steps/advanced-configuration-step';
import { basicInformationSelectNamespaceCheck } from '@e2e/pr/db-cluster/db-wizard/create-db-cluster/steps/basic-information-step';
import { EVEREST_CI_NAMESPACES, TIMEOUTS } from '@e2e/constants';
import { deleteDbClusterFn, getDbClusterAPI } from '@e2e/utils/db-cluster';

const namespace = EVEREST_CI_NAMESPACES.EVEREST_UI,
  testPrefix = 'pr-db-upgd';

let token: string;

[
  { db: 'psmdb', size: 1 },
  { db: 'pxc', size: 1 },
  { db: 'postgresql', size: 1 },
].forEach(
  ({ db, size }: { db: 'pxc' | 'psmdb' | 'postgresql'; size: number }) => {
    test.describe.parallel('Upgrade DB cluster version', () => {
      test.describe.configure({ timeout: 900000 });

      let storageClasses = [];

      test.beforeAll(async ({ request }) => {
        token = await getCITokenFromLocalStorage();

        const { storageClassNames = [] } = await getClusterDetailedInfo(
          token,
          request
        );
        storageClasses = storageClassNames;
        expect(storageClasses.length).toBeGreaterThan(0);
      });

      test(`Upgrade ${db} version`, async ({ page, request }) => {
        const clusterName = limitedSuffixedName(testPrefix);

        await goToUrl(page, '/instances');

        await test.step('Start DB cluster creation wizard', async () => {
          await selectDbEngine(page, db);
        });

        await test.step('Populate basic info', async () => {
          // namespace
          await basicInformationSelectNamespaceCheck(page, namespace);

          await page.getByTestId('text-input-db-name').fill(clusterName);

          await page.getByTestId('select-input-db-version').waitFor();
          await page.getByTestId('select-db-version-button').click();
          const dbVersionOptions = page.getByRole('option');
          const versionCount = await dbVersionOptions.count();

          // TODO This flow can be improved by choosing a version that is guaranteed to have an update.
          // To do this, it may need to duplicate the filtering logic from the UI.

          // Select the last (oldest) version to ensure upgrade path exists
          const versionIndex = versionCount - 1;
          await dbVersionOptions.nth(versionIndex).click();
        });

        await test.step('Populate resources', async () => {
          // go to resources page
          await moveForward(page);
          const nodesAccordion = page.getByTestId('nodes-accordion');
          await nodesAccordion.waitFor({ timeout: TIMEOUTS.ThirtySeconds });

          await nodesAccordion
            .getByTestId(`toggle-button-nodes-${size}`)
            .click();

          await nodesAccordion.getByTestId('text-input-cpu').fill('1');
          await nodesAccordion.getByTestId('text-input-memory').fill('1');
          await nodesAccordion.getByTestId('text-input-disk').fill('1');
          await expect(page.getByText(`1 node - CPU`)).toBeVisible();
        });

        await test.step('Backup Schedules step', async () => {
          await moveForward(page);
        });

        await test.step('Advanced Configuration step', async () => {
          // go to advanced configuration
          await moveForward(page);
          // Select Storage Class - mandatory parameter
          await advancedConfigurationSelectFirstStorageClass(page);
        });

        await test.step('Monitoring step', async () => {
          //go to monitoring
          await moveForward(page);
        });

        try {
          await test.step('Submit wizard', async () => {
            await submitWizard(page);
          });

          await test.step('Wait for DB cluster creation', async () => {
            await expect(async () => {
              // new DB cluster appears in response not immediately
              const dbCluster = await getDbClusterAPI(
                clusterName,
                namespace,
                request,
                token
              );
              expect(dbCluster).toBeDefined();
              expect(dbCluster.status.status === 'ready').toBeTruthy();
            }).toPass({
              intervals: [1000],
              timeout: TIMEOUTS.FiveMinutes,
            });
          });

          await findDbAndClickRow(page, clusterName);

          await test.step('Upgrade db on next available version', async () => {
            // Check upgrade button is visible (it's hidden if cluster is at latest version)
            const upgradeBtn = page.getByTestId('upgrade-db-btn');
            await expect(upgradeBtn).toBeVisible({
              timeout: TIMEOUTS.TenSeconds,
            });
            await upgradeBtn.click();

            // Populate upgrade version form
            await page.getByTestId('select-input-db-version').waitFor();
            await page.getByTestId('select-db-version-button').click();
            const dbVersionOptionsForUpgrade = page.getByRole('option');

            // Verify that upgrade versions are available (list should only show later versions)
            const upgradeVersionCount =
              await dbVersionOptionsForUpgrade.count();
            expect(upgradeVersionCount).toBeGreaterThan(0);

            const selectedDbVersionValue = await dbVersionOptionsForUpgrade
              .first()
              .innerText();

            await dbVersionOptionsForUpgrade.first().click();

            // Submit upgrade
            const upgradeModalBtn = page.getByTestId('form-dialog-upgrade');
            await expect(upgradeModalBtn).not.toBeDisabled();
            await upgradeModalBtn.click();
            await expect(
              page.getByTestId('upgrade-form-dialog')
            ).not.toBeVisible({
              timeout: 15000,
            });

            // Check result - status should show "Upgrading"
            await expect(page.getByTestId(`${clusterName}-status`)).toHaveText(
              'Upgrading',
              { timeout: 15000 }
            );
            // Verify the new version is displayed
            await expect(
              page
                .getByTestId('version-overview-section-row')
                .filter({ hasText: selectedDbVersionValue })
            ).toBeVisible();
          });

          // TODO upgrading to last version leads to hiding upgradeButton
          // TODO list of upgrading versions should have only later versions
          // TODO upgrade button is hided during initialization

          await test.step('Wait for DB cluster upgrade', async () => {
            await expect(async () => {
              const dbCluster = await getDbClusterAPI(
                clusterName,
                namespace,
                request,
                token
              );
              expect(dbCluster).toBeDefined();
              expect(dbCluster.status.status === 'ready').toBeTruthy();
            }).toPass({
              intervals: [TIMEOUTS.FiveSeconds],
              timeout: TIMEOUTS.TwentyMinutes,
            });
          });

          await test.step('Check db list and status', async () => {
            await goToUrl(page, '/instances');

            // Wait for the UI to update and show the cluster as Up
            await waitForStatus(page, clusterName, 'Up', TIMEOUTS.OneMinute);
          });
        } finally {
          await deleteDbClusterFn(request, clusterName, namespace);
        }
      });
    });
  }
);

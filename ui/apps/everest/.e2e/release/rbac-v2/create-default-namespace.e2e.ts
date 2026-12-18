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

import { test, expect } from '@e2e/fixtures/auth';
import { EVEREST_CI_CLUSTER, EVEREST_CI_NAMESPACES } from '@e2e/constants';
import { openDbCreationForm } from '@e2e/utils/db-wizard';
import { disableRBAC, setRBACUserPermissions } from '@e2e/utils/rbac-cmd-line';

type Permission = [string, string, string];

const namespace = EVEREST_CI_NAMESPACES.EVEREST_UI;
const inNamespace = (name: string) =>
  `${EVEREST_CI_CLUSTER}/${namespace}/${name}`;
const inCluster = (name: string) => `${EVEREST_CI_CLUSTER}/${name}`;

const permissions: Permission[] = [
  ['namespaces', 'read', inCluster('*')],
  ['instances', 'read', inNamespace('*')],
  ['instances', 'create', inNamespace('*')],
  ['providers', 'read', inCluster('*')],
  ['backup-classes', 'read', inCluster('*')],
  ['backup-storage-classes', 'read', inCluster('*')],
  ['monitoring-classes', 'read', inCluster('*')],
  ['storage-classes', 'read', inCluster('*')],
  ['backup-storages', 'read', inNamespace('*')],
  ['monitoring-destinations', 'read', inNamespace('*')],
  ['instance-presets', 'read', inNamespace('*')],
];

test.describe.serial('Instance create RBAC', () => {
  test.beforeAll(async () => setRBACUserPermissions(permissions));
  test.afterAll(async () => disableRBAC());

  test('selects the only namespace where instance creation is allowed', async ({
    page,
  }) => {
    await page.goto('/databases');
    await openDbCreationForm(page);

    const namespaceInput = page.getByRole('combobox', { name: 'Namespace' });
    await expect(namespaceInput).toHaveValue(namespace);

    await namespaceInput.click();
    await expect(page.getByRole('option')).toHaveCount(1);
    await expect(page.getByRole('option', { name: namespace })).toBeVisible();
  });
});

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
import { EVEREST_CI_CLUSTER } from '@e2e/constants';
import { openDbCreationForm } from '@e2e/utils/db-wizard';
import { disableRBAC, setRBACUserPermissions } from '@e2e/utils/rbac-cmd-line';

type Permission = [string, string, string];

const inCluster = (name: string) => `${EVEREST_CI_CLUSTER}/${name}`;
const inNamespace = (namespace: string, name: string) =>
  `${EVEREST_CI_CLUSTER}/${namespace}/${name}`;

const namespaceReadPermission: Permission = [
  'namespaces',
  'read',
  inCluster('*'),
];
const permissionsForNamespace = (namespace: string): Permission[] => [
  namespaceReadPermission,
  ['instances', 'read', inNamespace(namespace, '*')],
  ['instances', 'create', inNamespace(namespace, '*')],
  ['providers', 'read', inCluster('*')],
  ['backup-classes', 'read', inCluster('*')],
  ['backup-storage-classes', 'read', inCluster('*')],
  ['monitoring-classes', 'read', inCluster('*')],
  ['storage-classes', 'read', inCluster('*')],
  ['backup-storages', 'read', inNamespace(namespace, '*')],
  ['monitoring-destinations', 'read', inNamespace(namespace, '*')],
  ['instance-presets', 'read', inNamespace(namespace, '*')],
];

test.describe.serial('Instance create RBAC', () => {
  test.beforeAll(async () => {
    await setRBACUserPermissions([namespaceReadPermission]);
  });
  test.afterAll(async () => disableRBAC());

  test('selects the only namespace where instance creation is allowed', async ({
    page,
  }) => {
    await page.goto('/settings/namespaces');
    const namespaceRows = page.getByRole('table').locator('tbody tr');
    await expect(namespaceRows.first()).toBeVisible();
    const visibleNamespaces = (await namespaceRows.allInnerTexts())
      .map((value) => value.trim())
      .filter(Boolean);
    expect(visibleNamespaces.length).toBeGreaterThan(1);
    const allowedNamespace = visibleNamespaces[1];

    await setRBACUserPermissions(permissionsForNamespace(allowedNamespace));
    await page.goto('/databases');
    await openDbCreationForm(page);

    const namespaceInput = page.getByRole('combobox', { name: 'Namespace' });
    await expect(namespaceInput).toHaveValue(allowedNamespace);

    await namespaceInput.click();
    await expect(page.getByRole('option')).toHaveCount(1);
    await expect(
      page.getByRole('option', { name: allowedNamespace })
    ).toBeVisible();
  });
});

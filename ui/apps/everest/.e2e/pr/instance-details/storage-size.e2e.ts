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

import { execFileSync, execSync } from 'child_process';
import { expect, test } from '@e2e/fixtures/auth';
import { EVEREST_CI_CLUSTER, EVEREST_CI_NAMESPACES } from '@e2e/constants';
import { goToUrl, limitedSuffixedName } from '@e2e/utils/generic';
import { getCITokenFromLocalStorage } from '@e2e/utils/localStorage';
import {
  readyStatus,
  STORAGE_PROVIDER_NAME,
  storageProviderManifest,
} from './section-edit.provider';

const NAMESPACE = EVEREST_CI_NAMESPACES.EVEREST_UI;
const instancesUrl = `/v1/clusters/${EVEREST_CI_CLUSTER}/namespaces/${NAMESPACE}/instances`;

test.describe('Storage size', () => {
  const name = limitedSuffixedName('pr-disk');
  let headers: Record<string, string>;

  test.beforeAll(async ({ request }) => {
    headers = { Authorization: `Bearer ${await getCITokenFromLocalStorage()}` };
    execSync('kubectl apply -f -', {
      input: JSON.stringify(storageProviderManifest),
      stdio: 'pipe',
    });
    const response = await request.post(instancesUrl, {
      headers,
      data: {
        metadata: { name },
        spec: {
          providerRef: { name: STORAGE_PROVIDER_NAME },
          components: { engine: { storage: { size: '25Gi' } } },
        },
      },
    });
    expect(response.status(), await response.text()).toBe(201);
    // As after an expansion from 10Gi that the volumes couldn't follow.
    execFileSync(
      'kubectl',
      [
        'patch',
        'instance.core.openeverest.io',
        name,
        `--namespace=${NAMESPACE}`,
        '--subresource=status',
        '--type=merge',
        `--patch=${JSON.stringify({ status: readyStatus('10Gi') })}`,
      ],
      { stdio: 'pipe' }
    );
  });

  test.afterAll(async ({ request }) => {
    const response = await request.delete(`${instancesUrl}/${name}`, {
      headers,
    });
    execSync(
      `kubectl delete provider.core.openeverest.io ${STORAGE_PROVIDER_NAME} --ignore-not-found --wait=false`,
      { stdio: 'pipe' }
    );
    expect([204, 404], await response.text()).toContain(response.status());
  });

  test('Goes back to the size the volumes kept after a failed expansion', async ({
    page,
    request,
  }) => {
    await goToUrl(page, `/instances/${NAMESPACE}/${name}/overview`);
    await expect(page.getByText('10 Gi, 25 Gi requested')).toBeVisible();
    await page.getByTestId('resources-edit-button').click();

    const dialog = page.getByRole('dialog');
    const save = dialog.getByRole('button', { name: 'Save' });
    await expect(dialog.getByLabel('Disk')).toHaveValue('25');
    await dialog.getByLabel('Disk').fill('9');
    await expect(dialog.getByText('The disk cannot shrink')).toBeVisible();
    await expect(save).toBeDisabled();

    await dialog.getByLabel('Disk').fill('10');
    await save.click();
    await expect(dialog).not.toBeVisible();

    await expect(page.getByText('10 Gi', { exact: true })).toBeVisible();
    const stored = await request.get(`${instancesUrl}/${name}`, { headers });
    const { spec } = await stored.json();
    expect(spec.components.engine.storage.size).toBe('10Gi');
  });
});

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
  PROVIDER_NAME,
  providerManifest,
  readyStatus,
} from './section-edit.provider';

const NAMESPACE = EVEREST_CI_NAMESPACES.EVEREST_UI;
const instancesUrl = `/v1/clusters/${EVEREST_CI_CLUSTER}/namespaces/${NAMESPACE}/instances`;

test.describe('Section edit', () => {
  const name = limitedSuffixedName('pr-edit');
  let headers: Record<string, string>;

  test.beforeAll(async ({ request }) => {
    headers = { Authorization: `Bearer ${await getCITokenFromLocalStorage()}` };
    execSync('kubectl apply -f -', {
      input: JSON.stringify(providerManifest),
      stdio: 'pipe',
    });
    const response = await request.post(instancesUrl, {
      headers,
      data: {
        metadata: { name },
        spec: {
          providerRef: { name: PROVIDER_NAME },
          components: {
            engine: {
              resources: { limits: { cpu: '500m', memory: '1Gi' } },
              storage: { size: '10Gi' },
            },
            hidden: {
              replicas: 2,
              storage: { size: '5Gi' },
            },
          },
        },
      },
    });
    expect(response.status(), await response.text()).toBe(201);
    // The UI blocks edits until the provider reports on the instance.
    execFileSync(
      'kubectl',
      [
        'patch',
        'instance.core.openeverest.io',
        name,
        `--namespace=${NAMESPACE}`,
        '--subresource=status',
        '--type=merge',
        `--patch=${JSON.stringify({ status: readyStatus() })}`,
      ],
      { stdio: 'pipe' }
    );
  });

  test.afterAll(async ({ request }) => {
    const response = await request.delete(`${instancesUrl}/${name}`, {
      headers,
    });
    execSync(
      `kubectl delete provider.core.openeverest.io ${PROVIDER_NAME} --ignore-not-found --wait=false`,
      { stdio: 'pipe' }
    );
    expect([204, 404], await response.text()).toContain(response.status());
  });

  // spec.topology is optional: an instance made with kubectl may leave it out.
  test('Saves resources with their units on an instance without a topology', async ({
    page,
    request,
  }) => {
    await goToUrl(page, `/instances/${NAMESPACE}/${name}/overview`);
    await page.getByTestId('resources-edit-button').click();

    const dialog = page.getByRole('dialog');
    await expect(dialog.getByLabel('CPU')).toHaveValue('0.5');
    await expect(dialog.getByLabel('Memory')).toHaveValue('1');
    const disk = dialog.getByLabel('Disk', { exact: true });
    await expect(disk).toHaveValue('10');
    await dialog.getByLabel('Memory').fill('2');
    await disk.fill('20');

    const saved = page.waitForResponse(
      (response) =>
        response.request().method() === 'PUT' &&
        response.url().endsWith(`/instances/${name}`)
    );
    await dialog.getByRole('button', { name: 'Save' }).click();
    const response = await saved;
    expect(response.status(), await response.text()).toBe(200);
    await expect(dialog).not.toBeVisible();

    const stored = await request.get(`${instancesUrl}/${name}`, { headers });
    const { spec } = await stored.json();
    expect(spec.components.engine).toMatchObject({
      resources: { limits: { cpu: '500m', memory: '2Gi' } },
      storage: { size: '20Gi' },
    });
    expect(spec.topology?.type).toBeUndefined();
  });

  test('Removes a component when its toggle is switched off', async ({
    page,
    request,
  }) => {
    await goToUrl(page, `/instances/${NAMESPACE}/${name}/overview`);
    await page.getByTestId('resources-edit-button').click();

    const dialog = page.getByRole('dialog');
    const toggle = dialog.getByRole('switch', {
      name: 'Enable Hidden nodes',
    });
    await expect(toggle).toBeChecked();
    await toggle.click();

    const saved = page.waitForResponse(
      (response) =>
        response.request().method() === 'PUT' &&
        response.url().endsWith(`/instances/${name}`)
    );
    await dialog.getByRole('button', { name: 'Save' }).click();
    const response = await saved;
    expect(response.status(), await response.text()).toBe(200);

    const stored = await request.get(`${instancesUrl}/${name}`, { headers });
    const { spec } = await stored.json();
    expect(spec.components.hidden).toBeUndefined();
    expect(spec.components.engine).toBeDefined();
  });
});

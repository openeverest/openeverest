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
import { EVEREST_CI_CLUSTER, TIMEOUTS } from '@e2e/constants';
import { goToUrl } from '@e2e/utils/generic';
import { getCITokenFromLocalStorage } from '@e2e/utils/localStorage';

const UI_ORIGIN = new URL(
  process.env.OPENEVEREST_URL || 'http://localhost:8080'
).origin;
const INSTALL_PROVIDERS_DOCS_URL =
  'https://openeverest.io/docs/next/install/install_providers/';
// A request to one plugin, not the plugin list.
const PLUGIN_REQUEST = /^\/v1\/clusters\/[^/]+\/plugins\/[^/?]/;

// Core must work without plugin-hub and without internet access (#4012). CI
// runs this with plugin-hub uninstalled, no provider installed and the
// cluster's outbound traffic blocked; the test blocks the browser's.
test.describe('Without plugin-hub and internet access', () => {
  test.beforeAll(async ({ request }) => {
    const headers = {
      Authorization: `Bearer ${await getCITokenFromLocalStorage()}`,
    };
    const plugins = await request.get(
      `/v1/clusters/${EVEREST_CI_CLUSTER}/plugins`,
      { headers }
    );
    expect(plugins.ok()).toBe(true);
    expect(await plugins.json(), 'no plugin is installed').toEqual([]);
    const providers = await request.get(
      `/v1/clusters/${EVEREST_CI_CLUSTER}/providers`,
      { headers }
    );
    expect(providers.ok()).toBe(true);
    expect(
      (await providers.json()).items ?? [],
      'no provider is installed'
    ).toEqual([]);
  });

  test('the Instances page tells an admin how to install a provider', async ({
    page,
  }) => {
    const outbound: string[] = [];
    const pluginRequests: string[] = [];
    await page.context().route('**/*', (route) => {
      const url = new URL(route.request().url());
      if (url.origin !== UI_ORIGIN) {
        outbound.push(url.href);
        return route.abort('internetdisconnected');
      }
      if (PLUGIN_REQUEST.test(url.pathname)) {
        pluginRequests.push(url.pathname);
      }
      return route.continue();
    });

    await goToUrl(page, '/instances');

    await expect(page.getByText('No providers installed')).toBeVisible({
      timeout: TIMEOUTS.FifteenSeconds,
    });
    await expect(page.getByTestId('no-providers-next-step')).toHaveText(
      'Install a provider to get started.'
    );
    await expect(
      page.getByTestId('install-provider-docs-button')
    ).toHaveAttribute('href', INSTALL_PROVIDERS_DOCS_URL);
    await expect(page.getByTestId(/^extension-catalog-link-/)).toHaveCount(0);

    expect(pluginRequests, 'requests to a plugin').toEqual([]);
    expect(outbound, 'requests outside OpenEverest').toEqual([]);
  });
});

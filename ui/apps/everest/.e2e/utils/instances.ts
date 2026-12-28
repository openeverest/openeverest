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

import { APIRequestContext, expect, Locator, Page } from '@playwright/test';
import { EVEREST_CI_CLUSTER, TIMEOUTS } from '@e2e/constants';

const instanceUrl = (namespace: string, name: string) =>
  `/v1/clusters/${EVEREST_CI_CLUSTER}/namespaces/${namespace}/instances/${name}`;
const authHeaders = (token: string) => ({ Authorization: `Bearer ${token}` });

export const getInstance = async (
  request: APIRequestContext,
  token: string,
  namespace: string,
  name: string
) => {
  const response = await request.get(instanceUrl(namespace, name), {
    headers: authHeaders(token),
  });
  expect(response.status(), await response.text()).toBe(200);
  return response.json();
};

// Waits until the instance is gone: a leftover would take resources from the
// other goldens of the lane.
export const deleteInstance = async (
  request: APIRequestContext,
  token: string,
  namespace: string,
  name: string
) => {
  const url = instanceUrl(namespace, name);
  const response = await request.delete(url, { headers: authHeaders(token) });
  expect([204, 404], await response.text()).toContain(response.status());
  await expect
    .poll(
      async () =>
        (await request.get(url, { headers: authHeaders(token) })).status(),
      { timeout: TIMEOUTS.TenMinutes, intervals: [5000] }
    )
    .toBe(404);
};

const escapeRegExp = (text: string) =>
  text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// A row of the overview reads "<label><value>". Some labels are kept on one
// line with a non-breaking space, so any white space matches a space.
export const expectOverviewRow = (
  scope: Page | Locator,
  row: string,
  label: string,
  value: string | number
) =>
  expect(scope.getByTestId(`${row}-overview-section-row`)).toHaveText(
    new RegExp(
      `^${escapeRegExp(label).replace(/ /g, '\\s')}\\s*${escapeRegExp(String(value))}$`
    )
  );

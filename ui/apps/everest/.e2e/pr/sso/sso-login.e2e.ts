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

import { Page, expect, test } from '@playwright/test';
import { TIMEOUTS } from '@e2e/constants';
import { dismissOnboarding } from '@e2e/utils/user';

// The Dex user from dev/resources/dex.yaml.
const { SSO_USER, SSO_PASSWORD } = process.env;

const whoami = (page: Page) =>
  page.evaluate(async () => {
    // SSO sessions keep their Everest JWT in localStorage.
    const response = await fetch('/v1/whoami', {
      headers: {
        Authorization: `Bearer ${localStorage.getItem('openeverestToken')}`,
      },
    });
    return { status: response.status, body: await response.json() };
  });

test.describe('SSO login', () => {
  test.skip(
    !SSO_USER || !SSO_PASSWORD,
    'SSO_USER and SSO_PASSWORD are not set; see dev/setup-sso-e2e.sh'
  );

  test('logs in through the OIDC provider and keeps the session', async ({
    page,
  }) => {
    const appBar = page.getByTestId('user-appbar-button');

    await page.goto('/login');
    await page.getByRole('button', { name: 'Log in with SSO' }).click();

    // Dex's login form.
    await page.waitForURL(/dex\.localhost/);
    await page.locator('#login').fill(SSO_USER!);
    await page.locator('#password').fill(SSO_PASSWORD!);
    await page.locator('#submit-login').click();

    // #4032: the token exchange succeeded, but the UI dropped its result and
    // landed back on /login.
    await expect(appBar).toBeVisible({ timeout: TIMEOUTS.ThirtySeconds });
    await expect(page).not.toHaveURL(/\/login/);
    await dismissOnboarding(page);

    const identity = await whoami(page);
    expect(identity.status).toBe(200);
    expect(identity.body).toMatchObject({
      kind: 'sso',
      issuer: 'http://dex.localhost:5556/dex',
    });

    // A reload restores the SSO session; no refresh token is involved.
    await page.reload();
    await expect(appBar).toBeVisible({ timeout: TIMEOUTS.ThirtySeconds });
    await expect(page).not.toHaveURL(/\/login/);

    await appBar.click();
    await page.getByRole('menuitem').filter({ hasText: 'Log out' }).click();
    await expect(page).toHaveURL(/\/login/);
    await expect(page.getByTestId('login-button')).toBeVisible();
  });
});

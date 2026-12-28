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

import { expect, Locator, Page } from '@playwright/test';
import { openDbCreationForm } from '@e2e/utils/db-wizard';

// The lead card: selected while no preset is picked.
export const customCard = (page: Page) =>
  page.getByRole('button', { name: /^Custom configuration/ });

// Cards that do not fit the row move behind "Browse all", so the cards are
// looked up in its dialog when it is offered (a stand may hold other presets).
export const openPresetList = async (page: Page): Promise<Locator> => {
  await expect(customCard(page)).toBeVisible();
  const browse = page.getByRole('button', { name: /^Browse all \d+ presets$/ });
  if (await browse.isVisible()) {
    await browse.click();
    return page.getByRole('dialog');
  }
  return page.locator('form');
};

export const selectNamespace = async (page: Page, namespace: string) => {
  await page.getByTestId('k8s-namespace-autocomplete').click();
  await page.getByRole('option', { name: namespace, exact: true }).click();
  await expect(page.getByTestId('text-input-k8s-namespace')).toHaveValue(
    namespace
  );
};

export const openPresetWizard = async (
  page: Page,
  provider: string,
  namespace: string
) => {
  await page.goto('/instances');
  await openDbCreationForm(page, provider);
  await expect(page.getByTestId('step-header')).toBeVisible();
  await selectNamespace(page, namespace);
};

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

import { APIRequestContext, Locator, Page } from '@playwright/test';
import { expect, test } from '@e2e/fixtures/auth';
import {
  EVEREST_CI_CLUSTER,
  EVEREST_CI_NAMESPACES,
  TIMEOUTS,
} from '@e2e/constants';
import {
  deleteInstance,
  expectOverviewRow,
  getInstance,
} from '@e2e/utils/instances';
import { getCITokenFromLocalStorage } from '@e2e/utils/localStorage';
import {
  customCard,
  openPresetList,
  openPresetWizard,
} from '@e2e/utils/preset-wizard';
import {
  applyClusterInstancePreset,
  DEFAULT_PRESET_LABEL,
  deleteClusterInstancePreset,
} from '@e2e/utils/presets';
import { waitForInstanceStatus } from '@e2e/utils/table';

// Only the PXC provider is deployed in the release lane.
const PROVIDER = 'percona-xtradb-cluster';
const NAMESPACE = EVEREST_CI_NAMESPACES.EVEREST_UI;
const PRESET_ANNOTATION = 'openeverest.io/cluster-instance-preset';
const INSTANCES_PATH = `/namespaces/${NAMESPACE}/instances`;

// These tests are expected to fail until the wizard does it. Once it does,
// Playwright reports them, and the mark has to go.
const NOT_SENT_YET =
  'The wizard does not send yet what a default preset sets and the form has no field for: https://github.com/openeverest/openeverest/issues/4102';

// PXC has one topology, and the other specs of this lane fill in its form at
// the same time. So the wizard tests use topologies of their own, which only
// their page sees: the presets and their labels are real, but match nothing
// else.
const TOPOLOGY = {
  main: 'e2e-main',
  other: 'e2e-other',
  clashing: 'e2e-clashing',
  withoutPreset: 'e2e-without-preset',
};
const REAL_TOPOLOGY = 'cluster';

const PRESET = {
  main: 'e2e-default-main',
  other: 'e2e-default-other',
  clashingA: 'e2e-default-clash-a',
  clashingB: 'e2e-default-clash-b',
  large: 'e2e-large',
};
const GOLDEN_PRESET = 'e2e-default-golden';

interface Sizing {
  nodes: number;
  cpu: number;
  memoryGi: number;
  diskGi: number;
}

// The values differ in every field, so each tells where it came from.
const FORM_DEFAULTS = { nodes: 1, cpu: 1, memoryGi: 1 };
const MAIN: Sizing = { nodes: 3, cpu: 2, memoryGi: 4, diskGi: 20 };
const OTHER: Sizing = { nodes: 5, cpu: 3, memoryGi: 6, diskGi: 40 };
const LARGE: Sizing = { nodes: 7, cpu: 8, memoryGi: 32, diskGi: 500 };

const CONFIGURATION = '[mysqld]\nmax_connections = 100';

// What the forms have no field for.
const REQUESTS = { cpu: '200m', memory: '512Mi' };
const ANTI_AFFINITY = {
  podAntiAffinity: {
    preferredDuringSchedulingIgnoredDuringExecution: [
      {
        weight: 100,
        podAffinityTerm: {
          topologyKey: 'kubernetes.io/hostname',
          labelSelector: {
            matchLabels: { 'app.kubernetes.io/component': 'pxc' },
          },
        },
      },
    ],
  },
};
const WITHOUT_A_FIELD = {
  resources: { requests: REQUESTS },
  schedulingPolicy: { affinity: ANTI_AFFINITY },
};

const presetSpec = (
  topology: string,
  { nodes, cpu, memoryGi, diskGi }: Sizing,
  otherComponents: Record<string, object> = {}
) => ({
  providerRef: { name: PROVIDER },
  topology: { type: topology },
  components: {
    engine: {
      replicas: nodes,
      resources: {
        requests: REQUESTS,
        limits: { cpu: String(cpu), memory: `${memoryGi}Gi` },
      },
      storage: { size: `${diskGi}Gi` },
      schedulingPolicy: { affinity: ANTI_AFFINITY },
      parameters: { configuration: CONFIGURATION },
    },
    ...otherComponents,
  },
});

const FIELD = {
  nodes: 'spec.components.engine.replicas',
  cpu: 'spec.components.engine.resources.limits.cpu',
  memoryGi: 'spec.components.engine.resources.limits.memory',
  diskGi: 'spec.components.engine.storage.size',
  configuration: 'spec.components.engine.parameters.configuration',
};

const topologyForm = {
  sections: {
    resources: {
      label: 'Resources',
      components: {
        nodes: {
          uiType: 'number',
          path: FIELD.nodes,
          fieldParams: {
            label: 'Number of nodes',
            defaultValue: FORM_DEFAULTS.nodes,
          },
          validation: { required: true },
        },
        cpu: {
          uiType: 'quantity',
          path: FIELD.cpu,
          fieldParams: { label: 'CPU', defaultValue: FORM_DEFAULTS.cpu },
          validation: { required: true },
        },
        memory: {
          uiType: 'quantity',
          path: FIELD.memoryGi,
          fieldParams: {
            label: 'Memory',
            unit: 'Gi',
            defaultValue: FORM_DEFAULTS.memoryGi,
          },
          validation: { required: true },
        },
        // The one sizing field the form suggests no value for.
        disk: {
          uiType: 'quantity',
          path: FIELD.diskGi,
          fieldParams: { label: 'Disk', unit: 'Gi' },
          validation: { required: true },
        },
        configuration: {
          uiType: 'text',
          path: FIELD.configuration,
          fieldParams: { label: 'Engine configuration', multiline: true },
        },
      },
      componentsOrder: ['nodes', 'cpu', 'memory', 'disk', 'configuration'],
    },
  },
};

const addTestTopologies = (page: Page, defaultTopology: string) =>
  page.route(`**/clusters/${EVEREST_CI_CLUSTER}/providers`, async (route) => {
    const response = await route.fetch();
    const list = await response.json();
    for (const { metadata, spec } of list.items) {
      if (metadata.name !== PROVIDER) continue;
      spec.defaultTopology = defaultTopology;
      for (const topology of Object.values(TOPOLOGY)) {
        spec.topologies[topology] = {};
        spec.uiSchema[topology] = topologyForm;
      }
    }
    await route.fulfill({ response, json: list });
  });

const isCreate = (method: string, url: string) =>
  method === 'POST' && new URL(url).pathname.endsWith(INSTANCES_PATH);

// The server knows nothing of the test topologies, so it is not asked to
// create in them: the request is what these tests are about.
const answerCreates = (page: Page) =>
  page.route(`**${INSTANCES_PATH}`, (route) =>
    isCreate(route.request().method(), route.request().url())
      ? route.fulfill({ status: 201, json: route.request().postDataJSON() })
      : route.fallback()
  );

// Returns the body of the create request.
const submit = async (page: Page) => {
  const request = page.waitForRequest((candidate) =>
    isCreate(candidate.method(), candidate.url())
  );
  await page.getByTestId('db-wizard-submit-button').click();
  return (await request).postDataJSON();
};

const openWizard = async (page: Page, defaultTopology: string) => {
  await addTestTopologies(page, defaultTopology);
  await answerCreates(page);
  await openPresetWizard(page, PROVIDER, NAMESPACE);
};

const switchTopology = async (page: Page, topology: string) => {
  await page.getByTestId('select-topology.type-button').click();
  await page.getByRole('option', { name: topology, exact: true }).click();
};

const openStep = (page: Page, step: string) =>
  page.getByTestId(`button-edit-preview-${step}`).click();

const field = (scope: Page | Locator, name: keyof typeof FIELD) =>
  scope.getByTestId(`text-input-${FIELD[name]}`);

const expectSizingInFields = async (scope: Page | Locator, sizing: Sizing) => {
  await expect(field(scope, 'nodes')).toHaveValue(String(sizing.nodes));
  await expect(field(scope, 'cpu')).toHaveValue(String(sizing.cpu));
  await expect(field(scope, 'memoryGi')).toHaveValue(String(sizing.memoryGi));
  await expect(field(scope, 'diskGi')).toHaveValue(String(sizing.diskGi));
};

const expectSizingInSummary = async (
  page: Page,
  { nodes, cpu, memoryGi, diskGi }: Sizing
) => {
  const summary = page.getByTestId('section-resources');
  for (const line of [
    `Number of nodes: ${nodes}`,
    `CPU: ${cpu}`,
    `Memory: ${memoryGi} Gi`,
    `Disk: ${diskGi} Gi`,
  ]) {
    await expect(summary.getByText(line, { exact: true })).toBeVisible();
  }
};

const expectSizingOnOverview = async (
  page: Page,
  { nodes, cpu, memoryGi, diskGi }: Sizing
) => {
  const resources = page.getByTestId('resources-overview-section');
  await expectOverviewRow(
    resources,
    'number-of-nodes',
    'Number of nodes',
    nodes
  );
  await expectOverviewRow(resources, 'cpu', 'CPU', cpu);
  await expectOverviewRow(resources, 'memory', 'Memory', `${memoryGi} Gi`);
  await expectOverviewRow(resources, 'disk', 'Disk', `${diskGi} Gi`);
};

// The parts of an engine component that say its size.
const sizingOf = ({ nodes, cpu, memoryGi, diskGi }: Sizing) => ({
  replicas: nodes,
  resources: { limits: { cpu: String(cpu), memory: `${memoryGi}Gi` } },
  storage: { size: `${diskGi}Gi` },
});

const expectFilledFrom = (page: Page, preset: string) =>
  expect(customCard(page)).toContainText(
    `Pre-filled from the default preset “${preset}”`
  );
const expectNotFilledFromPreset = (page: Page) =>
  expect(customCard(page)).toContainText('Set every field yourself.');

const presetCard = (list: Locator, preset: string) =>
  list.getByRole('button', { name: new RegExp(`^${preset}\\s*Cluster-wide`) });

test.describe('Default preset', { tag: '@release' }, () => {
  // Without it a click on something that is not there waits out the whole test
  // timeout, which the golden sets to half an hour.
  test.use({ actionTimeout: TIMEOUTS.ThirtySeconds });

  // The list the wizard goes to after a create requests the providers again. A
  // test that ends meanwhile would fail on a route left in the middle of it.
  test.afterEach(({ page }) => page.unrouteAll({ behavior: 'ignoreErrors' }));

  test.describe('in the create wizard', () => {
    // One worker, in order: the tests share the presets created below.
    test.describe.configure({ mode: 'default' });

    test.beforeAll(() => {
      const asDefault = { [DEFAULT_PRESET_LABEL]: 'true' };
      applyClusterInstancePreset(
        PRESET.main,
        presetSpec(TOPOLOGY.main, MAIN),
        asDefault
      );
      applyClusterInstancePreset(
        PRESET.other,
        presetSpec(TOPOLOGY.other, OTHER),
        asDefault
      );
      for (const name of [PRESET.clashingA, PRESET.clashingB]) {
        applyClusterInstancePreset(
          name,
          presetSpec(TOPOLOGY.clashing, OTHER),
          asDefault
        );
      }
      applyClusterInstancePreset(
        PRESET.large,
        presetSpec(TOPOLOGY.other, LARGE)
      );
    });

    test.afterAll(() => {
      Object.values(PRESET).forEach(deleteClusterInstancePreset);
    });

    test('fills in an editable form, and the changes of the user are sent', async ({
      page,
    }) => {
      const changed = { ...MAIN, diskGi: 25 };
      await openWizard(page, TOPOLOGY.main);

      await expectFilledFrom(page, PRESET.main);
      await expect(customCard(page)).toHaveAttribute('aria-pressed', 'true');
      await expectSizingInSummary(page, MAIN);
      const list = await openPresetList(page);
      await expect(presetCard(list, PRESET.main)).toContainText('Default');
      await expect(presetCard(list, PRESET.large)).not.toContainText('Default');
      await page.keyboard.press('Escape');

      await openStep(page, 'resources');
      await expectSizingInFields(page, MAIN);
      await field(page, 'diskGi').fill(String(changed.diskGi));
      await expectSizingInSummary(page, changed);

      const { metadata, spec } = await submit(page);
      expect(metadata.annotations).toEqual({
        [PRESET_ANNOTATION]: PRESET.main,
      });
      expect(spec.topology).toEqual({ type: TOPOLOGY.main });
      expect(spec.components.engine).toMatchObject(sizingOf(changed));
    });

    test('does not bring back a value the user cleared', async ({ page }) => {
      await openWizard(page, TOPOLOGY.main);
      await expectFilledFrom(page, PRESET.main);

      await openStep(page, 'resources');
      await expect(field(page, 'configuration')).toHaveValue(CONFIGURATION);
      await field(page, 'configuration').fill('');

      const { spec } = await submit(page);
      expect(spec.components.engine).toMatchObject(sizingOf(MAIN));
      expect(spec.components.engine.parameters?.configuration).toBeUndefined();
    });

    test('is sent with what the form has no field for', async ({ page }) => {
      test.fail(true, NOT_SENT_YET);
      await openWizard(page, TOPOLOGY.main);
      await expectFilledFrom(page, PRESET.main);

      const { spec } = await submit(page);

      expect(spec.components.engine).toMatchObject(WITHOUT_A_FIELD);
    });

    test('changes with the topology', async ({ page }) => {
      await openWizard(page, TOPOLOGY.main);
      await expectFilledFrom(page, PRESET.main);

      await switchTopology(page, TOPOLOGY.other);

      await expectFilledFrom(page, PRESET.other);
      await expectSizingInSummary(page, OTHER);
      const { metadata, spec } = await submit(page);
      expect(metadata.annotations).toEqual({
        [PRESET_ANNOTATION]: PRESET.other,
      });
      expect(spec.components.engine).toMatchObject(sizingOf(OTHER));
    });

    test('does not replace the sizing the user entered', async ({ page }) => {
      const disk = '25';
      await openWizard(page, TOPOLOGY.main);
      await expectFilledFrom(page, PRESET.main);
      await openStep(page, 'resources');
      await field(page, 'diskGi').fill(disk);
      await openStep(page, 'basic-information');

      await switchTopology(page, TOPOLOGY.other);

      await expectNotFilledFromPreset(page);
      const { metadata, spec } = await submit(page);
      // The instance does not come from a preset any more.
      expect(metadata).not.toHaveProperty('annotations');
      expect(spec.topology).toEqual({ type: TOPOLOGY.other });
      expect(spec.components.engine.storage.size).toBe(`${disk}Gi`);
    });

    test('is not chosen between several, which the wizard names', async ({
      page,
    }) => {
      await openWizard(page, TOPOLOGY.clashing);

      const warning = page
        .getByRole('alert')
        .filter({ hasText: 'Several presets are marked as the default' });
      await expect(warning).toContainText(TOPOLOGY.clashing);
      await expect(warning).toContainText(PRESET.clashingA);
      await expect(warning).toContainText(PRESET.clashingB);
      await expect(warning).toContainText(DEFAULT_PRESET_LABEL);
      await expectNotFilledFromPreset(page);
      await openStep(page, 'resources');
      await expect(field(page, 'nodes')).toHaveValue(
        String(FORM_DEFAULTS.nodes)
      );
      await expect(field(page, 'diskGi')).toHaveValue('');
    });

    test('when there is none, leaves the defaults of the form, and what has no default to the user', async ({
      page,
    }) => {
      const sizing = { ...FORM_DEFAULTS, diskGi: 15 };
      await openWizard(page, TOPOLOGY.withoutPreset);

      await expectNotFilledFromPreset(page);
      await expect(page.getByTestId('db-wizard-submit-button')).toBeDisabled();
      await expect(page.getByTestId('preview-error-resources')).toBeVisible();
      await openStep(page, 'resources');
      await expect(field(page, 'nodes')).toHaveValue(String(sizing.nodes));
      await expect(field(page, 'cpu')).toHaveValue(String(sizing.cpu));
      await expect(field(page, 'memoryGi')).toHaveValue(
        String(sizing.memoryGi)
      );
      await expect(field(page, 'diskGi')).toHaveValue('');

      await field(page, 'diskGi').fill(String(sizing.diskGi));

      await expectSizingInSummary(page, sizing);
      const { metadata, spec } = await submit(page);
      expect(metadata).not.toHaveProperty('annotations');
      expect(spec.components.engine).toMatchObject(sizingOf(sizing));
    });

    test('fills in the form once a list that failed is loaded again', async ({
      page,
    }) => {
      // The real API does not fail on demand.
      let listFails = true;
      await page.route('**/cluster-instance-presets*', (route) =>
        listFails
          ? route.fulfill({ status: 500, json: { message: 'failed to list' } })
          : route.fallback()
      );
      await openWizard(page, TOPOLOGY.main);
      const loadError = page
        .getByRole('alert')
        .filter({ hasText: "resets didn't load." });
      await expect(loadError).toBeVisible();
      await expectNotFilledFromPreset(page);

      listFails = false;
      await loadError.getByRole('button', { name: 'Retry' }).click();

      await expectFilledFrom(page, PRESET.main);
      await expectSizingInSummary(page, MAIN);
    });

    test('is what the form goes back to when a picked preset is cleared', async ({
      page,
    }) => {
      await openWizard(page, TOPOLOGY.main);
      await expectFilledFrom(page, PRESET.main);

      await presetCard(await openPresetList(page), PRESET.large).click();
      await expectSizingInSummary(page, LARGE);
      // A picked preset is created as it is.
      await expect(page.getByTestId('config-more-button')).toBeDisabled();

      await customCard(page).click();

      await expectFilledFrom(page, PRESET.main);
      await expectSizingInSummary(page, MAIN);
      await openStep(page, 'resources');
      await expectSizingInFields(page, MAIN);
    });
  });

  // The whole way of the values on a real instance: from the wizard, through
  // the running instance, to an edit of it.
  test.describe('golden (PXC)', () => {
    test.setTimeout(TIMEOUTS.ThirtyMinutes);

    const FROM_PRESET = 'e2e-default-preset';
    const WITHOUT_PRESET = 'e2e-no-default-preset';
    const GOLDEN: Sizing = { nodes: 3, cpu: 1, memoryGi: 2, diskGi: 2 };
    // The user changes the nodes and the memory, which also keeps the instance
    // small.
    const CREATED: Sizing = { ...GOLDEN, nodes: 1, memoryGi: 1 };
    const PROXY = { type: 'haproxy', replicas: 1 };

    // A label on a PXC preset would fill in the wizard of every spec that runs
    // at the same time. So the label is put on in what this page is answered,
    // which also hides a default preset the provider may ship.
    const setDefaultPreset = (page: Page, name?: string) =>
      page.route('**/cluster-instance-presets*', async (route) => {
        const response = await route.fetch();
        const list = await response.json();
        for (const { metadata, spec } of list.items) {
          if (spec.topology?.type !== REAL_TOPOLOGY) continue;
          metadata.labels = {
            ...metadata.labels,
            [DEFAULT_PRESET_LABEL]: String(metadata.name === name),
          };
        }
        await route.fulfill({ response, json: list });
      });

    // The golden may outlive a token, so each call takes a fresh one.
    const readInstance = async (request: APIRequestContext, name: string) =>
      getInstance(request, await getCITokenFromLocalStorage(), NAMESPACE, name);
    const removeInstance = async (request: APIRequestContext, name: string) =>
      deleteInstance(
        request,
        await getCITokenFromLocalStorage(),
        NAMESPACE,
        name
      );

    test.describe('with a default preset', () => {
      // Each step works on the instance the first one creates. Waiting for an
      // instance a second time would not turn a stuck one green.
      test.describe.configure({ mode: 'serial', retries: 0 });

      test.beforeAll(async ({ request }) => {
        await removeInstance(request, FROM_PRESET);
        applyClusterInstancePreset(
          GOLDEN_PRESET,
          presetSpec(REAL_TOPOLOGY, GOLDEN, { proxy: PROXY })
        );
      });

      test.afterAll(async ({ request }) => {
        await removeInstance(request, FROM_PRESET);
        deleteClusterInstancePreset(GOLDEN_PRESET);
      });

      test('brings up an instance with the values of the preset and the changes of the user', async ({
        page,
        request,
      }) => {
        const created = { engine: sizingOf(CREATED), proxy: PROXY };
        await setDefaultPreset(page, GOLDEN_PRESET);
        await openPresetWizard(page, PROVIDER, NAMESPACE);
        await expectFilledFrom(page, GOLDEN_PRESET);
        await expectSizingInSummary(page, GOLDEN);
        await page.getByTestId('text-input-db-name').fill(FROM_PRESET);
        await openStep(page, 'resources');
        await expectSizingInFields(page, GOLDEN);
        await field(page, 'nodes').fill(String(CREATED.nodes));
        await field(page, 'memoryGi').fill(String(CREATED.memoryGi));
        await expectSizingInSummary(page, CREATED);
        await openStep(page, 'basic-information');

        const sent = await submit(page);

        expect(sent.metadata).toEqual({
          name: FROM_PRESET,
          annotations: { [PRESET_ANNOTATION]: GOLDEN_PRESET },
        });
        expect(sent.spec.components).toMatchObject(created);
        // The wizard goes to the list once the create request succeeds.
        await page.waitForURL('**/instances', {
          timeout: TIMEOUTS.ThirtySeconds,
        });
        await waitForInstanceStatus(
          page,
          FROM_PRESET,
          'Ready',
          TIMEOUTS.FifteenMinutes
        );
        const stored = await readInstance(request, FROM_PRESET);
        expect(stored.metadata.annotations).toMatchObject({
          [PRESET_ANNOTATION]: GOLDEN_PRESET,
        });
        expect(stored.spec.components).toMatchObject(created);
      });

      test('shows these values on the overview', async ({ page }) => {
        await page.goto(`/instances/${NAMESPACE}/${FROM_PRESET}/overview`);

        await expect(page.getByTestId(`${FROM_PRESET}-status`)).toHaveText(
          'Ready'
        );
        await expectSizingOnOverview(page, CREATED);
        const proxy = page.getByTestId('proxy-overview-section');
        await expectOverviewRow(proxy, 'proxy-type', 'Proxy type', PROXY.type);
        await expectOverviewRow(
          proxy,
          'number-of-proxy-nodes',
          'Number of proxy nodes',
          PROXY.replicas
        );
      });

      test('keeps what the form has no field for', async ({ request }) => {
        test.fail(true, NOT_SENT_YET);

        const { spec } = await readInstance(request, FROM_PRESET);

        expect(spec.components.engine).toMatchObject(WITHOUT_A_FIELD);
      });

      test('opens for an edit with these values, and changes only what the user does', async ({
        page,
        request,
      }) => {
        const edited: Sizing = { ...CREATED, memoryGi: 2 };
        const { spec: before } = await readInstance(request, FROM_PRESET);
        await page.goto(`/instances/${NAMESPACE}/${FROM_PRESET}/overview`);
        await page.getByTestId('resources-edit-button').click();
        const dialog = page.getByRole('dialog');
        await expectSizingInFields(dialog, CREATED);

        await field(dialog, 'memoryGi').fill(String(edited.memoryGi));
        await dialog.getByRole('button', { name: 'Save' }).click();
        await expect(dialog).toBeHidden();

        await expectSizingOnOverview(page, edited);
        const { spec: after } = await readInstance(request, FROM_PRESET);
        const expected = structuredClone(before);
        expected.components.engine.resources.limits.memory = `${edited.memoryGi}Gi`;
        expect(after).toEqual(expected);
      });
    });

    // Without a default preset the form suggests what the provider declares.
    // Those values may not fit the stand, so nothing waits for the instance:
    // the overview shows what it was created with.
    test('without a default preset creates an instance with the defaults of the form', async ({
      page,
      request,
    }) => {
      const providers = await request.get(
        `/v1/clusters/${EVEREST_CI_CLUSTER}/providers`,
        {
          headers: {
            Authorization: `Bearer ${await getCITokenFromLocalStorage()}`,
          },
        }
      );
      const provider = (await providers.json()).items.find(
        (item: { metadata: { name: string } }) =>
          item.metadata.name === PROVIDER
      );
      const { nodes, nodesResources } =
        provider.spec.uiSchema[REAL_TOPOLOGY].sections.resources.components;
      const { cpu, memory, disk } = nodesResources.components;
      const defaults: Sizing = {
        nodes: nodes.fieldParams.defaultValue,
        cpu: cpu.fieldParams.defaultValue,
        memoryGi: memory.fieldParams.defaultValue,
        diskGi: disk.fieldParams.defaultValue,
      };
      await removeInstance(request, WITHOUT_PRESET);

      try {
        await setDefaultPreset(page);
        await openPresetWizard(page, PROVIDER, NAMESPACE);
        await expectSizingInSummary(page, defaults);
        await page.getByTestId('text-input-db-name').fill(WITHOUT_PRESET);

        const sent = await submit(page);

        expect(sent.metadata).toEqual({ name: WITHOUT_PRESET });
        expect(sent.spec.components.engine).toMatchObject(sizingOf(defaults));
        await page.waitForURL('**/instances', {
          timeout: TIMEOUTS.ThirtySeconds,
        });
        await page.goto(`/instances/${NAMESPACE}/${WITHOUT_PRESET}/overview`);
        await expectSizingOnOverview(page, defaults);
      } finally {
        await removeInstance(request, WITHOUT_PRESET);
      }
    });
  });
});

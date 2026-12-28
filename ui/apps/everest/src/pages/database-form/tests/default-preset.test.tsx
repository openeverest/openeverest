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

import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import {
  QueryClient,
  QueryClientProvider,
  type UseQueryOptions,
} from '@tanstack/react-query';
import {
  AxiosError,
  AxiosHeaders,
  type InternalAxiosRequestConfig,
} from 'axios';
import { ThemeContextProvider, everestThemeOptions } from '@percona/design';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { api } from 'api/api';
import { FieldType } from 'components/ui-generator/ui-generator.types';
import type { ClusterInstancePreset } from 'shared-types/api.types';
import { DatabasePage } from '../database-form';
import {
  DEFAULT_PRESET_LABEL,
  PRESET_ANNOTATION_BY_SCOPE,
  PresetScope,
} from '../preset-selection';

vi.mock('hooks/api/self-access-reviews', async (importOriginal) => {
  const { useQuery } = await import('@tanstack/react-query');
  const review = { isLoading: false, isDenied: false };
  const reviews = {
    allNamespaces: ['dev'],
    authorizedNamespaces: ['dev'],
    isLoading: false,
    isError: false,
  };
  return {
    ...(await importOriginal<typeof import('hooks/api/self-access-reviews')>()),
    useNamespaceOperationReviews: () => reviews,
    useReviewedQuery: (_review: unknown, options: UseQueryOptions) => ({
      ...useQuery(options),
      review,
    }),
  };
});

const FIELD_PATHS = {
  Disk: 'spec.components.engine.storage.size',
  Nodes: 'spec.components.engine.replicas',
  Routers: 'spec.components.proxy.replicas',
};

const numberField = (
  label: string,
  path: string,
  { defaultValue, unit }: { defaultValue?: number; unit?: string } = {}
) => ({
  uiType: FieldType.Number,
  path,
  fieldParams: {
    label,
    ...(defaultValue !== undefined && { defaultValue }),
    ...(unit && { badge: unit, badgeToApi: true }),
  },
  validation: { required: true },
});

const diskField = (defaultValue?: number) =>
  numberField('Disk', FIELD_PATHS.Disk, {
    defaultValue,
    unit: 'Gi',
  });

const makeProvider = ({ defaultDisk }: { defaultDisk?: number } = {}) => {
  const engineFields = {
    nodes: numberField('Nodes', FIELD_PATHS.Nodes, {
      defaultValue: 1,
    }),
    disk: diskField(defaultDisk),
    storageClass: {
      uiType: FieldType.Select,
      path: 'spec.components.engine.storage.storageClass',
      fieldParams: { label: 'Storage class' },
      dataSource: { provider: 'storageClasses' },
      validation: { required: true },
    },
  };
  return {
    metadata: { name: 'psmdb' },
    spec: {
      topologies: { replicaSet: {}, sharded: {} },
      uiSchema: {
        replicaSet: {
          sections: {
            resources: { label: 'Resources', components: engineFields },
          },
        },
        sharded: {
          sections: {
            resources: {
              label: 'Resources',
              components: {
                ...engineFields,
                routers: numberField('Routers', FIELD_PATHS.Routers, {
                  defaultValue: 1,
                }),
              },
            },
          },
        },
      },
    },
  };
};

interface PresetInput {
  name: string;
  topology: string;
  isDefault?: boolean;
  nodes: number;
  disk: string;
  routers?: number;
}

const makePreset = ({
  name,
  topology,
  isDefault = true,
  nodes,
  disk,
  routers,
}: PresetInput): ClusterInstancePreset => ({
  metadata: {
    name,
    ...(isDefault && { labels: { [DEFAULT_PRESET_LABEL]: 'true' } }),
  },
  spec: {
    providerRef: { name: 'psmdb' },
    topology: { type: topology },
    components: {
      engine: { replicas: nodes, storage: { size: disk } },
      ...(routers !== undefined && { proxy: { replicas: routers } }),
    },
  },
});

const replicaSetDefault = makePreset({
  name: 'rs-default',
  topology: 'replicaSet',
  nodes: 3,
  disk: '25Gi',
});
const shardedDefault = makePreset({
  name: 'sharded-default',
  topology: 'sharded',
  nodes: 5,
  disk: '100Gi',
  routers: 2,
});
const largeSharded = makePreset({
  name: 'large',
  topology: 'sharded',
  isDefault: false,
  nodes: 7,
  disk: '500Gi',
});

const originalAdapter = api.defaults.adapter;
afterEach(() => {
  api.defaults.adapter = originalAdapter;
});

const respondWith = (config: InternalAxiosRequestConfig, data: unknown) => ({
  data,
  status: 200,
  statusText: '',
  headers: new AxiosHeaders(),
  config,
});

interface WizardOptions {
  provider?: ReturnType<typeof makeProvider>;
  presets?: ClusterInstancePreset[] | Promise<ClusterInstancePreset[]>;
  presetsForbidden?: boolean;
}

const openWizard = ({
  provider = makeProvider(),
  presets = [],
  presetsForbidden = false,
}: WizardOptions) => {
  const created: Array<Record<string, unknown>> = [];

  api.defaults.adapter = async (config) => {
    const url = config.url ?? '';
    if (config.method === 'post' && url.endsWith('/instances')) {
      created.push(JSON.parse(config.data));
      return respondWith(config, {});
    }
    if (url.includes('/cluster-instance-presets')) {
      if (presetsForbidden) {
        const response = { ...respondWith(config, {}), status: 403 };
        throw new AxiosError('', '403', config, null, response);
      }
      return respondWith(config, { items: await presets });
    }
    if (url.endsWith('/namespaces')) return respondWith(config, ['dev']);
    if (url.includes('storage-classes')) {
      return respondWith(config, {
        items: [{ metadata: { name: 'standard' } }],
      });
    }
    return respondWith(config, { items: [] });
  };

  const router = createMemoryRouter(
    [
      { path: '/instances/new', element: <DatabasePage /> },
      { path: '/instances', element: <p>Instances page</p> },
    ],
    {
      initialEntries: [
        { pathname: '/instances/new', state: { selectedDbProvider: provider } },
      ],
    }
  );
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <ThemeContextProvider themeOptions={everestThemeOptions}>
        <RouterProvider router={router} />
      </ThemeContextProvider>
    </QueryClientProvider>
  );
  return { created, router };
};

const createButton = () => screen.getByTestId('db-wizard-submit-button');
const openResources = () =>
  fireEvent.click(screen.getByTestId('config-more-button'));
const goBack = () =>
  fireEvent.click(screen.getByTestId('db-wizard-previous-button'));
type FieldLabel = keyof typeof FIELD_PATHS;
const field = (label: FieldLabel) =>
  screen.findByTestId(`text-input-${FIELD_PATHS[label]}`);
// The form marks a field dirty asynchronously, after validating it.
const typeInto = async (label: FieldLabel, value: number) => {
  const input = await field(label);
  await act(async () => {
    fireEvent.change(input, { target: { value: String(value) } });
  });
};
const leaveWarning = () =>
  screen.findByText('Are you sure you want to cancel?');
const switchTopology = async (topology: string) =>
  fireEvent.change(await screen.findByTestId('select-input-topology.type'), {
    target: { value: topology },
  });
const formIsFilledFrom = (presetName: string) =>
  screen.findByText(new RegExp(`Pre-filled from .*“${presetName}”`));
// jsdom has no layout, so every card is behind "Browse all".
const pickCard = async (title: string) => {
  fireEvent.click(await screen.findByText(/^Browse all/));
  await screen.findByText('Choose a preset');
  // The dialog comes last in the document, after the cards of the page.
  const cards = screen.getAllByText(title);
  fireEvent.click(cards[cards.length - 1]);
  await waitFor(() =>
    expect(screen.queryByText('Choose a preset')).not.toBeInTheDocument()
  );
};

describe('the default preset in the create wizard', () => {
  it('fills an editable form, and the edited values are created', async () => {
    const { created } = openWizard({
      presets: [shardedDefault, replicaSetDefault],
    });
    await formIsFilledFrom('rs-default');

    openResources();
    expect(await field('Disk')).toHaveValue(25);
    expect(await field('Nodes')).toHaveValue(3);
    await typeInto('Disk', 50);
    await waitFor(() => expect(createButton()).toBeEnabled());
    fireEvent.click(createButton());

    await waitFor(() => expect(created).toHaveLength(1));
    expect(created[0]).toMatchObject({
      metadata: {
        annotations: {
          [PRESET_ANNOTATION_BY_SCOPE[PresetScope.Cluster]]: 'rs-default',
        },
      },
      spec: {
        topology: { type: 'replicaSet' },
        components: {
          engine: {
            replicas: 3,
            storage: { size: '50Gi' },
          },
        },
      },
    });
  });

  // The storage class is selected on a step the user never opens here.
  it('can be created from the first step, with the options it leaves open selected', async () => {
    let deliver: (presets: ClusterInstancePreset[]) => void = () => {};
    const { created } = openWizard({
      presets: new Promise((resolve) => {
        deliver = resolve;
      }),
    });
    // The wizard has selected it before the preset fills the form.
    expect(await screen.findByText(/standard/)).toBeInTheDocument();
    await act(async () => deliver([replicaSetDefault]));
    await formIsFilledFrom('rs-default');
    await waitFor(() => expect(createButton()).toBeEnabled());

    fireEvent.click(createButton());

    await waitFor(() => expect(created).toHaveLength(1));
    expect(created[0]).toMatchObject({
      spec: {
        components: {
          engine: { storage: { size: '25Gi', storageClass: 'standard' } },
        },
      },
    });
  });

  it('brings its backups and monitoring into the created instance', async () => {
    const schedule = { name: 'daily', cron: '0 0 * * *', enabled: true };
    const destination = { name: 'pmm', destinationRef: { name: 'pmm' } };
    const { created } = openWizard({
      presets: [
        {
          ...replicaSetDefault,
          spec: {
            ...replicaSetDefault.spec,
            backup: {
              enabled: true,
              classRef: { name: 'psmdb-backup' },
              storages: [{ storageRef: { name: 's3' }, schedules: [schedule] }],
            },
            monitoring: { destinations: [destination] },
          },
        },
      ],
    });
    await formIsFilledFrom('rs-default');
    await waitFor(() => expect(createButton()).toBeEnabled());

    fireEvent.click(createButton());

    await waitFor(() => expect(created).toHaveLength(1));
    expect(created[0]).toMatchObject({
      spec: {
        backup: {
          enabled: true,
          classRef: { name: 'psmdb-backup' },
          storages: [{ storageRef: { name: 's3' }, schedules: [schedule] }],
        },
        monitoring: { destinations: [destination] },
      },
    });
  });

  it('asks before leaving a form the user has changed', async () => {
    const { router } = openWizard({ presets: [replicaSetDefault] });
    await formIsFilledFrom('rs-default');

    openResources();
    await typeInto('Disk', 50);
    await act(() => router.navigate('/instances'));
    expect(await leaveWarning()).toBeInTheDocument();
  });

  it('lets the user leave an untouched pre-filled form', async () => {
    const { router } = openWizard({ presets: [replicaSetDefault] });
    await formIsFilledFrom('rs-default');

    await act(() => router.navigate('/instances'));

    expect(await screen.findByText('Instances page')).toBeInTheDocument();
  });

  it('keeps what the user typed before the presets arrived, still as unsaved', async () => {
    let deliver: (presets: ClusterInstancePreset[]) => void = () => {};
    const { router } = openWizard({
      provider: makeProvider({ defaultDisk: 10 }),
      presets: new Promise((resolve) => {
        deliver = resolve;
      }),
    });
    fireEvent.change(await screen.findByTestId('text-input-db-name'), {
      target: { value: 'orders' },
    });
    openResources();
    await typeInto('Disk', 40);
    // Creating now would skip the default preset.
    expect(createButton()).toBeDisabled();

    await act(async () => deliver([replicaSetDefault]));

    await waitFor(async () => expect(await field('Nodes')).toHaveValue(3));
    expect(await field('Disk')).toHaveValue(40);
    await waitFor(() => expect(createButton()).toBeEnabled());
    goBack();
    expect(await screen.findByTestId('text-input-db-name')).toHaveValue(
      'orders'
    );

    await act(() => router.navigate('/instances'));
    expect(await leaveWarning()).toBeInTheDocument();
  });

  it('follows the topology and keeps edits that are not sizing', async () => {
    openWizard({ presets: [replicaSetDefault, shardedDefault] });
    await formIsFilledFrom('rs-default');
    openResources();
    await typeInto('Nodes', 9);
    goBack();

    await switchTopology('sharded');

    await formIsFilledFrom('sharded-default');
    openResources();
    expect(await field('Disk')).toHaveValue(100);
    expect(await field('Routers')).toHaveValue(2);
    expect(await field('Nodes')).toHaveValue(9);
  });

  it('gives way to sizing the user entered, through every topology switch', async () => {
    const { created } = openWizard({
      presets: [replicaSetDefault, shardedDefault],
    });
    await formIsFilledFrom('rs-default');
    openResources();
    await typeInto('Disk', 50);
    goBack();

    await switchTopology('sharded');
    expect(
      await screen.findByText('Set every field yourself.')
    ).toBeInTheDocument();
    openResources();
    expect(await field('Disk')).toHaveValue(50);
    expect(await field('Routers')).toHaveValue(1);
    goBack();

    await switchTopology('replicaSet');
    openResources();
    expect(await field('Disk')).toHaveValue(50);

    await waitFor(() => expect(createButton()).toBeEnabled());
    fireEvent.click(createButton());
    await waitFor(() => expect(created).toHaveLength(1));
    // The instance does not come from a preset any more.
    expect(created[0].metadata).not.toHaveProperty('annotations');
  });

  it('takes its values with it when the new topology has no default', async () => {
    openWizard({ presets: [replicaSetDefault] });
    await formIsFilledFrom('rs-default');

    await switchTopology('sharded');

    expect(
      await screen.findByText('Set every field yourself.')
    ).toBeInTheDocument();
    openResources();
    expect(await field('Disk')).toHaveValue(null);
    expect(await field('Nodes')).toHaveValue(1);
    expect(createButton()).toBeDisabled();
  });

  it('is not chosen between several, which are named instead', async () => {
    const rival = makePreset({
      name: 'team-default',
      topology: 'replicaSet',
      nodes: 7,
      disk: '70Gi',
    });
    openWizard({
      provider: makeProvider({ defaultDisk: 10 }),
      presets: [replicaSetDefault, rival],
    });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      /“rs-default”, “team-default”/
    );
    openResources();
    expect(await field('Disk')).toHaveValue(10);
  });

  it.each([
    { name: 'there is none', options: { presets: [] } },
    { name: 'presets are forbidden', options: { presetsForbidden: true } },
  ])('leaves the schema defaults when $name', async ({ options }) => {
    openWizard({ provider: makeProvider({ defaultDisk: 10 }), ...options });
    await waitFor(() => expect(createButton()).toBeEnabled());

    openResources();

    expect(await field('Disk')).toHaveValue(10);
  });

  it('leaves the disk size to the user when neither it nor the schema sets one', async () => {
    openWizard({
      presets: [
        // How the API returns an unset size.
        makePreset({
          name: 'no-disk',
          topology: 'replicaSet',
          nodes: 3,
          disk: '0',
        }),
      ],
    });
    await formIsFilledFrom('no-disk');
    expect(createButton()).toBeDisabled();

    openResources();
    expect(await field('Disk')).toHaveValue(null);
    await typeInto('Disk', 20);

    await waitFor(() => expect(createButton()).toBeEnabled());
  });

  it('is what the form goes back to when a picked card is cleared', async () => {
    openWizard({ presets: [replicaSetDefault, shardedDefault, largeSharded] });
    await formIsFilledFrom('rs-default');

    await pickCard('large');
    await waitFor(async () =>
      expect(
        await screen.findByTestId('select-input-topology.type')
      ).toHaveValue('sharded')
    );
    expect(screen.getByText('Configure more options')).toBeDisabled();
    await pickCard('Custom configuration');

    await waitFor(async () =>
      expect(
        await screen.findByTestId('select-input-topology.type')
      ).toHaveValue('replicaSet')
    );
    await formIsFilledFrom('rs-default');
    openResources();
    expect(await field('Disk')).toHaveValue(25);
    expect(await field('Nodes')).toHaveValue(3);
  });
});

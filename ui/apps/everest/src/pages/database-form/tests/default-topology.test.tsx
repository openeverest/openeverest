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

import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import {
  QueryClient,
  QueryClientProvider,
  type UseQueryOptions,
} from '@tanstack/react-query';
import { AxiosHeaders } from 'axios';
import { ThemeContextProvider, everestThemeOptions } from '@openeverest/design';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { api } from 'api/api';
import { FieldType } from 'components/ui-generator/ui-generator.types';
import type { Instance } from 'shared-types/api.types';
import { DatabasePage } from '../database-form';
import { buildRestoreNavigationRouteState } from '../restore-navigation-state';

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

const formWith = (label: string, path: string) => ({
  sections: {
    resources: {
      label: 'Resources',
      components: {
        nodes: { uiType: FieldType.Number, path, fieldParams: { label } },
      },
    },
  },
});

const makeProvider = (defaultTopology?: string) => ({
  metadata: { name: 'psmdb' },
  spec: {
    ...(defaultTopology && { defaultTopology }),
    topologies: { replicaSet: {}, sharded: {}, standalone: {} },
    uiSchema: {
      replicaSet: formWith('Nodes', 'spec.components.engine.replicas'),
      sharded: formWith('Shards', 'spec.components.proxy.replicas'),
    },
  },
});

const sourceInstance: Instance = {
  metadata: { name: 'orders', namespace: 'dev' },
  spec: {
    providerRef: { name: 'psmdb' },
    components: { proxy: { replicas: 4 } },
  },
};

const originalAdapter = api.defaults.adapter;
afterEach(() => {
  api.defaults.adapter = originalAdapter;
});

const openWizard = (
  state: unknown,
  provider: ReturnType<typeof makeProvider>
) => {
  api.defaults.adapter = async (config) => {
    const url = config.url ?? '';
    const respond = () => {
      if (url.endsWith('/providers')) return { items: [provider] };
      if (url.endsWith('/instances/orders')) return sourceInstance;
      if (url.endsWith('/namespaces')) return ['dev'];
      return { items: [] };
    };
    return {
      data: respond(),
      status: 200,
      statusText: '',
      headers: new AxiosHeaders(),
      config,
    };
  };
  const router = createMemoryRouter(
    [{ path: '/instances/new', element: <DatabasePage /> }],
    { initialEntries: [{ pathname: '/instances/new', state }] }
  );
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ThemeContextProvider themeOptions={everestThemeOptions}>
        <RouterProvider router={router} />
      </ThemeContextProvider>
    </QueryClientProvider>
  );
};

const topologyInput = () => screen.findByTestId('select-input-topology.type');

describe("the wizard's topology", () => {
  it.each([
    { name: 'the declared default', declared: 'sharded', expected: 'sharded' },
    { name: 'the first one when none is declared', expected: 'replicaSet' },
  ])('starts as $name', async ({ declared, expected }) => {
    const provider = makeProvider(declared);
    openWizard({ selectedDbProvider: provider }, provider);

    expect(await topologyInput()).toHaveValue(expected);
  });

  it('blocks a default without a form until the user picks another', async () => {
    const provider = makeProvider('standalone');
    openWizard({ selectedDbProvider: provider }, provider);

    expect(await topologyInput()).toHaveValue('standalone');
    expect(
      await screen.findByText("This topology can't be set up here.")
    ).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Create' })).toBeDisabled();

    fireEvent.change(await topologyInput(), {
      target: { value: 'replicaSet' },
    });

    expect(await screen.findByText(/Nodes/)).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Create' })).toBeEnabled()
    );
  });

  it('stays what the user picks over the default', async () => {
    const provider = makeProvider('sharded');
    openWizard({ selectedDbProvider: provider }, provider);

    fireEvent.change(await topologyInput(), {
      target: { value: 'replicaSet' },
    });

    expect(await screen.findByText(/Nodes/)).toBeInTheDocument();
    expect(await topologyInput()).toHaveValue('replicaSet');
  });

  it("is the provider's default when the restored instance names none", async () => {
    openWizard(
      buildRestoreNavigationRouteState('orders', 'dev', {
        type: 'Backup',
        backupName: 'daily-1',
      }),
      makeProvider('sharded')
    );

    expect(await screen.findByText('Shards: 4')).toBeInTheDocument();
    expect(await topologyInput()).toHaveValue('sharded');
  });
});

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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ThemeContextProvider, everestThemeOptions } from '@percona/design';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import {
  FieldType,
  TopologyUISchemas,
} from 'components/ui-generator/ui-generator.types';
import { DatabasePage } from '../database-form';

vi.mock('hooks/api/namespaces/useNamespaces', () => {
  const result = { data: ['default'], isLoading: false };
  return { useNamespaces: () => result };
});

vi.mock('hooks/api/db-instances/useDbInstanceList', () => {
  const results: never[] = [];
  return {
    DB_INSTANCES_QUERY_KEY: 'instances',
    useInstancesForNamespaces: () => results,
  };
});

vi.mock('hooks/api/db-instances/useCreateDbInstance', () => {
  const mutation = { mutate: vi.fn(), isPending: false };
  return { useCreateDbInstance: () => mutation };
});

vi.mock('hooks/api/plugins/useSubmitPluginInstanceConfig', () => {
  const mutation = { mutate: vi.fn() };
  return { useSubmitPluginInstanceConfig: () => mutation };
});

vi.mock('hooks/api/backup-classes/useBackupClasses', () => {
  const result = { data: [] };
  return { useBackupClassesList: () => result };
});

vi.mock('hooks/api/cluster-instance-presets', () => {
  const result = {
    data: [],
    isLoading: false,
    isFetching: false,
    isError: false,
  };
  return { useClusterInstancePresets: () => result };
});

vi.mock('hooks/api/instance-presets', () => {
  const result = {
    data: [],
    isLoading: false,
    isFetching: false,
    isError: false,
  };
  return { useInstancePresets: () => result };
});

vi.mock('hooks/api/monitoring-classes', () => {
  const result = { data: [] };
  return { useMonitoringClassesForProvider: () => result };
});

vi.mock('hooks/api/monitoring-destinations', () => {
  const result = { data: [] };
  return { useMonitoringDestinations: () => result };
});

vi.mock('hooks/rbac', () => {
  const result = { isLoading: false, canCreate: ['default'] };
  return { useNamespacePermissionsForResource: () => result };
});

vi.mock('contexts/plugins', () => {
  const result = { plugins: [] };
  return { usePlugins: () => result };
});

const CEL_ERROR_MESSAGE =
  "Nodes and hidden nodes together can't exceed 7, the maximum number of voting members";

const UI_SCHEMA: TopologyUISchemas = {
  replicaSet: {
    sectionsOrder: ['resources'],
    sections: {
      resources: {
        label: 'Resources',
        components: {
          engineReplicas: {
            uiType: FieldType.Number,
            path: 'spec.components.engine.replicas',
            fieldParams: { label: 'Number of nodes', defaultValue: 5 },
          },
          hiddenReplicas: {
            uiType: FieldType.Number,
            path: 'spec.components.hidden.replicas',
            fieldParams: {
              label: 'Number of hidden nodes',
              defaultValue: 2,
            },
            validation: {
              celExpressions: [
                {
                  celExpr:
                    'spec.components.engine.replicas + spec.components.hidden.replicas <= 7',
                  message: CEL_ERROR_MESSAGE,
                },
              ],
            },
          },
        },
      },
    },
  },
};

const PROVIDER_WITH_CEL_RULE = {
  metadata: { name: 'psmdb' },
  spec: {
    uiSchema: UI_SCHEMA,
  },
};

const renderWizard = () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  const router = createMemoryRouter(
    [
      {
        path: '/databases/new',
        element: (
          <QueryClientProvider client={queryClient}>
            <ThemeContextProvider themeOptions={everestThemeOptions}>
              <DatabasePage />
            </ThemeContextProvider>
          </QueryClientProvider>
        ),
      },
    ],
    {
      initialEntries: [
        {
          pathname: '/databases/new',
          state: { selectedDbProvider: PROVIDER_WITH_CEL_RULE },
        },
      ],
    }
  );

  render(<RouterProvider router={router} />);
};

describe('Create wizard CEL cross-field validation', () => {
  it('updates the error on a dependent field immediately when the referenced field changes', async () => {
    renderWizard();

    fireEvent.click(screen.getByTestId('config-more-button'));

    const engineNodesInput = await screen.findByLabelText('Number of nodes');
    const hiddenNodesInput = screen.getByLabelText('Number of hidden nodes');

    expect(engineNodesInput).toHaveValue(5);
    expect(hiddenNodesInput).toHaveValue(2);
    expect(hiddenNodesInput).toBeValid();
    expect(screen.queryByText(CEL_ERROR_MESSAGE)).not.toBeInTheDocument();

    // Change Field B (Number of nodes) so Field A (Number of hidden nodes) becomes invalid (7 + 2 > 7).
    fireEvent.change(engineNodesInput, { target: { value: '7' } });

    await waitFor(() => {
      expect(hiddenNodesInput).toBeInvalid();
      expect(hiddenNodesInput).toHaveAccessibleDescription(CEL_ERROR_MESSAGE);
    });

    // Change Field B back to a valid value (4 + 2 <= 7).
    fireEvent.change(engineNodesInput, { target: { value: '4' } });

    await waitFor(() => {
      expect(hiddenNodesInput).toBeValid();
      expect(screen.queryByText(CEL_ERROR_MESSAGE)).not.toBeInTheDocument();
    });
  });
});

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
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AxiosHeaders } from 'axios';
import { api } from 'api/api';
import { DbInstanceContext } from '../dbCluster.context';
import { DbInstanceContextProps } from '../dbCluster.context.types';
import { ClusterOverview } from './cluster-overview';
import { FieldType } from 'components/ui-generator/ui-generator.types';
import { Instance } from 'shared-types/api.types';

const { useDbInstanceCredentials } = vi.hoisted(() => ({
  useDbInstanceCredentials: vi.fn(() => ({ data: undefined })),
}));

vi.mock('hooks/api/db-instances/useCreateDbInstance', () => ({
  useDbInstanceCredentials,
}));

vi.mock('hooks/api/providers', () => ({
  useProviders: vi.fn(() => ({ data: undefined })),
}));

const { useProviders } = await import('hooks/api/providers');

const mockInstance: Instance = {
  apiVersion: 'core.openeverest.io/v1alpha1',
  kind: 'Instance',
  metadata: { name: 'my-test-db' } as unknown as Record<string, never>,
  spec: {
    providerRef: { name: 'test-provider' },
    topology: { type: 'ha' },
  },
  status: {
    phase: 'Provisioned',
    conditions: [
      {
        lastTransitionTime: '2026-03-20T10:00:00Z',
        message: 'The instance is ready',
        reason: 'Ready',
        status: 'True',
        type: 'Ready',
      },
      {
        lastTransitionTime: '2026-03-20T10:00:00Z',
        message: '',
        reason: 'Available',
        status: 'True',
        type: 'ConnectionDetailsReady',
      },
    ],
  },
};

const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: false } },
});

function renderOverview(
  namespace = 'my-ns',
  instanceName = 'my-test-db',
  contextValue?: Partial<DbInstanceContextProps>
) {
  const value: DbInstanceContextProps = {
    instance: mockInstance,
    isLoading: false,
    instanceDeleted: false,
    canReadCredentials: true,
    isCredentialsPermissionLoading: false,
    ...contextValue,
  };

  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter
        initialEntries={[`/instances/${namespace}/${instanceName}/overview`]}
      >
        <Routes>
          <Route
            path="/instances/:namespace/:instanceName/overview"
            element={
              <DbInstanceContext.Provider value={value}>
                <ClusterOverview />
              </DbInstanceContext.Provider>
            }
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe('ClusterOverview', () => {
  beforeEach(() => {
    useDbInstanceCredentials.mockClear();
  });

  it('renders the database name from instance metadata', () => {
    renderOverview('my-ns', 'my-test-db');
    expect(screen.getByText('my-test-db')).toBeInTheDocument();
  });

  it('renders the namespace from URL params', () => {
    renderOverview('production', 'prod-db');
    expect(screen.getByText('production')).toBeInTheDocument();
  });

  it('renders the overview container', () => {
    renderOverview();
    expect(screen.getByTestId('cluster-overview')).toBeInTheDocument();
  });

  it('shows the basic information section with name and namespace labels', () => {
    renderOverview('staging', 'staging-db', {
      instance: {
        ...mockInstance,
        metadata: { name: 'staging-db' } as unknown as Record<string, never>,
      },
    });
    expect(screen.getByText('Name')).toBeInTheDocument();
    expect(screen.getByText('Namespace')).toBeInTheDocument();
    expect(screen.getByText('staging-db')).toBeInTheDocument();
    expect(screen.getByText('staging')).toBeInTheDocument();
  });

  it('returns null while loading', () => {
    renderOverview('my-ns', 'my-test-db', {
      isLoading: true,
      instance: undefined,
    });
    expect(screen.queryByTestId('cluster-overview')).not.toBeInTheDocument();
  });

  it('returns null when instance is not available', () => {
    renderOverview('my-ns', 'my-test-db', { instance: undefined });
    expect(screen.queryByTestId('cluster-overview')).not.toBeInTheDocument();
  });

  it('names the status as the header does while a ready Instance is deleted', () => {
    renderOverview('my-ns', 'my-test-db', {
      instance: {
        ...mockInstance,
        metadata: {
          name: 'my-test-db',
          deletionTimestamp: '2026-03-21T10:00:00Z',
        },
      },
    });

    expect(screen.getByText('Deleting')).toBeInTheDocument();
    expect(screen.queryByText('Ready')).not.toBeInTheDocument();
  });

  it('queries credentials once connection details are published', () => {
    renderOverview('my-ns', 'my-test-db');

    expect(useDbInstanceCredentials).toHaveBeenCalledWith(
      'my-test-db',
      'my-ns',
      expect.objectContaining({
        enabled: true,
      })
    );
  });

  it('does not query credentials before connection details are published', () => {
    renderOverview('my-ns', 'my-test-db', {
      instance: {
        ...mockInstance,
        status: { phase: 'Pending', conditions: [] },
      },
    });

    expect(useDbInstanceCredentials).toHaveBeenCalledWith(
      'my-test-db',
      'my-ns',
      expect.objectContaining({
        enabled: false,
      })
    );
  });

  it('renders schema-driven card title only once', () => {
    vi.mocked(useProviders).mockReturnValue({
      data: [
        {
          metadata: { name: 'test-provider' },
          spec: {
            uiSchema: {
              ha: {
                sections: {
                  databaseVersion: {
                    label: 'Version',
                    components: {
                      version: {
                        uiType: FieldType.Text,
                        path: 'spec.database.version',
                        fieldParams: { label: 'Version' },
                      },
                    },
                  },
                },
                sectionsOrder: ['databaseVersion'],
              },
            },
          },
        },
      ],
      isLoading: false,
    } as unknown as ReturnType<typeof useProviders>);

    renderOverview('qa', 'mongo-db', {
      instance: {
        ...mockInstance,
        spec: {
          ...mockInstance.spec,
          database: { version: '6.0.19-16' },
        } as unknown as Instance['spec'],
      },
    });

    expect(screen.getAllByText('Version')).toHaveLength(2);
    expect(
      screen.queryByTestId('databaseVersion-overview-section')
    ).toBeInTheDocument();
    expect(screen.getByText('6.0.19-16')).toBeInTheDocument();
  });

  describe('editing an instance that names no topology', () => {
    const resourcesForm = (topology: string) => ({
      sections: {
        resources: {
          label: 'Resources',
          components: {
            replicas: {
              uiType: FieldType.Number,
              path: 'spec.components.engine.replicas',
              fieldParams: { label: 'Nodes' },
            },
            version: {
              uiType: FieldType.Text,
              path: 'spec.components.engine.version',
              fieldParams: { label: `Version of ${topology}` },
            },
          },
        },
      },
    });
    const renderWith = (
      topologies: string[],
      forms: string[],
      {
        topology,
        defaultTopology,
      }: { topology?: string; defaultTopology?: string } = {}
    ) => {
      vi.mocked(useProviders).mockReturnValue({
        data: [
          {
            metadata: { name: 'test-provider' },
            spec: {
              ...(defaultTopology && { defaultTopology }),
              topologies: Object.fromEntries(
                topologies.map((name) => [name, {}])
              ),
              uiSchema: Object.fromEntries(
                forms.map((name) => [name, resourcesForm(name)])
              ),
            },
          },
        ],
        isLoading: false,
      } as unknown as ReturnType<typeof useProviders>);
      renderOverview('my-ns', 'my-test-db', {
        instance: {
          ...mockInstance,
          spec: {
            providerRef: { name: 'test-provider' },
            ...(topology && { topology: { type: topology } }),
            components: { engine: { replicas: 3, version: '8.0' } },
          },
        },
      });
    };
    const editButton = () => screen.queryByTestId('resources-edit-button');
    const BOTH = ['cluster', 'replication'];

    it('shows the settings but does not edit them when the provider has several', () => {
      renderWith(BOTH, BOTH);

      expect(screen.getByTestId('unknown-topology-alert')).toHaveTextContent(
        'its provider has several: cluster, replication.'
      );
      expect(screen.getByText('Nodes')).toBeInTheDocument();
      expect(editButton()).not.toBeInTheDocument();
    });

    it('counts a topology that has no form', () => {
      renderWith(BOTH, ['cluster']);

      expect(editButton()).not.toBeInTheDocument();
    });

    it.each([
      { name: 'the provider has only one', topologies: ['cluster'] },
      {
        name: 'the instance names its own',
        topologies: BOTH,
        topology: 'replication',
      },
    ])('edits as usual when $name', ({ topologies, topology }) => {
      renderWith(topologies, topologies, { topology });

      expect(editButton()).toBeInTheDocument();
      expect(
        screen.queryByTestId('unknown-topology-alert')
      ).not.toBeInTheDocument();
    });

    it("edits with the form of the provider's default and leaves the topology unset", async () => {
      const sentSpecs: unknown[] = [];
      const originalAdapter = api.defaults.adapter;
      api.defaults.adapter = async (config) => {
        if (config.method === 'put') {
          sentSpecs.push(JSON.parse(config.data).spec);
        }
        return {
          data: { items: [] },
          status: 200,
          statusText: '',
          headers: new AxiosHeaders(),
          config,
        };
      };
      try {
        renderWith(BOTH, BOTH, { defaultTopology: 'replication' });

        expect(
          screen.queryByTestId('unknown-topology-alert')
        ).not.toBeInTheDocument();
        expect(screen.getByText('Version of replication')).toBeInTheDocument();

        fireEvent.click(screen.getByTestId('resources-edit-button'));
        fireEvent.change(await screen.findByRole('spinbutton'), {
          target: { value: '5' },
        });
        const save = screen.getByRole('button', { name: 'Save' });
        await waitFor(() => expect(save).toBeEnabled());
        fireEvent.click(save);

        await waitFor(() =>
          expect(sentSpecs).toEqual([
            {
              providerRef: { name: 'test-provider' },
              components: { engine: { replicas: 5, version: '8.0' } },
            },
          ])
        );
      } finally {
        api.defaults.adapter = originalAdapter;
      }
    });

    it.each([
      { name: 'the default', options: { defaultTopology: 'replication' } },
      { name: 'its own topology', options: { topology: 'replication' } },
    ])(
      "says why there are no settings when $name has no form, without another topology's",
      ({ options }) => {
        renderWith(BOTH, ['cluster'], options);

        expect(screen.getByTestId('no-settings-form-alert')).toHaveTextContent(
          'no settings form for the replication topology'
        );
        expect(screen.queryByText('Nodes')).not.toBeInTheDocument();
        expect(editButton()).not.toBeInTheDocument();
      }
    );
  });
});

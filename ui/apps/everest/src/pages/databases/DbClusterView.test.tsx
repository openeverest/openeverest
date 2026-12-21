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
  render,
  screen,
  waitFor,
  fireEvent,
} from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ThemeContextProvider, everestThemeOptions } from '@percona/design';
import { mockInstances } from 'hooks/api/db-instances/__mocks__/useDbInstanceList';
import { NAMESPACES_QUERY_KEY } from 'hooks/api/namespaces/useNamespaces';
import { getDbInstancesQueryKey } from 'hooks/api/db-instances/useDbInstanceList';
import { Messages as EmptyDatabasesMessages } from 'components/empty-state-databases/messages';
import { Messages as EmptyNamespacesMessages } from 'components/empty-state-namespaces/messages';
import { DbClusterView } from './DbClusterView';
import { Messages } from './dbClusterView.messages';

vi.mock(
  'hooks/api/self-access-reviews/useNamespaceOperationReviews',
  async () => {
    const { namespaceReviews } = await import(
      'hooks/api/self-access-reviews/__mocks__/operation-review.fixtures'
    );
    const { useNamespaces } = await import(
      'hooks/api/namespaces/useNamespaces'
    );
    const { useMemo } = await import('react');
    return {
      useNamespaceOperationReviews: () => {
        const { data } = useNamespaces();
        return useMemo(
          () => namespaceReviews({ authorized: data ?? [] }),
          [data]
        );
      },
    };
  }
);
vi.mock('hooks/api/self-access-reviews', async (importOriginal) => ({
  ...(await importOriginal<typeof import('hooks/api/self-access-reviews')>()),
  isOperationCreateAvailable: () => true,
  isOperationCreateDenied: () => false,
  isOperationCreateUnknown: () => false,
  useOperationReview: () => ({
    scope: 'all',
    isLoading: false,
    isError: false,
  }),
}));

const mocks = vi.hoisted(() => ({
  getNamespaces: vi.fn(),
  getDbInstances: vi.fn(),
  getProviders: vi.fn(),
  catalog: {
    isLoading: false,
    providerMeta: new Map(),
    catalogProviders: [],
    getProviderMeta: () => undefined,
  },
  backupClasses: {
    data: [],
    isLoading: false,
  },
}));

vi.mock('api/namespaces', () => ({
  getNamespacesFn: (cluster: string) => mocks.getNamespaces(cluster),
}));

vi.mock('api/instanceApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('api/instanceApi')>()),
  getDbInstancesFn: (cluster: string, namespace: string) =>
    mocks.getDbInstances(cluster, namespace),
}));

vi.mock('api/providers', () => ({
  getProvidersFn: () => mocks.getProviders(),
}));

vi.mock('hooks/api/extension-catalog', () => ({
  useExtensionCatalog: () => mocks.catalog,
}));

vi.mock('hooks/api/backup-classes/useBackupClasses', () => ({
  useImportBackupClasses: () => mocks.backupClasses,
}));

vi.mock('components/db-actions/db-actions', () => ({
  DbActions: () => null,
}));

function renderWithRouter() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  const router = createMemoryRouter(
    [
      {
        path: '/databases',
        element: (
          <ThemeContextProvider themeOptions={everestThemeOptions}>
            <QueryClientProvider client={queryClient}>
              <DbClusterView />
            </QueryClientProvider>
          </ThemeContextProvider>
        ),
      },
      {
        path: '/databases/:namespace/:instanceName/overview',
        element: <div data-testid="overview-page">Instance Overview</div>,
      },
    ],
    { initialEntries: ['/databases'] }
  );

  render(<RouterProvider router={router} />);
  return { router, queryClient };
}

describe('DbClusterView', () => {
  beforeEach(() => {
    mocks.getNamespaces.mockReset();
    mocks.getDbInstances.mockReset();
    mocks.getProviders.mockReset();

    mocks.getNamespaces.mockResolvedValue(['default']);
    mocks.getDbInstances.mockResolvedValue({ items: [mockInstances[0]] });
    mocks.getProviders.mockResolvedValue({
      items: [{ metadata: { name: 'psmdb-provider' } }],
    });
  });

  it('navigates to the instance overview when a table row is clicked', async () => {
    const { router } = renderWithRouter();

    await waitFor(() => {
      const rows = screen.getAllByRole('row');
      expect(rows.length).toBeGreaterThan(1);
    });

    const rows = screen.getAllByRole('row');
    const dataRow =
      rows.find((row) => row.getAttribute('data-index') === '0') ?? rows[1];
    fireEvent.click(dataRow);

    await waitFor(() => {
      expect(router.state.location.pathname).toBe(
        '/databases/default/psmdb-primary/overview'
      );
    });
  });

  it('navigates to the correct overview URL containing namespace and instance name', async () => {
    const { router } = renderWithRouter();

    await waitFor(() => {
      expect(screen.getAllByRole('row').length).toBeGreaterThan(1);
    });

    const rows = screen.getAllByRole('row');
    const dataRow =
      rows.find((row) => row.getAttribute('data-index') === '0') ?? rows[1];
    fireEvent.click(dataRow);

    await waitFor(() => {
      const { pathname } = router.state.location;
      expect(pathname).toContain('/default/');
      expect(pathname).toContain('/psmdb-primary');
      expect(pathname).toMatch(/\/overview$/);
    });
  });

  it('shows an error with Retry instead of no-namespaces when namespaces fail, and recovers on Retry', async () => {
    let resolveRetry!: (value: string[]) => void;
    mocks.getNamespaces
      .mockRejectedValueOnce(new Error('network error'))
      .mockImplementationOnce(
        () =>
          new Promise<string[]>((resolve) => {
            resolveRetry = resolve;
          })
      );

    renderWithRouter();

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(Messages.loadError);
    expect(
      screen.queryByText(EmptyNamespacesMessages.noNamespaces)
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: Messages.retry }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Retry/ })).toBeDisabled();
    });

    resolveRetry(['default']);

    expect(await screen.findByText('psmdb-primary')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('shows an error with Retry instead of empty databases when instances fail, and recovers to the empty state', async () => {
    mocks.getDbInstances
      .mockRejectedValueOnce(new Error('503'))
      .mockResolvedValueOnce({ items: [] });

    renderWithRouter();

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(Messages.loadError);
    expect(
      screen.queryByText(EmptyDatabasesMessages.createFirstResource)
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: Messages.retry }));

    expect(
      await screen.findByText(EmptyDatabasesMessages.createFirstResource)
    ).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('shows the no-namespaces empty state when namespaces succeeds with an empty list', async () => {
    mocks.getNamespaces.mockResolvedValueOnce([]);

    renderWithRouter();

    expect(
      await screen.findByText(EmptyNamespacesMessages.noNamespaces)
    ).toBeInTheDocument();
    expect(screen.queryByText(Messages.loadError)).not.toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: Messages.retry })
    ).not.toBeInTheDocument();
  });

  it('keeps loaded instances visible with a partial error alert when one namespace fails, then clears on Retry', async () => {
    mocks.getNamespaces.mockResolvedValue(['default', 'ns-2']);
    mocks.getDbInstances.mockImplementation(
      async (_cluster: string, namespace: string) => {
        if (namespace === 'default') {
          return { items: [mockInstances[0]] };
        }
        throw new Error('502');
      }
    );

    renderWithRouter();

    expect(await screen.findByText('psmdb-primary')).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent(
      Messages.partialLoadError
    );

    mocks.getDbInstances.mockImplementation(
      async (_cluster: string, namespace: string) => ({
        items: namespace === 'default' ? [mockInstances[0]] : [],
      })
    );

    fireEvent.click(screen.getByRole('button', { name: Messages.retry }));

    await waitFor(() => {
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    });
    expect(screen.getByText('psmdb-primary')).toBeInTheDocument();
  });

  it('keeps cached instances visible with a refresh error alert when namespaces refetch fails, then clears on Retry', async () => {
    const { queryClient } = renderWithRouter();

    expect(await screen.findByText('psmdb-primary')).toBeInTheDocument();

    mocks.getNamespaces.mockRejectedValueOnce(new Error('network error'));
    await act(async () => {
      await queryClient.refetchQueries({
        queryKey: [NAMESPACES_QUERY_KEY, 'main'],
      });
    });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      Messages.refreshError
    );
    expect(screen.getByText('psmdb-primary')).toBeInTheDocument();

    mocks.getNamespaces.mockResolvedValueOnce(['default']);
    fireEvent.click(screen.getByRole('button', { name: Messages.retry }));

    await waitFor(() => {
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    });
    expect(screen.getByText('psmdb-primary')).toBeInTheDocument();
  });

  it('transitions from loaded instances to the error state if instances fail mid-session', async () => {
    const { queryClient } = renderWithRouter();

    expect(await screen.findByText('psmdb-primary')).toBeInTheDocument();

    mocks.getDbInstances.mockRejectedValueOnce(new Error('503'));
    await act(async () => {
      await queryClient.refetchQueries({
        queryKey: getDbInstancesQueryKey('default', 'main'),
      });
    });

    expect(await screen.findByRole('alert')).toHaveTextContent(
      Messages.loadError
    );
    expect(
      screen.queryByText(EmptyDatabasesMessages.createFirstResource)
    ).not.toBeInTheDocument();
  });
});

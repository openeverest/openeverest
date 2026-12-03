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
import { fireEvent, render, screen } from '@testing-library/react';
import AuthContext from 'contexts/auth/auth.context';
import { useClusterName } from 'hooks/api/useClusterName';
import { useClusterSelection } from 'hooks/api/useClusterSelection';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { SELECTED_CLUSTER_STORAGE_KEY } from './cluster.constants';
import { ClusterProvider } from './cluster.context';

const clusters = vi.hoisted(() => ({
  data: { items: [{ name: 'main' }, { name: 'spoke' }] },
}));

vi.mock('hooks/api/clusters/useClusters', () => ({
  useClusters: () => ({ data: clusters.data, error: null, isPending: false }),
}));

const Probe = () => {
  const cluster = useClusterName();
  const { selectCluster } = useClusterSelection();
  return (
    <>
      <span data-testid="cluster">{cluster}</span>
      <button onClick={() => selectCluster('spoke')}>select</button>
    </>
  );
};

const renderProvider = () =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AuthContext.Provider
        value={
          { authStatus: 'loggedIn' } as React.ContextType<typeof AuthContext>
        }
      >
        <ClusterProvider>
          <Probe />
        </ClusterProvider>
      </AuthContext.Provider>
    </QueryClientProvider>
  );

describe('ClusterProvider', () => {
  beforeEach(() => localStorage.clear());

  it('defaults to the first (local) cluster', () => {
    renderProvider();
    expect(screen.getByTestId('cluster').textContent).toBe('main');
  });

  it('ignores a stored cluster that is no longer registered', () => {
    localStorage.setItem(SELECTED_CLUSTER_STORAGE_KEY, 'removed');
    renderProvider();
    expect(screen.getByTestId('cluster').textContent).toBe('main');
  });

  it('switches to the selected cluster and remembers it', () => {
    renderProvider();
    fireEvent.click(screen.getByText('select'));
    expect(screen.getByTestId('cluster').textContent).toBe('spoke');
    expect(localStorage.getItem(SELECTED_CLUSTER_STORAGE_KEY)).toBe('spoke');
  });
});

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

import { fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { ClusterSwitcher } from './cluster-switcher';

const mocks = vi.hoisted(() => ({
  clusters: ['main'],
  cluster: 'main',
  canCreate: false,
}));

vi.mock('hooks/api/useClusterName', () => ({
  useClusterName: () => mocks.cluster,
}));

vi.mock('hooks/api/useClusterSelection', () => ({
  useClusterSelection: () => ({
    clusters: mocks.clusters,
    selectCluster: vi.fn(),
  }),
}));

vi.mock('hooks/rbac', () => ({
  useRBACPermissions: () => ({ canCreate: mocks.canCreate }),
}));

vi.mock(
  'pages/settings/clusters/register-cluster-dialog/register-cluster-dialog',
  () => ({
    RegisterClusterDialog: () => <div>Registration dialog</div>,
  })
);

const renderSwitcher = () =>
  render(
    <MemoryRouter>
      <ClusterSwitcher />
    </MemoryRouter>
  );

describe('ClusterSwitcher', () => {
  beforeEach(() => {
    mocks.clusters = ['main'];
    mocks.cluster = 'main';
    mocks.canCreate = false;
  });

  it('keeps the active cluster visible when only one cluster exists', () => {
    renderSwitcher();

    expect(screen.getByRole('combobox', { name: 'Cluster' })).toHaveValue(
      'main'
    );
  });

  it('offers cluster registration only with create permission', () => {
    mocks.canCreate = true;
    renderSwitcher();

    fireEvent.click(screen.getByLabelText('Open'));
    fireEvent.click(screen.getByText('Register cluster'));

    expect(screen.getByText('Registration dialog')).toBeInTheDocument();
  });

  it('does not expose cluster registration without create permission', () => {
    renderSwitcher();

    fireEvent.click(screen.getByLabelText('Open'));
    expect(screen.queryByText('Register cluster')).not.toBeInTheDocument();
  });
});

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

import { render, screen } from '@testing-library/react';
import type { OperationReview } from 'hooks/api/self-access-reviews';
import {
  failedReview,
  loadingReview,
  scopeReview,
} from 'hooks/api/self-access-reviews/__mocks__/operation-review.fixtures';
import { TestWrapper } from 'utils/test';
import { NoProviders } from './no-providers';
import { INSTALL_PROVIDERS_DOCS_URL } from './no-providers.constants';

const mocks = vi.hoisted(() => ({
  extensionCatalogs: [] as { pluginName: string; label: string; to: string }[],
  review: undefined as OperationReview | undefined,
  request: vi.fn(),
}));

vi.mock('contexts/plugins', () => ({
  usePlugins: () => ({
    plugins: [],
    loading: true,
    extensionCatalogs: mocks.extensionCatalogs,
  }),
}));
vi.mock('hooks/api/useClusterName', () => ({ useClusterName: () => 'main' }));
vi.mock('hooks/api/self-access-reviews', () => ({
  useOperationReview: (request: unknown) => {
    mocks.request(request);
    return mocks.review;
  },
}));

const renderNoProviders = () =>
  render(
    <TestWrapper>
      <NoProviders />
    </TestWrapper>
  );

describe('NoProviders', () => {
  beforeEach(() => {
    mocks.extensionCatalogs = [];
    mocks.review = scopeReview('all');
    mocks.request.mockReset();
  });

  it('asks whether the user may install extensions in the cluster', () => {
    renderNoProviders();
    expect(mocks.request).toHaveBeenCalledWith({
      operation: 'createPlugin',
      params: { cluster: 'main' },
    });
  });

  it('tells an admin how to install a provider', () => {
    renderNoProviders();

    expect(screen.getByTestId('no-providers-next-step')).toHaveTextContent(
      'Install a provider to get started.'
    );
    const docs = screen.getByTestId('install-provider-docs-button');
    expect(docs).toHaveAttribute('href', INSTALL_PROVIDERS_DOCS_URL);
    expect(docs).toHaveAttribute('target', '_blank');
  });

  it.each([
    ['may install only some plugins', () => scopeReview('some')],
    ['may install none', () => scopeReview('none')],
    ['has no answer', failedReview],
  ])('tells a user who %s to ask an admin', (_, review) => {
    mocks.review = review();
    renderNoProviders();

    expect(screen.getByTestId('no-providers-next-step')).toHaveTextContent(
      'Ask your administrator to install one.'
    );
    expect(
      screen.queryByTestId('install-provider-docs-button')
    ).not.toBeInTheDocument();
  });

  it('shows no next step and no button while the review loads', () => {
    mocks.extensionCatalogs = [
      { pluginName: 'hub', label: 'Plugin Hub', to: '/plugins/hub/providers' },
    ];
    mocks.review = loadingReview();
    renderNoProviders();

    expect(screen.getByText('No providers installed')).toBeInTheDocument();
    expect(
      screen.queryByTestId('no-providers-next-step')
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('no-providers-actions')
    ).not.toBeInTheDocument();
  });

  it('leaves out the actions row when it would have no button', () => {
    mocks.review = scopeReview('none');
    renderNoProviders();

    expect(screen.getByTestId('no-providers-next-step')).toBeInTheDocument();
    expect(
      screen.queryByTestId('no-providers-actions')
    ).not.toBeInTheDocument();
  });

  it('links to every catalog plugins declare, to admins and other users', () => {
    mocks.extensionCatalogs = [
      { pluginName: 'hub', label: 'Plugin Hub', to: '/plugins/hub/providers' },
      { pluginName: 'other', label: 'Other Catalog', to: '/plugins/other' },
    ];
    for (const review of [scopeReview('all'), scopeReview('none')]) {
      mocks.review = review;
      const { unmount } = renderNoProviders();

      const hub = screen.getByTestId('extension-catalog-link-hub');
      expect(hub).toHaveAttribute('href', '/plugins/hub/providers');
      expect(hub).toHaveTextContent('Browse Plugin Hub');
      expect(
        screen.getByTestId('extension-catalog-link-other')
      ).toHaveAttribute('href', '/plugins/other');
      unmount();
    }
  });

  it('shows no catalog link when no plugin declares one', () => {
    renderNoProviders();
    expect(
      screen.queryByTestId(/^extension-catalog-link-/)
    ).not.toBeInTheDocument();
  });
});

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
import AuthContext from 'contexts/auth/auth.context';
import type { AuthContextProps } from 'contexts/auth/auth.context.types';
import { PluginProvider, usePlugins } from './plugins.context';

// A bundle that never finishes loading keeps the provider loading.
vi.mock('/never-loads.js', () => new Promise(() => {}));
vi.mock('hooks/api/useClusterName', () => ({ useClusterName: () => 'main' }));

const auth: AuthContextProps = {
  login: () => {},
  logout: () => {},
  setRedirectRoute: () => {},
  authStatus: 'loggedIn',
  redirectRoute: null,
  isSsoEnabled: false,
};

const catalog = (label: string) => [
  { type: 'providerCatalog', label, path: 'providers' },
];

const descriptors = [
  {
    name: 'loading-hub',
    displayName: 'Loading Hub',
    bundleUrl: '/never-loads.js',
    extensionPoints: catalog('Loading Hub'),
  },
  {
    name: 'future-hub',
    displayName: 'Future Hub',
    bundleUrl: '/never-loads.js',
    compatibleHostVersions: '>=3.0.0',
    extensionPoints: catalog('Future Hub'),
  },
];

const Probe = () => {
  const { loading, providerCatalogs } = usePlugins();
  return (
    <>
      <span data-testid="loading">{String(loading)}</span>
      {providerCatalogs.map((link) => (
        <span key={link.pluginName} data-testid={`catalog-${link.pluginName}`}>
          {link.to}
        </span>
      ))}
    </>
  );
};

describe('PluginProvider', () => {
  let meta: HTMLMetaElement;

  beforeEach(() => {
    meta = document.createElement('meta');
    meta.name = 'openeverest-version';
    meta.content = 'v2.0.0';
    document.head.appendChild(meta);
    vi.spyOn(window, 'fetch').mockResolvedValue(
      new Response(JSON.stringify(descriptors), { status: 200 })
    );
  });

  afterEach(() => {
    meta.remove();
    vi.restoreAllMocks();
  });

  it('lists compatible catalogs from the plugin list, before any bundle loads', async () => {
    render(
      <AuthContext.Provider value={auth}>
        <PluginProvider>
          <Probe />
        </PluginProvider>
      </AuthContext.Provider>
    );

    expect(await screen.findByTestId('catalog-loading-hub')).toHaveTextContent(
      '/plugins/loading-hub/providers'
    );
    expect(screen.getByTestId('loading')).toHaveTextContent('true');
    expect(screen.queryByTestId('catalog-future-hub')).not.toBeInTheDocument();
  });
});

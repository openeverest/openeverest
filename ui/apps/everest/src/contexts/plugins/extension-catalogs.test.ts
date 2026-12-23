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

import { extensionCatalogLinks, pluginPagePath } from './extension-catalogs';

describe('pluginPagePath', () => {
  it('appends the declared path to the plugin page', () => {
    expect(pluginPagePath('hub', '/providers')).toBe('/plugins/hub/providers');
    expect(pluginPagePath('hub', 'providers')).toBe('/plugins/hub/providers');
  });

  it('links to the plugin page without a path', () => {
    expect(pluginPagePath('hub')).toBe('/plugins/hub');
    expect(pluginPagePath('hub', '/')).toBe('/plugins/hub');
  });
});

describe('extensionCatalogLinks', () => {
  it('links to every extensionCatalog extension point, with its label', () => {
    const links = extensionCatalogLinks([
      {
        name: 'catalog',
        displayName: 'Catalog Plugin',
        extensionPoints: [
          { type: 'sidebarItem', label: 'Catalog' },
          {
            type: 'extensionCatalog',
            label: 'The Catalog',
            path: '/providers',
          },
        ],
      },
      { name: 'other', displayName: 'Other' },
      {
        name: 'unlabelled',
        displayName: 'Unlabelled Catalog',
        extensionPoints: [{ type: 'extensionCatalog' }],
      },
    ]);

    expect(links).toEqual([
      {
        pluginName: 'catalog',
        label: 'The Catalog',
        to: '/plugins/catalog/providers',
      },
      {
        pluginName: 'unlabelled',
        label: 'Unlabelled Catalog',
        to: '/plugins/unlabelled',
      },
    ]);
  });
});

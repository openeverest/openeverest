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

import type { ExtensionCatalogExtensionPoint } from '@openeverest/plugin-sdk';

// A link to a catalog a plugin declares with an `extensionCatalog` extension
// point on its Plugin CR, such as Plugin Hub's list of providers.
export interface ExtensionCatalogLink {
  pluginName: string;
  // The extension point's label, e.g. "Plugin Hub".
  label: string;
  // In-app route of the catalog: the plugin's page plus the declared path.
  to: string;
}

interface CatalogDescriptor {
  name: string;
  displayName: string;
  extensionPoints?: { type: string; label?: string; path?: string }[];
}

const EXTENSION_CATALOG: ExtensionCatalogExtensionPoint['type'] =
  'extensionCatalog';

// The declared path is relative to the plugin's page, /plugins/<name>.
export const pluginPagePath = (pluginName: string, path = ''): string => {
  const base = `/plugins/${encodeURIComponent(pluginName)}`;
  const subPath = path.trim().replace(/^\/+/, '');
  return subPath ? `${base}/${subPath}` : base;
};

// Reads the catalog links from the plugin list alone: the plugins' bundles
// are never needed, so the links show while they load, or if one fails to.
export const extensionCatalogLinks = (
  descriptors: CatalogDescriptor[]
): ExtensionCatalogLink[] =>
  descriptors.flatMap((descriptor) =>
    (descriptor.extensionPoints ?? [])
      .filter((point) => point.type === EXTENSION_CATALOG)
      .map((point) => ({
        pluginName: descriptor.name,
        label: point.label?.trim() || descriptor.displayName || descriptor.name,
        to: pluginPagePath(descriptor.name, point.path),
      }))
  );

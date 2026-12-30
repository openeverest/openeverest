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

import type {
  ProviderDisplay,
  ResolveProviderDisplayInput,
} from './provider-identity.types';

// A readable form of a resource name, for a Provider that sets no display
// name: "percona-server-mongodb" -> "Percona Server Mongodb".
export const humanizeName = (name: string): string =>
  name
    .split(/[-_.\s]+/)
    .filter(Boolean)
    .map((word) => word.charAt(0).toUpperCase() + word.slice(1))
    .join(' ');

// Resolves a Provider's identity from the Provider object itself: its display
// name, description and inline icon, falling back to a readable form of its
// name. Nothing is fetched, so it works offline and without any plugin.
export const resolveProviderDisplay = (
  provider: ResolveProviderDisplayInput
): ProviderDisplay => {
  const name = provider?.metadata?.name ?? '';
  const spec = provider?.spec;
  return {
    name,
    label: spec?.displayName?.trim() || humanizeName(name) || name,
    description: spec?.description?.trim() || undefined,
    icon: spec?.iconData || undefined,
  };
};

// The letter shown in place of a missing icon.
export const providerInitial = (label: string) => label.charAt(0).toUpperCase();

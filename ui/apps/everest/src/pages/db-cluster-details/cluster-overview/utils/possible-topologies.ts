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

import type { Instance, Provider } from 'shared-types/api.types';
import { getInstanceTopology } from 'utils/default-topology';

// The topologies an instance may be running when nothing says which: it names
// none, and its provider has several and declares no default, so any choice
// made here would be a guess.
export const getPossibleTopologies = (
  instance: Instance | undefined,
  provider: Provider | undefined
): string[] => {
  if (!provider || getInstanceTopology(instance, provider)) {
    return [];
  }
  // A topology may have no form, or a form and no declaration.
  const topologies = new Set([
    ...Object.keys(provider.spec?.topologies ?? {}),
    ...Object.keys(provider.spec?.uiSchema ?? {}),
  ]);

  return topologies.size > 1 ? [...topologies].sort() : [];
};

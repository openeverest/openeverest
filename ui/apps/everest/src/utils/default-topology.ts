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

// The topology a form for a new instance starts with, out of those that have
// one. The provider's own default wins, since the topology can't be changed
// once the instance is created.
export const getDefaultTopology = (
  provider: Provider | undefined,
  topologies: string[]
): string => {
  const declared = provider?.spec?.defaultTopology;
  return declared && topologies.includes(declared)
    ? declared
    : (topologies[0] ?? '');
};

// The topology an existing instance runs, whether or not it has a form.
// Undefined when neither the instance nor its provider says.
export const getInstanceTopology = (
  instance: Instance | undefined,
  provider: Provider | undefined
): string | undefined =>
  instance?.spec?.topology?.type || provider?.spec?.defaultTopology;

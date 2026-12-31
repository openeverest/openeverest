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

// The topology a new instance starts with. The provider's own default wins even
// without a form: provider-runtime refuses to change the topology of an
// instance once it runs, and no provider supports a change yet, so another one
// is never picked in its place.
export const getDefaultTopology = (
  provider: Provider | undefined,
  topologies: string[]
): string => provider?.spec?.defaultTopology || (topologies[0] ?? '');

// The topology an existing instance runs, whether or not it has a form.
// Undefined when neither the instance nor its provider says.
export const getInstanceTopology = (
  instance: Instance | undefined,
  provider: Provider | undefined
): string | undefined =>
  instance?.spec?.topology?.type || provider?.spec?.defaultTopology;

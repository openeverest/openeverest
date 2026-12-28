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

import { pluralize } from '@percona/utils';
import { PresetScope } from '../preset-selection.types';

export const Messages = {
  customTitle: 'Custom configuration',
  customCaption: 'Set every field yourself.',
  prefilledCaption: (presetName: string) =>
    `Pre-filled from the default preset “${presetName}”. You can change any field.`,
  scope: {
    [PresetScope.Cluster]: 'Cluster-wide',
    [PresetScope.Namespace]: 'Namespace',
  },
  defaultBadge: (scope: string) => `${scope} · Default`,
  summary: {
    nodes: (count: number) => pluralize(count, 'node'),
    cpu: (value: string) => `${value} CPU`,
    memory: (value: string) => `${value} RAM`,
    disk: (value: string) => `${value} disk`,
  },
  searchPlaceholder: 'Search presets by name or specs…',
  searchAriaLabel: 'Search presets by name or specs',
  browseAll: (count: number) => `Browse all ${count} presets`,
  dialogTitle: 'Choose a preset',
  noMatches: (query: string) => `No presets match “${query}”.`,
  loadError: "Presets didn't load.",
  partialLoadError: "Some presets didn't load.",
  retry: 'Retry',
  defaultPresetsClash: (names: string[], topology: string) =>
    `Several presets are marked as the default for “${topology}”: ${names.map((name) => `“${name}”`).join(', ')}. None of them was used to pre-fill the form.`,
  defaultPresetsClashHint: (label: string) =>
    `An administrator can fix this by keeping the label “${label}” on one of them.`,
  presetUnavailable: (name: string) =>
    `Preset “${name}” is no longer available.`,
  presetDroppedHint:
    'The form is back to its defaults. Pick another preset or continue with a custom configuration.',
  presetFromOtherNamespace: (
    name: string,
    ownerNamespace: string,
    wizardNamespace: string
  ) =>
    `Preset “${name}” belongs to namespace “${ownerNamespace}” and can't be used in “${wizardNamespace}”.`,
};

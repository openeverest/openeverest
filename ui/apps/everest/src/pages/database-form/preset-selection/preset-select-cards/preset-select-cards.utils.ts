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

import { CardPickerItem, flattenToSearchText } from '@percona/ui-lib';
import {
  DEFAULT_PRESET_LABEL,
  PRESET_BADGE_COLOR_BY_SCOPE,
} from '../preset-selection.constants';
import { DroppedPreset, SelectablePreset } from '../preset-selection.types';
import { Messages } from './preset-select-cards.messages';

const toText = (value: number | string | undefined): string | undefined =>
  value === undefined || value === null ? undefined : String(value);

const getMeta = (preset: SelectablePreset): string =>
  [preset.spec?.topology?.type, preset.spec?.version]
    .filter(Boolean)
    .join(' · ');

const getResources = (preset: SelectablePreset): string => {
  const engine = preset.spec?.components?.engine;
  const limits = engine?.resources?.limits;
  const nodes = engine?.replicas;
  const cpu = toText(limits?.cpu);
  const memory = toText(limits?.memory);
  const disk = toText(engine?.storage?.size);

  return [
    nodes !== undefined ? Messages.summary.nodes(nodes) : undefined,
    cpu && Messages.summary.cpu(cpu),
    memory && Messages.summary.memory(memory),
    disk && Messages.summary.disk(disk),
  ]
    .filter(Boolean)
    .join(' · ');
};

export const presetToCardItem = (preset: SelectablePreset): CardPickerItem => {
  const subtitle = getMeta(preset);
  const detail = getResources(preset);
  const scopeLabel = Messages.scope[preset.scope];
  const badgeLabel = preset.isDefault
    ? Messages.defaultBadge(scopeLabel)
    : scopeLabel;
  return {
    id: preset.id,
    title: preset.name,
    badge: {
      label: badgeLabel,
      color: PRESET_BADGE_COLOR_BY_SCOPE[preset.scope],
    },
    subtitle,
    detail,
    // Search the whole spec (e.g. storageClass) — not just the displayed fields.
    searchText: `${preset.name} ${badgeLabel} ${flattenToSearchText(preset.spec)}`,
  };
};

export const getDefaultPresetsClashMessage = (
  presets: SelectablePreset[]
): string =>
  [
    Messages.defaultPresetsClash(
      presets.map(({ name }) => name),
      presets[0]?.spec.topology?.type ?? ''
    ),
    Messages.defaultPresetsClashHint(DEFAULT_PRESET_LABEL),
  ].join(' ');

// A same-named preset may exist in the new namespace, so a namespace switch
// names the namespace the dropped one belongs to.
export const getDroppedPresetMessage = ({
  name,
  wizardNamespace,
  ownerNamespace,
}: DroppedPreset): string =>
  ownerNamespace && ownerNamespace !== wizardNamespace
    ? Messages.presetFromOtherNamespace(name, ownerNamespace, wizardNamespace)
    : Messages.presetUnavailable(name);

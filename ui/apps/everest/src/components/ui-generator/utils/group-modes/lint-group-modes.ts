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

import type { Section } from '../../ui-generator.types';
import { isPlainObject } from '../object-path';
import {
  FORM_MODES,
  GROUP_MODE_BOOL_FLAGS,
  GROUP_MODE_FLAGS,
  GROUP_MODE_STRING_FLAGS,
} from './group-modes.constants';

// Named like the Go validator's rules (provider-runtime/uischema), which
// reports the same mistakes when a provider is built.
export type GroupModesLintRule =
  | 'group-modes-not-a-map'
  | 'group-modes-unknown-mode'
  | 'group-modes-unknown-flag'
  | 'group-modes-invalid-flag';

export interface GroupModesLintIssue {
  // Section key followed by group keys, e.g. `advanced.monitoring`; a map's
  // row ends with `itemTemplate`.
  keyPath: string;
  rule: GroupModesLintRule;
  message: string;
}

// Same test as isComponentGroup, on an item that may be anything: a schema
// comes from YAML.
const isGroupItem = (item: Record<string, unknown>): boolean =>
  (item.uiType === 'group' || item.uiType === 'hidden') && 'components' in item;

const quote = (names: string[]): string =>
  names.map((name) => `"${name}"`).join(', ');

// A `modes`, or a mode entry, that is not an object is reported and not read
// further: nothing is read from it.
const lintModes = (group: Record<string, unknown>, keyPath: string) => {
  const notMaps: string[] = [];
  const unknownModes: string[] = [];
  const unknownFlags: string[] = [];
  const invalidFlags: string[] = [];

  const modes = isPlainObject(group.modes) ? group.modes : {};
  if ('modes' in group && !isPlainObject(group.modes)) notMaps.push('modes');
  Object.entries(modes).forEach(([mode, flags]) => {
    if (!FORM_MODES.includes(mode)) unknownModes.push(mode);
    if (!isPlainObject(flags)) {
      notMaps.push(`modes.${mode}`);
      return;
    }
    Object.entries(flags).forEach(([flag, value]) => {
      if (!GROUP_MODE_FLAGS.includes(flag)) {
        unknownFlags.push(`${mode}.${flag}`);
        return;
      }
      if (GROUP_MODE_BOOL_FLAGS.includes(flag) && typeof value !== 'boolean') {
        invalidFlags.push(`${mode}.${flag}`);
        return;
      }
      if (GROUP_MODE_STRING_FLAGS.includes(flag) && typeof value !== 'string') {
        invalidFlags.push(`${mode}.${flag}`);
      }
    });
  });

  const flagList = `${GROUP_MODE_BOOL_FLAGS.join(', ')} (boolean) and ${GROUP_MODE_STRING_FLAGS.join(', ')} (string)`;
  const issues: GroupModesLintIssue[] = [];
  if (notMaps.length > 0) {
    issues.push({
      keyPath,
      rule: 'group-modes-not-a-map',
      message: `sets ${quote(notMaps)} to something other than a map (\`modes: {<form mode>: {hidden: true}}\`), so the UI reads nothing from it`,
    });
  }
  if (unknownModes.length > 0) {
    issues.push({
      keyPath,
      rule: 'group-modes-unknown-mode',
      message: `has modes for ${quote(unknownModes)}, which are not form modes (${FORM_MODES.join(', ')}), so the UI never applies them`,
    });
  }
  if (unknownFlags.length > 0) {
    issues.push({
      keyPath,
      rule: 'group-modes-unknown-flag',
      message: `sets ${unknownFlags.join(', ')} in its modes, but a group's modes only read ${flagList}, so the UI ignores them`,
    });
  }
  if (invalidFlags.length > 0) {
    issues.push({
      keyPath,
      rule: 'group-modes-invalid-flag',
      message: `sets ${invalidFlags.join(', ')} in its modes to the wrong type (${GROUP_MODE_BOOL_FLAGS.join(' / ')} must be true or false; ${GROUP_MODE_STRING_FLAGS.join(' / ')} must be a string). The UI reads a non-boolean hidden/disabled as its truthiness (such as the text "false" as true)`,
    });
  }
  return issues;
};

const lintComponents = (
  components: unknown,
  parentKeyPath: string
): GroupModesLintIssue[] => {
  if (!isPlainObject(components)) return [];
  return Object.entries(components).flatMap(([key, item]) => {
    if (!isPlainObject(item)) return [];
    const keyPath = `${parentKeyPath}.${key}`;
    const rowKeyPath = `${keyPath}.itemTemplate`;
    return [
      ...(isGroupItem(item) ? lintModes(item, keyPath) : []),
      ...lintComponents(item.components, keyPath),
      // The row a map declares is a group the mode overrides reach into.
      ...(isPlainObject(item.itemTemplate)
        ? [
            ...lintModes(item.itemTemplate, rowKeyPath),
            ...lintComponents(item.itemTemplate.components, rowKeyPath),
          ]
        : []),
    ];
  });
};

// Mistakes in a group's `modes` that the UI passes over silently. Run on the
// schema as declared: a map the UI drops still has its row linted, like the
// Go validator does.
export const lintGroupModes = (
  sections: Record<string, Section>
): GroupModesLintIssue[] =>
  Object.entries(sections).flatMap(([sectionKey, section]) =>
    lintComponents(section?.components, sectionKey)
  );

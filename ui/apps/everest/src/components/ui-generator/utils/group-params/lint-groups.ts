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

import {
  type Component,
  type ComponentGroup,
  type ListItemTemplate,
  type Section,
  GroupDirection,
  GroupType,
} from 'components/ui-generator/ui-generator.types';
import { isPlainObject } from '../object-path';

export interface GroupLintIssue {
  // Section key followed by group keys, e.g. `advanced.limits`.
  keyPath: string;
  // Where the setting sits under `sections`, e.g.
  // `['advanced', 'components', 'limits', 'groupType']`.
  path: string[];
  rule: 'group-unknown-type' | 'group-unknown-direction';
  message: string;
}

type Location = Pick<GroupLintIssue, 'keyPath' | 'path'>;

const REMOVED_LINE_TYPE = 'line';

const isOneOf = (known: object, value: unknown): boolean =>
  Object.values(known).includes(value);

const describeUnknownType = (groupType: string): string =>
  groupType === REMOVED_LINE_TYPE
    ? 'sets groupType "line", which was removed; use groupParams: {direction: row}'
    : `sets an unknown groupType "${groupType}", so it renders as a plain group`;

const lintGroup = (
  { groupType, groupParams }: ComponentGroup,
  { keyPath, path }: Location
): GroupLintIssue[] => {
  const issues: GroupLintIssue[] = [];
  if (groupType !== undefined && !isOneOf(GroupType, groupType)) {
    issues.push({
      keyPath,
      path: [...path, 'groupType'],
      rule: 'group-unknown-type',
      message: describeUnknownType(String(groupType)),
    });
  }
  const direction = groupParams?.direction;
  if (direction !== undefined && !isOneOf(GroupDirection, direction)) {
    issues.push({
      keyPath,
      path: [...path, 'groupParams', 'direction'],
      rule: 'group-unknown-direction',
      message: `sets groupParams.direction to "${direction}" instead of row or column, so it renders as a column`,
    });
  }
  return issues;
};

const lintItem = (
  item: Component | ComponentGroup | ListItemTemplate,
  location: Location
): GroupLintIssue[] => {
  if (!isPlainObject(item)) return [];
  const issues = item.uiType === 'group' ? lintGroup(item, location) : [];
  if ('components' in item && isPlainObject(item.components)) {
    issues.push(...lintComponents(item.components, location));
  }
  // A map declares its row in `itemTemplate`, written like any group.
  if ('itemTemplate' in item && isPlainObject(item.itemTemplate)) {
    issues.push(
      ...lintItem(item.itemTemplate, {
        keyPath: `${location.keyPath}.itemTemplate`,
        path: [...location.path, 'itemTemplate'],
      })
    );
  }
  return issues;
};

const lintComponents = (
  components: Record<string, Component | ComponentGroup>,
  parent: Location
): GroupLintIssue[] =>
  Object.entries(components).flatMap(([key, item]) =>
    lintItem(item, {
      keyPath: `${parent.keyPath}.${key}`,
      path: [...parent.path, 'components', key],
    })
  );

// Group settings the UI doesn't know. It renders such a group without chrome
// (groupType) or as a column (direction). The Go validator
// (provider-runtime/uischema) reports the same ones.
export const lintGroups = (
  sections: Record<string, Section>
): GroupLintIssue[] =>
  Object.entries(sections).flatMap(([key, section]) =>
    section?.components
      ? lintComponents(section.components, { keyPath: key, path: [key] })
      : []
  );

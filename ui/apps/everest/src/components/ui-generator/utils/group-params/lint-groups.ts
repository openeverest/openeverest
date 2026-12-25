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
  keyPath: string;
  rule: 'group-unknown-type' | 'group-unknown-direction';
  message: string;
}

const isOneOf = (known: object, value: unknown): boolean =>
  Object.values(known).includes(value);

const lintGroup = (
  { groupType, groupParams }: ComponentGroup,
  keyPath: string
): GroupLintIssue[] => {
  const issues: GroupLintIssue[] = [];
  if (groupType !== undefined && !isOneOf(GroupType, groupType)) {
    const groupTypeValue = String(groupType);
    issues.push({
      keyPath,
      rule: 'group-unknown-type',
      message:
        groupTypeValue === 'line'
          ? 'sets groupType "line", which was removed; use groupParams: {direction: row}'
          : `sets an unknown groupType "${groupTypeValue}", so it renders as a plain group`,
    });
  }
  const direction = groupParams?.direction;
  if (direction !== undefined && !isOneOf(GroupDirection, direction)) {
    issues.push({
      keyPath,
      rule: 'group-unknown-direction',
      message: `sets groupParams.direction to "${direction}" instead of row or column, so it renders as a column`,
    });
  }
  return issues;
};

const lintItem = (
  item: Component | ComponentGroup | ListItemTemplate,
  keyPath: string
): GroupLintIssue[] => {
  if (!isPlainObject(item)) return [];
  const issues = item.uiType === 'group' ? lintGroup(item, keyPath) : [];
  if ('components' in item && isPlainObject(item.components)) {
    issues.push(...lintComponents(item.components, keyPath));
  }
  // A map declares its row in `itemTemplate`, written like any group.
  if ('itemTemplate' in item && isPlainObject(item.itemTemplate)) {
    issues.push(...lintItem(item.itemTemplate, `${keyPath}.itemTemplate`));
  }
  return issues;
};

const lintComponents = (
  components: Record<string, Component | ComponentGroup>,
  parentKeyPath: string
): GroupLintIssue[] =>
  Object.entries(components).flatMap(([key, item]) =>
    lintItem(item, `${parentKeyPath}.${key}`)
  );

// Group settings the UI doesn't know; it renders such a group as a plain
// column. The Go validator (provider-runtime/uischema) reports the same ones.
export const lintGroups = (
  sections: Record<string, Section>
): GroupLintIssue[] =>
  Object.entries(sections).flatMap(([key, section]) =>
    section?.components ? lintComponents(section.components, key) : []
  );

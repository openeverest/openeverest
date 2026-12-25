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

import { parse } from 'yaml';
import { describe, expect, it } from 'vitest';
import { isPlainObject } from '../object-path';
import { GROUP_MODE_FLAGS } from './group-modes.constants';

const groupModesYaml = import.meta.glob<string>(
  '../../../../../../../../provider-runtime/uischema/testdata/group-modes.yaml',
  { query: '?raw', import: 'default', eager: true }
);

interface SharedIssue {
  rule: string;
}

interface SharedCase {
  name: string;
  uiSchema: unknown;
  issues: SharedIssue[];
}

const flagsInValidGroupModes = (components: unknown, flags: Set<string>) => {
  if (!isPlainObject(components)) return;
  Object.values(components).forEach((item) => {
    if (!isPlainObject(item)) return;
    const isGroup =
      (item.uiType === 'group' || item.uiType === 'hidden') &&
      'components' in item;
    if (isGroup && isPlainObject(item.modes)) {
      Object.values(item.modes).forEach((entry) => {
        if (!isPlainObject(entry)) return;
        Object.keys(entry).forEach((flag) => flags.add(flag));
      });
    }
    flagsInValidGroupModes(item.components, flags);
    if (isPlainObject(item.itemTemplate)) {
      flagsInValidGroupModes(item.itemTemplate.components, flags);
    }
  });
};

const validGroupModeFlags = (uiSchema: unknown): Set<string> => {
  const flags = new Set<string>();
  if (!isPlainObject(uiSchema)) return flags;
  Object.values(uiSchema).forEach((topology) => {
    if (!isPlainObject(topology) || !isPlainObject(topology.sections)) return;
    Object.values(topology.sections).forEach((section) => {
      if (isPlainObject(section)) {
        flagsInValidGroupModes(section.components, flags);
      }
    });
  });
  return flags;
};

describe('shared group-modes testdata', () => {
  it('sets every public group mode flag in a valid case', () => {
    const yaml = Object.values(groupModesYaml)[0];
    expect(yaml).toBeDefined();
    const { cases }: { cases: SharedCase[] } = parse(yaml);
    const covered = new Set<string>();
    cases
      .filter((sharedCase) => sharedCase.issues.length === 0)
      .forEach((sharedCase) => {
        validGroupModeFlags(sharedCase.uiSchema).forEach((flag) =>
          covered.add(flag)
        );
      });

    expect([...covered].sort()).toEqual([...GROUP_MODE_FLAGS].sort());
  });
});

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

import { describe, expect, it } from 'vitest';
import {
  FieldType,
  classifyComponent,
  type Component,
  type ComponentGroup,
} from './ui-generator.types';

const textField = (): Component => ({
  uiType: FieldType.Text,
  path: 'spec.name',
  fieldParams: { label: 'Name' },
});

const hiddenLeaf = (): Component => ({
  uiType: FieldType.Hidden,
  path: 'spec.token',
  fieldParams: { label: 'Token' },
});

const visibleGroup = (): ComponentGroup => ({
  uiType: 'group',
  components: { name: textField() },
});

const hiddenGroup = (): ComponentGroup => ({
  uiType: 'hidden',
  components: { name: textField() },
});

describe('classifyComponent', () => {
  it('classifies a visible group, a hidden group, and a leaf as distinct kinds', () => {
    expect(classifyComponent(visibleGroup()).kind).toBe('group');
    expect(classifyComponent(hiddenGroup()).kind).toBe('hidden-group');
    expect(classifyComponent(textField()).kind).toBe('leaf');
  });

  it('classifies a hidden leaf as a leaf, not a hidden group', () => {
    const classified = classifyComponent(hiddenLeaf());
    expect(classified.kind).toBe('leaf');
    expect(classified.item.uiType).toBe(FieldType.Hidden);
  });
});

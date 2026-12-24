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
  FieldType,
  type FormMode,
  type Section,
  classifyComponent,
  isWidgetComponent,
} from '../../ui-generator.types';
import { applyModeOverrides } from '../preprocess/apply-mode-overrides';

const isLeafEditable = (component: Component): boolean => {
  if (component.uiType === FieldType.Hidden) {
    return false;
  }
  if (isWidgetComponent(component)) {
    return !component._disabled;
  }
  const fieldParams = component.fieldParams;
  if (fieldParams?.disabled) {
    return false;
  }
  return !(fieldParams && 'readOnly' in fieldParams && fieldParams.readOnly);
};

const hasEditableComponent = (
  components: Record<string, Component | ComponentGroup>
): boolean => {
  for (const item of Object.values(components)) {
    const classified = classifyComponent(item);
    if (classified.kind === 'hidden-group') {
      continue;
    }
    if (classified.kind === 'group') {
      // The cascade already locked every descendant; `_disabled` is the mark
      // applyModeOverrides (or a previous apply) left on the group.
      if (classified.item._disabled) {
        continue;
      }
      if (hasEditableComponent(classified.item.components)) {
        return true;
      }
      continue;
    }

    if (isLeafEditable(classified.item)) {
      return true;
    }
  }

  return false;
};

// Callers pass preprocessed sections that still carry schema `modes`. Apply
// those modes once, then inspect the same engine state the edit form renders.
export const isSectionEditable = (
  section: Section,
  mode: FormMode
): boolean => {
  if (!section?.components) return false;
  const applied = applyModeOverrides({ section }, mode).section;
  return hasEditableComponent(applied.components);
};

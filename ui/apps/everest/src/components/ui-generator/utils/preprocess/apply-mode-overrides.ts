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
  type CommonValidation,
  type FormMode,
  type ModeAwareValidation,
  type Section,
  classifyComponent,
  isRowsComponent,
  isWidgetComponent,
} from '../../ui-generator.types';

const stripCelFromValidation = (
  validation: ModeAwareValidation<CommonValidation>
): ModeAwareValidation<CommonValidation> => {
  const { modes, ...baseWithCel } = validation;
  const { celExpressions: baseCelExpressions, ...baseRest } = baseWithCel;
  void baseCelExpressions;
  const result: ModeAwareValidation<CommonValidation> = {
    ...baseRest,
  } as ModeAwareValidation<CommonValidation>;

  if (modes) {
    result.modes = {};
    for (const [key, branch] of Object.entries(modes)) {
      if (branch) {
        const { celExpressions: branchCelExpressions, ...rest } = branch;
        void branchCelExpressions;
        result.modes[key as FormMode] = rest;
      }
    }
  }

  return result;
};

const withFieldParamsDisabled = <T extends { fieldParams?: object }>(
  component: T
): T => ({
  ...component,
  fieldParams: { ...component.fieldParams, disabled: true },
});

const forceFieldDisabled = (component: Component): Component => {
  if (isWidgetComponent(component)) {
    return { ...component, _disabled: true };
  }

  // Always set fieldParams.disabled — a YAML field may omit fieldParams, and
  // skipping that case would leave the control editable inside a locked group.
  return withFieldParamsDisabled(component);
};

const applyModeToField = (
  component: Component,
  mode: FormMode,
  forceDisabled: boolean
): Component => {
  // 1. Apply component-level mode overrides (uiType)
  const componentOverrides = component.modes?.[mode];
  if (componentOverrides?.uiType === 'hidden') {
    return {
      ...component,
      uiType: 'hidden',
      // Strip CEL expressions so hidden field's own validation is excluded
      validation: component.validation
        ? stripCelFromValidation(
            component.validation as ModeAwareValidation<CommonValidation>
          )
        : undefined,
    } as Component;
  }

  // 2. Apply fieldParams-level mode overrides (disabled, readOnly, …)
  const fieldParamsOverrides = component.fieldParams?.modes?.[mode];
  let next: Component = component;
  if (fieldParamsOverrides) {
    const { modes: _fpModes, ...restFieldParams } =
      component.fieldParams as Record<string, unknown>;
    void _fpModes;
    next = {
      ...component,
      fieldParams: { ...restFieldParams, ...fieldParamsOverrides },
    } as Component;
  }

  // 3. Parent (or own) group `disabled` wins — children cannot re-enable.
  return forceDisabled ? forceFieldDisabled(next) : next;
};

const applyModeToGroup = (
  group: ComponentGroup,
  mode: FormMode,
  forceDisabled = false
): ComponentGroup => {
  const groupOverrides = group.modes?.[mode];

  // `hidden` wins over `disabled` when both are set for the same mode.
  if (groupOverrides?.hidden) {
    return {
      ...group,
      uiType: 'hidden',
      components: applyModeToComponents(group.components, mode),
    };
  }

  const disabled = !!groupOverrides?.disabled || forceDisabled;
  return {
    ...group,
    ...(disabled ? { _disabled: true } : {}),
    // Mode-aware description (e.g. why the group is locked) replaces the
    // group's static description when the active mode sets one.
    ...(groupOverrides?.description !== undefined
      ? { description: groupOverrides.description }
      : {}),
    components: applyModeToComponents(group.components, mode, disabled),
  };
};

const applyModeToComponent = (
  item: Component | ComponentGroup,
  mode: FormMode,
  forceDisabled = false
): Component | ComponentGroup => {
  const classified = classifyComponent(item);
  // A hidden group still applies modes to its children: the subtree stays in
  // the schema so later stages can passthrough saved values.
  if (classified.kind !== 'leaf') {
    return applyModeToGroup(classified.item, mode, forceDisabled);
  }

  const component = applyModeToField(classified.item, mode, forceDisabled);
  // A map's or a list's row is not a group the form draws, so group `modes` on
  // it are ignored; its fields still take their own fieldParams modes. A
  // disabled map or list already disables every row.
  return isRowsComponent(component) && component._row
    ? {
        ...component,
        _row: {
          ...component._row,
          components: applyModeToComponents(component._row.components, mode),
        },
      }
    : component;
};

const applyModeToComponents = (
  components: Record<string, Component | ComponentGroup>,
  mode: FormMode,
  forceDisabled = false
): Record<string, Component | ComponentGroup> =>
  Object.fromEntries(
    Object.entries(components).map(([key, item]) => [
      key,
      applyModeToComponent(item, mode, forceDisabled),
    ])
  );

export const applyModeOverrides = (
  sections: Record<string, Section>,
  mode: FormMode
): Record<string, Section> =>
  Object.fromEntries(
    Object.entries(sections).map(([sectionKey, section]) => [
      sectionKey,
      {
        ...section,
        components: applyModeToComponents(section.components, mode),
      },
    ])
  );

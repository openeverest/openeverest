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

import { z } from 'zod';
import {
  Component,
  ComponentGroup,
  FieldType,
  FormMode,
  isMapComponent,
  isWidgetComponent,
} from 'components/ui-generator/ui-generator.types';
import { ZOD_SCHEMA_MAP } from 'components/ui-generator/constants';
import { generateFieldId } from '../component-renderer/generate-field-id';
import { getComponentSourcePath } from '../preprocess/normalized-component';
import {
  MAP_ROOT_ERROR_PATH,
  buildMapFieldSchema,
  getMapRow,
  toAddedMapRow,
} from '../map-field';
import {
  applyValidationFromSchema,
  extractCelValidationData,
} from './apply-from-schema';
import { resolveValidationForMode } from '../validation/resolve-validation-for-mode';
import {
  TOGGLEABLE_SWITCHES_KEY,
  getToggleableMeta,
  toggleableSwitchesSchema,
} from '../toggleable/toggleable';
import type {
  CelExpValidation,
  ComponentSchemaResult,
  ToggleableFieldRule,
} from './schema-builder.types';

export const buildShapeFromComponents = (
  components: { [key: string]: Component | ComponentGroup },
  basePath: string = '',
  formMode?: FormMode,
  activeSwitch?: string
): ComponentSchemaResult => {
  const schemaShape: Record<string, z.ZodTypeAny> = {};
  const celExpValidations: CelExpValidation[] = [];
  const celDependencyGroups: string[][] = [];
  const toggleableFieldRules: ToggleableFieldRule[] = [];

  Object.entries(components).forEach(([key, item]) => {
    const generatedName = basePath ? `${basePath}.${key}` : key;
    const fieldId = generateFieldId(item, generatedName);

    // Groups (and mode-hidden containers) carry nested components — never treat
    // them as leaf fields. A hidden container drops its subtree from validation;
    // values still passthrough via form defaults + zod `.passthrough()`.
    if (
      (item.uiType === 'group' || item.uiType === 'hidden') &&
      'components' in item
    ) {
      if (item.uiType === 'hidden') {
        return;
      }

      const toggleable = getToggleableMeta(item);
      if (toggleable) {
        schemaShape[TOGGLEABLE_SWITCHES_KEY] = toggleableSwitchesSchema;
      }
      const groupResult = buildShapeFromComponents(
        (item as ComponentGroup).components,
        generatedName,
        formMode,
        toggleable?.switchName ?? activeSwitch
      );

      // Merge nested schemas into parent level (flat structure)
      Object.assign(schemaShape, groupResult.schemaShape);
      celExpValidations.push(...groupResult.celExpValidations);
      celDependencyGroups.push(...groupResult.celDependencyGroups);
      toggleableFieldRules.push(...groupResult.toggleableFieldRules);
      return;
    }

    // Get base Zod schema for this UI type
    const component = item as Component;

    // Disabled fields bypass all validation — they can't be changed by the user
    if (component.fieldParams?.disabled) {
      schemaShape[fieldId] = z.any().optional();
      return;
    }

    // Widget components own their value shape and validation. A pure marker
    // widget (no bound path) owns no form value, so it must not contribute a
    // schema entry — its synthetic id would otherwise nest into a required
    // parent object and wrongly invalidate the form.
    if (isWidgetComponent(component)) {
      if (getComponentSourcePath(component)) {
        schemaShape[fieldId] = z.any().optional();
      }
      return;
    }

    const baseSchema = ZOD_SCHEMA_MAP[component.uiType] ?? z.any();

    // Resolve mode-aware validation to flat validation for current mode
    const resolvedValidation = resolveValidationForMode(
      component.validation,
      formMode
    );

    let fieldSchema: z.ZodTypeAny;

    if (component.uiType === FieldType.Map) {
      // Rows are validated even without rules: a map can't hold a key twice.
      // Each row against its own fields' rules, built here like any field's. A
      // row field disabled for the rows the form opened with skips its rules
      // there, as any disabled field does, and keeps them for a row added
      // since, where it is enabled. A shape this version doesn't implement
      // isn't validated, so its value passes through like an unknown uiType's.
      const mapValidation = resolveValidationForMode(
        component.validation,
        formMode
      );
      if (isMapComponent(component)) {
        const row = getMapRow(component);
        const buildRowShape = ({ components: rowFields }: ComponentGroup) =>
          buildShapeFromComponents(rowFields, '', formMode).schemaShape;
        fieldSchema = buildMapFieldSchema(
          {
            openedWith: buildRowShape(row),
            added: buildRowShape(toAddedMapRow(row)),
          },
          mapValidation,
          // A schema comes from YAML, so a map may have no `fieldParams`.
          !!component.fieldParams?.disableRemove
        );
      } else {
        fieldSchema = z.any().optional();
      }

      // A rule on the map reads it by its path, like a rule on any field. Its
      // error goes where the map's count errors go, beside the rows' own.
      if (isMapComponent(component) && mapValidation?.celExpressions?.length) {
        const { celExpValidation, celDependencyGroup } =
          extractCelValidationData(mapValidation.celExpressions, fieldId);
        if (celExpValidation) {
          celExpValidations.push({
            ...celExpValidation,
            path: [fieldId, ...MAP_ROOT_ERROR_PATH],
            activeWhen: activeSwitch,
          });
        }
        if (celDependencyGroup) celDependencyGroups.push(celDependencyGroup);
      }
    } else if (resolvedValidation) {
      // Create a component with resolved (flat) validation for the downstream pipeline
      const resolvedComponent = {
        ...component,
        validation: resolvedValidation,
      } as unknown as Component;
      const { fieldSchema: validatedSchema, celData } =
        applyValidationFromSchema(resolvedComponent, baseSchema, fieldId);
      fieldSchema = validatedSchema;

      // Collect CEL validation data
      if (celData.celExpValidation) {
        celExpValidations.push({
          ...celData.celExpValidation,
          activeWhen: activeSwitch,
        });
      }
      if (celData.celDependencyGroup) {
        celDependencyGroups.push(celData.celDependencyGroup);
      }
    } else {
      // No validation means not required, same as a validated non-required field.
      fieldSchema = baseSchema.optional();
    }

    if (activeSwitch) {
      toggleableFieldRules.push({
        switchName: activeSwitch,
        fieldId,
        schema: fieldSchema,
      });
      // Still transforms valid values, but never fails on its own.
      schemaShape[fieldId] = fieldSchema.or(z.any());
      return;
    }

    if (activeSwitch) {
      toggleableFieldRules.push({
        switchName: activeSwitch,
        fieldId,
        schema: fieldSchema,
      });
      // Still transforms valid values, but never fails on its own.
      schemaShape[fieldId] = fieldSchema.or(z.any());
      return;
    }

    schemaShape[fieldId] = fieldSchema;
  });

  return {
    schemaShape,
    celExpValidations,
    celDependencyGroups,
    toggleableFieldRules,
  };
};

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

// Synthesizes a Section from an OpenAPI v3 object schema, for a class that
// ships a parameters schema but no uiSchema. Only shapes the generator can
// edit become components: text, scalar lists and string maps.

import {
  type Component,
  type ComponentGroup,
  type ListItemTemplate,
  type NumberValidation,
  type TextValidation,
  FieldType,
  GroupType,
  type Section,
} from 'components/ui-generator/ui-generator.types';
import { isPlainObject } from '../object-path';

export interface OpenApiSection {
  section: Section | undefined;
  // Top-level properties of a shape the generator can't edit.
  skippedProperties: string[];
}

const isStringMapSchema = (property: Record<string, unknown>): boolean =>
  property.type === 'object' &&
  !isPlainObject(property.properties) &&
  isPlainObject(property.additionalProperties) &&
  property.additionalProperties.type === 'string' &&
  !Array.isArray(property.additionalProperties.enum);

interface SelectOption {
  label: string;
  value: string;
}

const keyValueRow = (
  valueValidation: TextValidation | undefined
): ComponentGroup => ({
  uiType: 'group',
  groupType: GroupType.Line,
  components: {
    key: { uiType: FieldType.Text, path: 'key', fieldParams: {} },
    value: {
      uiType: FieldType.Text,
      path: 'value',
      fieldParams: {},
      ...(valueValidation && { validation: valueValidation }),
    },
  },
});

const textValidation = (
  schema: Record<string, unknown>
): TextValidation | undefined => {
  const validation: TextValidation = {};
  if (typeof schema.minLength === 'number') {
    validation.min = schema.minLength;
  }
  if (typeof schema.maxLength === 'number') {
    validation.max = schema.maxLength;
  }
  if (typeof schema.pattern === 'string') {
    validation.regex = { pattern: schema.pattern };
  }
  return Object.keys(validation).length > 0 ? validation : undefined;
};

const selectOptions = (
  schema: Record<string, unknown>
): SelectOption[] | undefined => {
  if (!Array.isArray(schema.enum)) {
    return undefined;
  }
  const values = schema.enum.filter(
    (value): value is string => typeof value === 'string' && value.length > 0
  );
  return values.length > 0 &&
    values.length === schema.enum.length &&
    new Set(values).size === values.length
    ? values.map((value) => ({ label: value, value }))
    : undefined;
};

const listItemTemplate = (
  items: Record<string, unknown>
): ListItemTemplate | undefined => {
  if (items.type === 'string') {
    if (Array.isArray(items.enum)) {
      const options = selectOptions(items);
      return options
        ? {
            uiType: FieldType.Select,
            fieldParams: { options, multiple: false },
          }
        : undefined;
    }
    return {
      uiType: FieldType.Text,
      validation: textValidation(items),
    };
  }
  if (items.type === 'number' || items.type === 'integer') {
    const validation: NumberValidation = {
      ...(items.type === 'integer' && { int: true }),
      ...(typeof items.minimum === 'number' && { min: items.minimum }),
      ...(typeof items.maximum === 'number' && { max: items.maximum }),
      ...(typeof items.exclusiveMinimum === 'number' && {
        gt: items.exclusiveMinimum,
      }),
      ...(typeof items.exclusiveMaximum === 'number' && {
        lt: items.exclusiveMaximum,
      }),
      ...(typeof items.multipleOf === 'number' && {
        multipleOf: items.multipleOf,
      }),
    };
    return {
      uiType: FieldType.Number,
      validation: Object.keys(validation).length > 0 ? validation : undefined,
    };
  }
  return undefined;
};

const toComponent = (
  name: string,
  property: Record<string, unknown>,
  path: string,
  required: boolean
): Component | undefined => {
  const helperText =
    typeof property.description === 'string' ? property.description : undefined;
  const fieldParams = { label: name, helperText };
  const validation = required ? { required } : undefined;

  if (property.type === 'string') {
    return { uiType: FieldType.Text, path, fieldParams, validation };
  }
  if (isStringMapSchema(property)) {
    const values = property.additionalProperties;
    return {
      uiType: FieldType.Map,
      path,
      fieldParams,
      validation: {
        ...validation,
        ...(typeof property.minProperties === 'number' && {
          min: property.minProperties,
        }),
        ...(typeof property.maxProperties === 'number' && {
          max: property.maxProperties,
        }),
      },
      itemTemplate: keyValueRow(
        isPlainObject(values) ? textValidation(values) : undefined
      ),
    };
  }
  if (property.type === 'array' && isPlainObject(property.items)) {
    const itemTemplate = listItemTemplate(property.items);
    if (!itemTemplate) {
      return undefined;
    }
    return {
      uiType: FieldType.List,
      path,
      fieldParams,
      validation: {
        ...validation,
        ...(typeof property.minItems === 'number' && {
          min: property.minItems,
        }),
        ...(typeof property.maxItems === 'number' && {
          max: property.maxItems,
        }),
        ...(property.uniqueItems === true && { unique: true }),
      },
      itemTemplate,
    };
  }
  return undefined;
};

export const sectionFromOpenApiSchema = (
  openAPIV3Schema: unknown,
  pathPrefix: string
): OpenApiSection => {
  if (
    !isPlainObject(openAPIV3Schema) ||
    !isPlainObject(openAPIV3Schema.properties)
  ) {
    return { section: undefined, skippedProperties: [] };
  }
  const required = Array.isArray(openAPIV3Schema.required)
    ? openAPIV3Schema.required
    : [];

  const components: Section['components'] = {};
  const skippedProperties: string[] = [];
  Object.entries(openAPIV3Schema.properties).forEach(([name, property]) => {
    const component = isPlainObject(property)
      ? toComponent(
          name,
          property,
          `${pathPrefix}.${name}`,
          required.includes(name)
        )
      : undefined;
    if (component) {
      components[name] = component;
    } else {
      skippedProperties.push(name);
    }
  });

  return {
    section:
      Object.keys(components).length > 0
        ? { components, componentsOrder: Object.keys(components) }
        : undefined,
    skippedProperties,
  };
};

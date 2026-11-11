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
  GroupType,
} from 'components/ui-generator/ui-generator.types';
import { sectionFromOpenApiSchema } from './openapi-section';

// The Prometheus class's destinationParametersSchema, plus shapes the
// generator can't edit.
const prometheusSchema = {
  type: 'object',
  required: ['interval'],
  properties: {
    podMonitorLabels: {
      type: 'object',
      additionalProperties: { type: 'string' },
    },
    interval: { type: 'string', description: 'Scrape interval' },
    endpoints: {
      type: 'array',
      minItems: 1,
      maxItems: 3,
      uniqueItems: true,
      items: { type: 'string', minLength: 3, pattern: '^https?://' },
    },
    replicas: {
      type: 'array',
      items: { type: 'integer', minimum: 1, maximum: 9 },
    },
    modes: {
      type: 'array',
      items: { type: 'string', enum: ['remote', 'local'] },
    },
    tls: { type: 'object', properties: { ca: { type: 'string' } } },
    rules: { type: 'array', items: { type: 'object' } },
  },
};

describe('sectionFromOpenApiSchema', () => {
  it('maps scalar, map and list shapes to UI Generator fields', () => {
    expect(sectionFromOpenApiSchema(prometheusSchema, 'parameters')).toEqual({
      section: {
        components: {
          podMonitorLabels: {
            uiType: FieldType.Map,
            path: 'parameters.podMonitorLabels',
            fieldParams: { label: 'podMonitorLabels', helperText: undefined },
            validation: {},
            itemTemplate: {
              uiType: 'group',
              groupType: GroupType.Line,
              components: {
                key: {
                  uiType: FieldType.Text,
                  path: 'key',
                  fieldParams: {},
                },
                value: {
                  uiType: FieldType.Text,
                  path: 'value',
                  fieldParams: {},
                },
              },
            },
          },
          interval: {
            uiType: FieldType.Text,
            path: 'parameters.interval',
            fieldParams: { label: 'interval', helperText: 'Scrape interval' },
            validation: { required: true },
          },
          endpoints: {
            uiType: FieldType.List,
            path: 'parameters.endpoints',
            fieldParams: { label: 'endpoints', helperText: undefined },
            validation: { min: 1, max: 3, unique: true },
            itemTemplate: {
              uiType: FieldType.Text,
              validation: {
                min: 3,
                regex: { pattern: '^https?://' },
              },
            },
          },
          replicas: {
            uiType: FieldType.List,
            path: 'parameters.replicas',
            fieldParams: { label: 'replicas', helperText: undefined },
            validation: {},
            itemTemplate: {
              uiType: FieldType.Number,
              validation: { int: true, min: 1, max: 9 },
            },
          },
          modes: {
            uiType: FieldType.List,
            path: 'parameters.modes',
            fieldParams: { label: 'modes', helperText: undefined },
            validation: {},
            itemTemplate: {
              uiType: FieldType.Select,
              fieldParams: {
                options: [
                  { label: 'remote', value: 'remote' },
                  { label: 'local', value: 'local' },
                ],
                multiple: false,
              },
            },
          },
        },
        componentsOrder: [
          'podMonitorLabels',
          'interval',
          'endpoints',
          'replicas',
          'modes',
        ],
      },
      skippedProperties: ['tls', 'rules'],
    });
  });

  it('has no section without an object schema or editable properties', () => {
    expect(sectionFromOpenApiSchema(undefined, 'parameters')).toEqual({
      section: undefined,
      skippedProperties: [],
    });
    expect(
      sectionFromOpenApiSchema(
        { type: 'object', properties: { replicas: { type: 'integer' } } },
        'parameters'
      )
    ).toEqual({ section: undefined, skippedProperties: ['replicas'] });
  });
});

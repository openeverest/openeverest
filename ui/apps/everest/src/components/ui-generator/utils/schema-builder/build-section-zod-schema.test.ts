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

import { describe, it, expect } from 'vitest';
import { buildSectionZodSchema } from './build-section-zod-schema';
import type {
  Section,
  Component,
} from 'components/ui-generator/ui-generator.types';
import { FieldType } from 'components/ui-generator/ui-generator.types';

const makeTextComponent = (
  path: string,
  overrides: Partial<Component> = {}
): Component =>
  ({
    uiType: FieldType.Text,
    path,
    fieldParams: { label: path },
    ...overrides,
  }) as Component;

const makeNumberComponent = (
  path: string,
  overrides: Partial<Component> = {}
): Component =>
  ({
    uiType: FieldType.Number,
    path,
    fieldParams: { label: path },
    ...overrides,
  }) as Component;

describe('buildSectionZodSchema', () => {
  it('returns passthrough schema for missing section', () => {
    const { schema } = buildSectionZodSchema('missing', {});
    const result = schema.safeParse({ anything: 'goes' });
    expect(result.success).toBe(true);
  });

  it('validates only the target section fields', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeTextComponent('spec.name', {
            validation: { required: true },
          }),
        },
      },
      resources: {
        components: {
          cpu: makeNumberComponent('spec.cpu', {
            validation: { required: true, min: 1 },
          }),
        },
      },
    };

    const { schema } = buildSectionZodSchema('basic', sections);

    // Valid: basic section field present, resources field missing but passthrough allows it
    const valid = schema.safeParse({ spec: { name: 'test' } });
    expect(valid.success).toBe(true);

    // Invalid: basic section required field missing
    const invalid = schema.safeParse({ spec: { name: '' } });
    expect(invalid.success).toBe(false);
  });

  it('allows extra keys via passthrough', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeTextComponent('spec.name'),
        },
      },
    };

    const { schema } = buildSectionZodSchema('basic', sections);
    const result = schema.safeParse({
      spec: { name: 'test', extraField: 'value' },
      other: 123,
    });
    expect(result.success).toBe(true);
  });

  // Edit mode: an instance without spec.components.engine.parameters leaves the
  // optional configuration field (and so its parent) undefined.
  it('accepts an absent parent object when all of its fields are optional', () => {
    const sections: Record<string, Section> = {
      advanced: {
        components: {
          storageClass: makeTextComponent(
            'spec.components.engine.storage.storageClass',
            { validation: { required: true } }
          ),
          configuration: makeTextComponent(
            'spec.components.engine.parameters.configuration'
          ),
        },
      },
    };

    const { schema } = buildSectionZodSchema('advanced', sections);

    expect(
      schema.safeParse({
        spec: { components: { engine: { storage: { storageClass: 'x' } } } },
      }).success
    ).toBe(true);
    expect(
      schema.safeParse({ spec: { components: { engine: {} } } }).success
    ).toBe(false);
  });
  it('rejects empty values for required data-source selects', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          storageClass: {
            uiType: FieldType.Select,
            path: 'spec.storageClass',
            fieldParams: {
              label: 'Storage class',
            },
            dataSource: {
              provider: 'storage-classes',
            },
            validation: {
              required: true,
            },
          },
        },
      },
    };

    const { schema } = buildSectionZodSchema('basic', sections);

    const result = schema.safeParse({
      spec: { storageClass: '' },
    });

    expect(result.success).toBe(false);

    if (!result.success) {
      expect(result.error.issues.map((issue) => issue.message)).toContain(
        'Field is required'
      );
    }
  });

  it('accepts empty values for optional data-source selects', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          storageClass: {
            uiType: FieldType.Select,
            path: 'spec.storageClass',
            fieldParams: {
              label: 'Storage class',
            },
            dataSource: {
              provider: 'storage-classes',
            },
            validation: {
              required: false,
            },
          },
        },
      },
    };

    const { schema } = buildSectionZodSchema('basic', sections);

    expect(
      schema.safeParse({
        spec: { storageClass: '' },
      }).success
    ).toBe(true);

    expect(
      schema.safeParse({
        spec: {},
      }).success
    ).toBe(true);
  });

  it('enforces required validation when select options are empty', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          storageClass: {
            uiType: FieldType.Select,
            path: 'spec.storageClass',
            fieldParams: {
              label: 'Storage class',
              options: [],
            },
            validation: {
              required: true,
            },
          },
        },
      },
    };

    const { schema } = buildSectionZodSchema('basic', sections);

    expect(
      schema.safeParse({
        spec: { storageClass: '' },
      }).success
    ).toBe(false);

    expect(
      schema.safeParse({
        spec: { storageClass: 'standard' },
      }).success
    ).toBe(true);
  });

  it('preserves validation for selects with static options', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          storageClass: {
            uiType: FieldType.Select,
            path: 'spec.storageClass',
            fieldParams: {
              label: 'Storage class',
              options: [
                { label: 'Standard', value: 'standard' },
                { label: 'Premium', value: 'premium' },
              ],
            },
            validation: {
              required: true,
            },
          },
        },
      },
    };

    const { schema } = buildSectionZodSchema('basic', sections);

    expect(
      schema.safeParse({
        spec: { storageClass: 'standard' },
      }).success
    ).toBe(true);

    expect(
      schema.safeParse({
        spec: { storageClass: '' },
      }).success
    ).toBe(false);

    expect(
      schema.safeParse({
        spec: { storageClass: 'invalid' },
      }).success
    ).toBe(false);
  });
});

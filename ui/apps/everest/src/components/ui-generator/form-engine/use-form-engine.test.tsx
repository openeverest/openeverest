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

import { ComponentType } from 'react';
import { render, renderHook, screen } from '@testing-library/react';
import { FormProvider, useForm } from 'react-hook-form';
import { TestWrapper } from 'utils/test';
import { FieldType, FormMode, TopologyUISchemas } from '../ui-generator.types';
import { preprocessSchema } from '../utils/preprocess/preprocess-schema';
import { StepProps } from './types';
import { useFormEngine } from './use-form-engine';

const SCHEMA: TopologyUISchemas = {
  single: {
    sections: {
      base: {
        components: {
          users: {
            uiType: FieldType.Text,
            path: 'spec.userSecretRef.name',
            fieldParams: { label: 'Users' },
            validation: { modes: { [FormMode.Import]: { required: true } } },
          },
          nodes: {
            uiType: FieldType.Number,
            path: 'spec.replicas',
            fieldParams: { label: 'Nodes' },
            validation: { modes: { [FormMode.Import]: { min: 5 } } },
          },
        },
      },
    },
  },
};

const StepHarness = ({ Step }: { Step: ComponentType<StepProps> }) => {
  const methods = useForm();
  return (
    <FormProvider {...methods}>
      <Step />
    </FormProvider>
  );
};

describe('useFormEngine', () => {
  it.each([{ order: ['basic'] }, { order: [] }])(
    'keeps unlisted sections and their validation errors reachable ($order)',
    ({ order }) => {
      const uiSchema: TopologyUISchemas = {
        single: {
          sectionsOrder: order,
          sections: {
            basic: { components: {} },
            advanced: {
              components: {
                token: {
                  uiType: FieldType.Text,
                  path: 'spec.token',
                  fieldParams: { label: 'Token' },
                  validation: { required: true },
                },
              },
            },
          },
        },
      };
      const { result } = renderHook(() =>
        useFormEngine({ uiSchema, selectedTopology: 'single' })
      );

      expect(result.current.steps.map((step) => step.sectionKey)).toEqual([
        'basic',
        'advanced',
      ]);
      expect(result.current.fieldToStepMap['spec.token']).toBe(
        'section:advanced'
      );
      expect(result.current.steps[1].fields).toContain('spec.token');
      expect(result.current.zodSchema.safeParse({}).success).toBe(false);
      expect(
        result.current.zodSchema.safeParse({ spec: { token: 'secret' } })
          .success
      ).toBe(true);
    }
  );

  it.each([
    [FormMode.Import, false],
    [FormMode.New, true],
  ])('validates with the rules of the %s mode', (formMode, valid) => {
    const uiSchema = preprocessSchema(SCHEMA, undefined, formMode);
    const { result } = renderHook(() =>
      useFormEngine({ uiSchema, selectedTopology: 'single', formMode })
    );

    expect(result.current.zodSchema.safeParse({}).success).toBe(valid);
  });

  // Fields such as the secret picker hand the mode on to the forms they open.
  it('renders its steps in its form mode', () => {
    const uiSchema = preprocessSchema(SCHEMA, undefined, FormMode.Import);
    const { result } = renderHook(() =>
      useFormEngine({
        uiSchema,
        selectedTopology: 'single',
        formMode: FormMode.Import,
      })
    );

    render(
      <TestWrapper>
        <StepHarness Step={result.current.steps[0].component} />
      </TestWrapper>
    );

    expect(screen.getByLabelText('Nodes')).toHaveAttribute('min', '5');
  });

  it('maps multipath targets to the registered source field', () => {
    const uiSchema = preprocessSchema(
      {
        single: {
          sections: {
            base: {
              components: {
                version: {
                  uiType: FieldType.Text,
                  path: ['spec.engine.version', 'spec.proxy.version'],
                  fieldParams: { label: 'Version' },
                },
              },
            },
          },
        },
      },
      undefined,
      FormMode.New
    );
    const { result } = renderHook(() =>
      useFormEngine({ uiSchema, selectedTopology: 'single' })
    );

    expect(result.current.targetToFieldMap).toMatchObject({
      'spec.engine.version': 'spec.engine.version',
      'spec.proxy.version': 'spec.engine.version',
    });
  });
});

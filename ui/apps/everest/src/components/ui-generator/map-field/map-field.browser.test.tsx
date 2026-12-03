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

import { ReactNode } from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import { FormProvider, useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { userEvent } from 'vitest/browser';
import { TestWrapper } from 'utils/test';
import { keyValueRow } from 'components/ui-generator/test-fixtures/key-value-row.fixture';
import { UIGenerator } from '../ui-generator';
import { FieldType, TopologyUISchemas } from '../ui-generator.types';
import { getDefaultValues } from '../utils/default-values';
import { buildZodSchema } from '../utils/schema-builder';

const uiSchema: TopologyUISchemas = {
  replicaSet: {
    sections: {
      advanced: {
        components: {
          annotations: {
            uiType: FieldType.Map,
            path: 'spec.annotations',
            fieldParams: { label: 'Annotations', defaultValue: { team: 'db' } },
            itemTemplate: keyValueRow({
              key: {
                validation: {
                  regex: { pattern: '^[a-z]+$', message: 'Lowercase only' },
                },
              },
            }),
          },
        },
      },
    },
  },
};

const Form = ({ children }: { children: ReactNode }) => {
  const methods = useForm({
    resolver: zodResolver(buildZodSchema(uiSchema, 'replicaSet').schema),
    mode: 'onChange',
    defaultValues: getDefaultValues(uiSchema, 'replicaSet'),
  });
  return <FormProvider {...methods}>{children}</FormProvider>;
};

const middleOf = (element: HTMLElement) => {
  const { top, bottom } = element.getBoundingClientRect();
  return (top + bottom) / 2;
};

describe('MapField layout', () => {
  it('keeps the Remove button level with the inputs when an error shows under one', async () => {
    render(
      <TestWrapper>
        <Form>
          <UIGenerator
            sections={uiSchema.replicaSet.sections}
            sectionKey="advanced"
          />
        </Form>
      </TestWrapper>
    );
    const key = screen.getByRole('textbox', { name: 'Key 1' });
    const remove = screen.getByRole('button', { name: 'Remove 1' });

    await userEvent.fill(key, 'Team');
    await waitFor(() =>
      expect(screen.getByText('Lowercase only')).toBeInTheDocument()
    );

    expect(Math.abs(middleOf(remove) - middleOf(key))).toBeLessThanOrEqual(1);
  });
});

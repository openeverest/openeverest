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

const LOWERCASE = { pattern: '^[a-z]+$', message: 'Lowercase only' };

// A section for each field, so a test draws one of them.
const uiSchema: TopologyUISchemas = {
  replicaSet: {
    sections: {
      map: {
        components: {
          annotations: {
            uiType: FieldType.Map,
            path: 'spec.annotations',
            fieldParams: { label: 'Annotations', defaultValue: { team: 'db' } },
            itemTemplate: keyValueRow({
              key: { validation: { regex: LOWERCASE } },
            }),
          },
        },
      },
      list: {
        components: {
          roles: {
            uiType: FieldType.List,
            path: 'spec.roles',
            fieldParams: { label: 'Roles', defaultValue: ['admin'] },
            itemTemplate: {
              uiType: FieldType.Text,
              fieldParams: {},
              validation: { regex: LOWERCASE },
            },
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

describe('RowsField layout', () => {
  it.each([
    ['map', 'Key 1'],
    ['list', 'Value 1'],
  ])(
    "keeps a %s row's Remove button level with its inputs when an error shows under one",
    async (sectionKey, inputName) => {
      render(
        <TestWrapper>
          <Form>
            <UIGenerator
              sections={uiSchema.replicaSet.sections}
              sectionKey={sectionKey}
            />
          </Form>
        </TestWrapper>
      );
      const input = screen.getByRole('textbox', { name: inputName });
      const remove = screen.getByRole('button', { name: 'Remove 1' });

      await userEvent.fill(input, 'Team');
      await waitFor(() =>
        expect(screen.getByText(LOWERCASE.message)).toBeInTheDocument()
      );

      expect(Math.abs(middleOf(remove) - middleOf(input))).toBeLessThanOrEqual(
        1
      );
    }
  );
});

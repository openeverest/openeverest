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

import { render, screen } from '@testing-library/react';
import { FormProvider, useForm } from 'react-hook-form';
import { TestWrapper } from 'utils/test';
import { UIGenerator } from '../ui-generator';
import {
  type Component,
  type ComponentGroup,
  FieldType,
  GroupDirection,
  GroupType,
} from '../ui-generator.types';
import { preprocessSchema } from '../utils/preprocess/preprocess-schema';

const field = (name: string): Component => ({
  uiType: FieldType.Text,
  path: `spec.${name}`,
  fieldParams: { label: name },
});

const group = (settings: Partial<ComponentGroup> = {}): ComponentGroup => ({
  uiType: 'group',
  components: { cpu: field('cpu'), memory: field('memory') },
  ...settings,
});

const Form = ({ item }: { item: ComponentGroup }) => {
  const schema = preprocessSchema({
    replicaSet: { sections: { resources: { components: { item } } } },
  });
  return (
    <TestWrapper>
      <FormProvider {...useForm()}>
        <UIGenerator
          sections={schema.replicaSet.sections}
          sectionKey="resources"
        />
      </FormProvider>
    </TestWrapper>
  );
};

// The box that lays out the field: the parent of its input's root.
const layoutOf = (name: string) =>
  screen.getByLabelText(name).closest('.MuiFormControl-root')?.parentElement;

describe('UIGenerator - groupParams.direction', () => {
  it('stacks the fields when direction is omitted', () => {
    render(<Form item={group()} />);
    expect(layoutOf('cpu')).toHaveStyle({ flexDirection: 'column' });
  });

  it.each([undefined, GroupType.Bordered, GroupType.Accordion])(
    'puts the fields of a group with groupType %s in a row',
    (groupType) => {
      render(
        <Form
          item={group({
            groupType,
            groupParams: { direction: GroupDirection.Row },
          })}
        />
      );
      expect(layoutOf('cpu')).toHaveStyle({ flexDirection: 'row' });
      expect(layoutOf('cpu')).toBe(layoutOf('memory'));
    }
  );

  it('keeps a nested group in its own direction', () => {
    render(
      <Form
        item={group({
          groupParams: { direction: GroupDirection.Row },
          components: { name: field('name'), limits: group() },
        })}
      />
    );
    expect(layoutOf('name')).toHaveStyle({ flexDirection: 'row' });
    expect(layoutOf('cpu')).toHaveStyle({ flexDirection: 'column' });
  });
});

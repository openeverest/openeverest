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
import { UIGenerator } from 'components/ui-generator/ui-generator';
import {
  Component,
  FieldType,
  GroupType,
} from 'components/ui-generator/ui-generator.types';

vi.mock(
  'components/ui-generator/api-providers/registry',
  async (importOriginal) => {
    const storageClasses = {
      options: [{ label: 'standard', value: 'standard' }],
      isLoading: false,
      error: null,
      isEmpty: false,
    };
    return {
      ...(await importOriginal<object>()),
      useProviderOptions: () => storageClasses,
    };
  }
);

vi.mock('hooks/api/useClusterName', () => ({
  useClusterName: () => 'main',
}));

const disk: Component = {
  uiType: FieldType.Number,
  path: 'spec.disk',
  fieldParams: { label: 'Disk' },
};

const storageClass: Component = {
  uiType: FieldType.Select,
  path: 'spec.storageClass',
  fieldParams: { label: 'Storage class' },
  dataSource: { provider: 'storageClasses' },
};

const LineGroup = ({
  components,
}: {
  components: Record<string, Component>;
}) => {
  const methods = useForm({
    defaultValues: { spec: { disk: 10, storageClass: 'standard' } },
  });
  return (
    <FormProvider {...methods}>
      <UIGenerator
        sections={{
          resources: {
            components: {
              row: { uiType: 'group', groupType: GroupType.Line, components },
            },
          },
        }}
        sectionKey="resources"
      />
    </FormProvider>
  );
};

const boxOf = (input: HTMLElement) =>
  (input.closest('.MuiInputBase-root') ?? input).getBoundingClientRect();

describe('StackWrapper layout', () => {
  it.each([
    ['last', { disk, storageClass }],
    ['first', { storageClass, disk }],
  ])(
    'lines up a data-source select placed %s with the input next to it',
    (_position, components) => {
      render(
        <TestWrapper>
          <LineGroup components={components} />
        </TestWrapper>
      );
      const diskBox = boxOf(screen.getByRole('spinbutton', { name: 'Disk' }));
      const selectBox = boxOf(
        screen.getByRole('combobox', { name: 'Storage class' })
      );
      const [left, right] =
        diskBox.left < selectBox.left
          ? [diskBox, selectBox]
          : [selectBox, diskBox];

      expect(selectBox.top).toBeCloseTo(diskBox.top, 0);
      expect(selectBox.width).toBeCloseTo(diskBox.width, 0);
      expect(right.left - left.right).toBeCloseTo(16, 0);
    }
  );
});

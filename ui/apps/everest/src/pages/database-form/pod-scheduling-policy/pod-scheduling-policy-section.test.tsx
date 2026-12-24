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
import { AffinityOperator } from 'shared-types/affinity.types';
import {
  WidgetComponent,
  WIDGET_UI_TYPE,
  WidgetType,
} from 'components/ui-generator/ui-generator.types';
import { PodSchedulingPolicySection } from './pod-scheduling-policy-section';
import { Messages as AffinityMessages } from './affinity/affinity-rule-editor.messages';

const enginePath = 'spec.components.engine.schedulingPolicy.affinity';

const item: WidgetComponent = {
  uiType: WIDGET_UI_TYPE,
  widgetType: WidgetType.PodSchedulingPolicy,
  id: 'podSchedulingPolicy',
  _widgetTargets: [{ key: 'engine', path: enginePath }],
};

const engineAffinity = {
  nodeAffinity: {
    requiredDuringSchedulingIgnoredDuringExecution: {
      nodeSelectorTerms: [
        {
          matchExpressions: [
            {
              key: 'disktype',
              operator: AffinityOperator.In,
              values: ['ssd'],
            },
          ],
        },
      ],
    },
  },
};

const Wrapper = ({ disabled }: { disabled?: boolean }) => {
  const methods = useForm({
    defaultValues: {
      spec: {
        components: {
          engine: { schedulingPolicy: { affinity: engineAffinity } },
        },
      },
    },
  });

  return (
    <TestWrapper>
      <FormProvider {...methods}>
        <PodSchedulingPolicySection
          name="podSchedulingPolicy"
          item={item}
          disabled={disabled}
        />
      </FormProvider>
    </TestWrapper>
  );
};

describe('PodSchedulingPolicySection', () => {
  it('lets the user add, edit and delete affinity groups', () => {
    render(<Wrapper />);

    expect(screen.getByText('disktype')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: AffinityMessages.addGroup })
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('edit-editable-item-button-affinity-group-0')
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('delete-editable-item-button-affinity-group-0')
    ).toBeInTheDocument();
  });

  it('hides add, edit and delete when the host disables the widget', () => {
    render(<Wrapper disabled />);

    expect(screen.getByText('disktype')).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: AffinityMessages.addGroup })
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('edit-editable-item-button-affinity-group-0')
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('delete-editable-item-button-affinity-group-0')
    ).not.toBeInTheDocument();
  });
});

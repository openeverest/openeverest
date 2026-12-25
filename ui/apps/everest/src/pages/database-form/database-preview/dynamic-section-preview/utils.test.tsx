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

import { fireEvent, render, screen } from '@testing-library/react';
import { renderComponent } from './utils';
import { DynamicSectionPreview } from './dynamic-section-preview';
import { AffinityOperator } from 'shared-types/affinity.types';
import {
  Component,
  ComponentGroup,
  FieldType,
  FormMode,
  GroupType,
  ListComponent,
  WIDGET_UI_TYPE,
  WidgetType,
} from 'components/ui-generator/ui-generator.types';
import { keyValueRow } from 'components/ui-generator/test-fixtures/key-value-row.fixture';
import { TOGGLEABLE_SWITCHES_KEY } from 'components/ui-generator/utils/toggleable/toggleable';
import { preprocessSchema } from 'components/ui-generator/utils/preprocess/preprocess-schema';
import { TestWrapper } from 'utils/test';

const makeSelectComponent = (path: string, label: string): Component => ({
  uiType: FieldType.Select,
  path,
  fieldParams: {
    label,
    options: [
      { label: 'Version 8.0', value: '8.0' },
      { label: 'Version 8.1', value: '8.1' },
    ],
  },
});

const makeTextComponent = (path: string, label: string): Component => ({
  uiType: FieldType.Text,
  path,
  fieldParams: { label },
});

describe('renderComponent - string values are shown correctly in preview', () => {
  it('renders a string value (e.g. databaseVersion) instead of "-"', () => {
    const component = makeSelectComponent('spec.databaseVersion', 'Version');
    const formValues = { spec: { databaseVersion: '8.0' } };

    render(
      <TestWrapper>
        <>{renderComponent('databaseVersion', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Version: 8.0')).toBeInTheDocument();
  });

  it('shows "-" when the value is undefined', () => {
    const component = makeSelectComponent('spec.databaseVersion', 'Version');
    const formValues = { spec: {} };

    render(
      <TestWrapper>
        <>{renderComponent('databaseVersion', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Version: -')).toBeInTheDocument();
  });

  it('shows "-" when the value is null', () => {
    const component = makeSelectComponent('spec.databaseVersion', 'Version');
    const formValues = { spec: { databaseVersion: null } };

    render(
      <TestWrapper>
        <>{renderComponent('databaseVersion', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Version: -')).toBeInTheDocument();
  });

  it('renders a plain text value', () => {
    const component = makeTextComponent('spec.clusterName', 'Cluster Name');
    const formValues = { spec: { clusterName: 'my-cluster' } };

    render(
      <TestWrapper>
        <>{renderComponent('clusterName', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Cluster Name: my-cluster')).toBeInTheDocument();
  });

  it('renders boolean true as "Enabled"', () => {
    const component = makeTextComponent('spec.monitoring', 'Monitoring');
    const formValues = { spec: { monitoring: true } };

    render(
      <TestWrapper>
        <>{renderComponent('monitoring', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Monitoring: Enabled')).toBeInTheDocument();
  });

  it('renders boolean false as "Disabled"', () => {
    const component = makeTextComponent('spec.monitoring', 'Monitoring');
    const formValues = { spec: { monitoring: false } };

    render(
      <TestWrapper>
        <>{renderComponent('monitoring', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Monitoring: Disabled')).toBeInTheDocument();
  });

  it('renders a numeric value as a string', () => {
    const component = makeTextComponent('spec.replicas', 'Replicas');
    const formValues = { spec: { replicas: 3 } };

    render(
      <TestWrapper>
        <>{renderComponent('replicas', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Replicas: 3')).toBeInTheDocument();
  });

  it('renders quantity fields with unitLabel / unit', () => {
    const cpu: Component = {
      uiType: FieldType.Quantity,
      path: 'spec.resources.cpu',
      fieldParams: { label: 'CPU', unitLabel: 'cores', step: 0.1 },
    };
    const memory: Component = {
      uiType: FieldType.Quantity,
      path: 'spec.resources.memory',
      fieldParams: { label: 'Memory', unit: 'Gi' },
    };

    render(
      <TestWrapper>
        <>
          {renderComponent('cpu', cpu, { spec: { resources: { cpu: 0.5 } } })}
          {renderComponent('memory', memory, {
            spec: { resources: { memory: 10 } },
          })}
        </>
      </TestWrapper>
    );

    expect(screen.getByText('CPU: 0.5 cores')).toBeInTheDocument();
    expect(screen.getByText('Memory: 10 Gi')).toBeInTheDocument();
  });

  it('renders a typed quantity in the field unit, not as bytes', () => {
    const memory: Component = {
      uiType: FieldType.Quantity,
      path: 'spec.resources.memory',
      fieldParams: { label: 'Memory', unit: 'Gi' },
    };

    render(
      <TestWrapper>
        {renderComponent('memory', memory, {
          spec: { resources: { memory: '4' } },
        })}
      </TestWrapper>
    );

    expect(screen.getByText('Memory: 4 Gi')).toBeInTheDocument();
  });

  it('uses first path from multipath field for preview lookup', () => {
    const component: Component = {
      uiType: FieldType.Text,
      path: ['spec.engine.version', 'spec.proxy.version'],
      fieldParams: { label: 'Version' },
    };
    const formValues = {
      spec: {
        engine: { version: '8.0.41' },
      },
    };

    render(
      <TestWrapper>
        <>{renderComponent('engineVersion', component, formValues)}</>
      </TestWrapper>
    );

    expect(screen.getByText('Version: 8.0.41')).toBeInTheDocument();
  });

  it('masks a password value', () => {
    const component: Component = {
      uiType: FieldType.Text,
      path: 'spec.token',
      fieldParams: { label: 'Token', type: 'password' },
    };

    render(
      <TestWrapper>
        <>
          {renderComponent('token', component, { spec: { token: 's3cr3t' } })}
        </>
      </TestWrapper>
    );

    expect(screen.getByText('Token: ***************')).toBeInTheDocument();
    expect(screen.queryByText(/s3cr3t/)).not.toBeInTheDocument();
  });
});

describe('renderComponent - map field', () => {
  const env: Component = {
    uiType: FieldType.Map,
    path: 'spec.env',
    fieldParams: { label: 'Environment' },
    itemTemplate: keyValueRow({
      value: { fieldParams: { type: 'password' } },
    }),
  };

  it('sums the rows up in a count; the dialog masks values like their inputs', () => {
    Object.assign(navigator, { clipboard: { writeText: vi.fn() } });

    render(
      <TestWrapper>
        <>
          {renderComponent('env', env, {
            spec: {
              env: [
                { key: 'API_KEY', value: 'secret' },
                { key: '', value: '' },
                { key: 'TAGS', value: 'a,b' },
              ],
            },
          })}
        </>
      </TestWrapper>
    );

    expect(screen.getByText('Environment:')).toBeInTheDocument();
    const toggle = screen.getByTestId('preview-map-field-toggle');
    expect(toggle).toHaveTextContent('2 entries');

    fireEvent.click(toggle);
    expect(screen.getByText('API_KEY')).toBeInTheDocument();
    expect(screen.getAllByText('***************')).toHaveLength(2);
    expect(screen.queryByText(/secret/)).not.toBeInTheDocument();
    // A copy would hand over the mask, not the entry.
    expect(screen.queryByRole('button', { name: 'Copy all' })).toBeNull();
  });

  it('shows a dash for a map with no entries', () => {
    render(
      <TestWrapper>
        <>{renderComponent('env', env, { spec: { env: [] } })}</>
      </TestWrapper>
    );

    expect(screen.getByText('Environment: -')).toBeInTheDocument();
  });
});

describe('renderComponent - list field', () => {
  const sourceRanges: ListComponent = {
    uiType: FieldType.List,
    path: 'spec.sourceRanges',
    fieldParams: { label: 'Source ranges' },
    itemTemplate: { uiType: FieldType.Text },
  };
  const rows = [
    { value: '10.0.0.0/8' },
    { value: '' },
    { value: '192.168.0.0/16' },
  ];

  it('sums the rows up in a count that opens the values alone, to copy as one', () => {
    const writeText = vi.fn();
    Object.assign(navigator, { clipboard: { writeText } });
    render(
      <TestWrapper>
        <>
          {renderComponent('sourceRanges', sourceRanges, {
            spec: { sourceRanges: rows },
          })}
        </>
      </TestWrapper>
    );

    expect(screen.getByText('Source ranges:')).toBeInTheDocument();
    const toggle = screen.getByTestId('preview-list-field-toggle');
    expect(toggle).toHaveTextContent('2 entries');

    fireEvent.click(toggle);
    expect(screen.getByText('192.168.0.0/16')).toBeInTheDocument();
    // A list has no keys to show a column of.
    expect(screen.getAllByRole('columnheader')).toHaveLength(1);
    expect(screen.queryByText('Key')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Copy all' }));
    expect(writeText).toHaveBeenCalledWith(
      '- "10.0.0.0/8"\n- "192.168.0.0/16"'
    );
  });

  it('masks the values of a password item, and offers no copy of the mask', () => {
    const tokens: ListComponent = {
      ...sourceRanges,
      itemTemplate: {
        uiType: FieldType.Text,
        fieldParams: { type: 'password' },
      },
    };
    render(
      <TestWrapper>
        <>
          {renderComponent('tokens', tokens, {
            spec: { sourceRanges: [{ value: 's3cr3t' }] },
          })}
        </>
      </TestWrapper>
    );

    fireEvent.click(screen.getByTestId('preview-list-field-toggle'));
    expect(screen.getByText('***************')).toBeInTheDocument();
    expect(screen.queryByText(/s3cr3t/)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Copy all' })).toBeNull();
  });

  it('shows a dash for a list with no entries', () => {
    render(
      <TestWrapper>
        <>
          {renderComponent('sourceRanges', sourceRanges, {
            spec: { sourceRanges: [{ value: '' }] },
          })}
        </>
      </TestWrapper>
    );

    expect(screen.getByText('Source ranges: -')).toBeInTheDocument();
  });
});

describe('renderComponent - toggleable group', () => {
  const rawMonitoring: ComponentGroup = {
    uiType: 'group',
    groupType: GroupType.Toggleable,
    label: 'Monitoring',
    components: {
      endpoint: makeTextComponent('spec.monitoring.endpoint', 'Endpoint'),
    },
  };
  const monitoring = preprocessSchema({
    replicaSet: {
      sections: { advanced: { components: { monitoring: rawMonitoring } } },
    },
  }).replicaSet.sections.advanced.components.monitoring;

  const renderWithSwitch = (switchOn: boolean) =>
    render(
      <TestWrapper>
        <>
          {renderComponent('monitoring', monitoring, {
            [TOGGLEABLE_SWITCHES_KEY]: {
              'advanced~monitoring': switchOn,
            },
            spec: { monitoring: { endpoint: 'pmm:443' } },
          })}
        </>
      </TestWrapper>
    );

  it('summarises a switched-off section as disabled, without its fields', () => {
    renderWithSwitch(false);

    expect(screen.getByText('Monitoring: Disabled')).toBeInTheDocument();
    expect(screen.queryByText(/Endpoint/)).not.toBeInTheDocument();
  });

  it('lists the fields of a switched-on section', () => {
    renderWithSwitch(true);

    expect(screen.getByText('Endpoint: pmm:443')).toBeInTheDocument();
    expect(screen.queryByText('Monitoring: Disabled')).not.toBeInTheDocument();
  });
});

describe('DynamicSectionPreview - mode-hidden group', () => {
  // Mirrors the "Group-level modes" example in docs/ui/ui-generator/Readme.md.
  const monitoringFromDocs: ComponentGroup = {
    uiType: 'group',
    groupType: GroupType.Bordered,
    label: 'Monitoring',
    modes: {
      [FormMode.Restore]: { hidden: true },
      [FormMode.Edit]: { disabled: true },
    },
    components: {
      endpoint: {
        uiType: FieldType.Select,
        path: 'spec.monitoring.monitoringConfigName',
        fieldParams: { label: 'Endpoint', options: [] },
      },
      interval: {
        uiType: FieldType.Number,
        path: 'spec.monitoring.scrapeIntervalSeconds',
        fieldParams: { label: 'Interval' },
      },
    },
    componentsOrder: ['endpoint', 'interval'],
  };
  const formValues = {
    spec: {
      monitoring: { monitoringConfigName: 'pmm', scrapeIntervalSeconds: 30 },
    },
  };

  const renderPreview = (formMode: FormMode) => {
    const { advanced } = preprocessSchema(
      {
        replicaSet: {
          sections: {
            advanced: { components: { monitoring: monitoringFromDocs } },
          },
        },
      },
      undefined,
      formMode
    ).replicaSet.sections;

    return render(
      <TestWrapper>
        <DynamicSectionPreview section={advanced} formValues={formValues} />
      </TestWrapper>
    );
  };

  it('renders nothing for the group in the mode that hides it', () => {
    renderPreview(FormMode.Restore);

    expect(screen.queryByTestId('preview-content')).not.toBeInTheDocument();
    expect(screen.queryByText(/monitoring/i)).not.toBeInTheDocument();
  });

  it('lists the group fields in a mode that does not hide it', () => {
    renderPreview(FormMode.Edit);

    expect(screen.getByText('Endpoint: pmm')).toBeInTheDocument();
    expect(screen.getByText('Interval: 30')).toBeInTheDocument();
  });
});

describe('renderComponent - widget markers', () => {
  const enginePath = 'spec.components.engine.schedulingPolicy.affinity';
  const marker: Component = {
    uiType: WIDGET_UI_TYPE,
    widgetType: WidgetType.PodSchedulingPolicy,
    id: 'podSchedulingPolicy',
    _widgetTargets: [
      { key: 'engine', path: enginePath },
      { key: 'proxy', path: 'spec.components.proxy.schedulingPolicy.affinity' },
    ],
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

  const renderMarker = (formValues: Record<string, unknown>) =>
    render(
      <TestWrapper>
        <>{renderComponent('podSchedulingPolicy', marker, formValues)}</>
      </TestWrapper>
    );

  it('digests rules per component and opens the full view on demand', () => {
    renderMarker({
      spec: {
        components: {
          engine: { schedulingPolicy: { affinity: engineAffinity } },
        },
      },
    });

    expect(screen.getByText('engine: 1 required')).toBeInTheDocument();
    expect(screen.queryByText(/^proxy:/)).not.toBeInTheDocument();
    expect(screen.queryByText('disktype')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('preview-widget-toggle'));

    expect(screen.getByText('disktype')).toBeInTheDocument();
  });

  it('shows a dash when no component has rules', () => {
    renderMarker({ spec: {} });

    expect(screen.getByText('Pod scheduling policy: -')).toBeInTheDocument();
    expect(
      screen.queryByTestId('preview-widget-toggle')
    ).not.toBeInTheDocument();
  });
});

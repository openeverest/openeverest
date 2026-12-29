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

import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { AxiosError, AxiosHeaders } from 'axios';
import { TestWrapper } from 'utils/test';
import type {
  Component,
  Section,
} from 'components/ui-generator/ui-generator.types';
import {
  FieldType,
  FormMode,
  GroupType,
  WIDGET_UI_TYPE,
  WidgetType,
} from 'components/ui-generator/ui-generator.types';
import { keyValueRow } from 'components/ui-generator/test-fixtures/key-value-row.fixture';
import type { Instance, Provider } from 'shared-types/api.types';
import { preprocessSchema } from 'components/ui-generator/utils/preprocess/preprocess-schema';
import { Messages } from 'components/ui-generator/api-providers/data-source-field/data-source-field.messages';
import { Messages as ProvidersMessages } from 'components/ui-generator/api-providers/providers.messages';
import SectionEditModal from './section-edit-modal';

const { mutate, mutationOptions, storageClasses } = vi.hoisted(() => {
  const storageClassesResult: {
    data?: { metadata: { name: string }; provisioner: string }[];
  } = {};
  return {
    mutate: vi.fn(),
    mutationOptions: {
      current: undefined as
        | {
            onError?: (error: unknown) => void;
            suppressForbiddenNotifications?: boolean;
            suppressInvalidNotifications?: boolean;
          }
        | undefined,
    },
    storageClasses: storageClassesResult,
  };
});

vi.mock('hooks/api/storage-classes/useStorageClasses', () => ({
  useStorageClassesList: () => storageClasses,
}));
vi.mock('hooks/api/self-access-reviews', () => ({
  isOperationReviewAvailable: () => true,
  useOperationReview: () => ({
    answerKind: 'scope',
    scope: 'all',
    isLoading: false,
    isRevalidating: false,
    isError: false,
  }),
}));

vi.mock('hooks/api/db-instances/useUpdateDbInstance', () => ({
  useUpdateDbInstanceWithConflictRetry: (
    _instance: unknown,
    options: typeof mutationOptions.current
  ) => {
    mutationOptions.current = options;
    return { mutate };
  },
}));

const makeNumber = (
  path: string,
  label: string,
  validation?: Component['validation']
): Component =>
  ({
    uiType: FieldType.Number,
    path,
    fieldParams: { label },
    ...(validation ? { validation } : {}),
  }) as Component;

describe('SectionEditModal CEL validation', () => {
  it('shows the structured 403 returned by the update mutation', async () => {
    const sections: Record<string, Section> = {
      resources: {
        label: 'Resources',
        components: {
          replicas: makeNumber('spec.components.engine.replicas', 'Replicas'),
        },
      },
    };
    const instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec: { components: { engine: { replicas: 3 } } },
    } as unknown as Instance;

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="resources"
          sections={sections}
          instance={instance}
          provider={{ spec: {} } as Provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );

    const error = new AxiosError('Forbidden', '403', undefined, undefined, {
      data: {
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'spec.components.engine.replicas',
            message: 'You cannot save replicas.',
          },
        ],
      },
      status: 403,
      statusText: 'Forbidden',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });
    act(() => mutationOptions.current?.onError?.(error));

    expect(await screen.findByText('You cannot save replicas.')).toBeVisible();
    expect(mutationOptions.current?.suppressForbiddenNotifications).toBe(true);
  });

  it('revalidates config servers CEL when number of nodes changes', async () => {
    const sections: Record<string, Section> = {
      resources: {
        label: 'Resources',
        components: {
          numberOfNodes: makeNumber(
            'spec.components.engine.replicas',
            'Number of nodes',
            {
              required: true,
              min: 1,
              int: true,
              modes: {
                [FormMode.Edit]: {
                  celExpressions: [
                    {
                      celExpr:
                        '!(spec.components.engine.replicas == 1 && original.spec.components.engine.replicas > 1)',
                      message: 'Cannot scale down to a single node',
                    },
                  ],
                },
              },
            }
          ),
          configServers: makeNumber(
            'spec.components.configServer.replicas',
            'Nº of configuration servers',
            {
              required: true,
              min: 1,
              int: true,
              celExpressions: [
                {
                  celExpr:
                    '!(spec.components.engine.replicas > 1 && spec.components.configServer.replicas == 1)',
                  message:
                    'The number of configuration servers cannot be 1 if the number of data nodes is greater than 1',
                },
              ],
            }
          ),
        },
      },
    };

    const instance = {
      metadata: {
        name: 'test-db',
        namespace: 'ns',
      },
      spec: {
        components: {
          engine: { replicas: 3 },
          configServer: { replicas: 3 },
        },
      },
    } as unknown as Instance;

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="resources"
          sections={sections}
          instance={instance}
          provider={{ spec: {} } as Provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );

    const configServersInput = screen.getByLabelText(
      'Nº of configuration servers'
    );
    const numberOfNodesInput = screen.getByLabelText('Number of nodes');
    const saveButton = screen.getByTestId('form-dialog-save');

    fireEvent.change(configServersInput, { target: { value: '1' } });

    await waitFor(() => {
      expect(
        screen.getByText(
          'The number of configuration servers cannot be 1 if the number of data nodes is greater than 1'
        )
      ).toBeInTheDocument();
    });
    expect(saveButton).toBeDisabled();

    fireEvent.change(numberOfNodesInput, { target: { value: '1' } });

    await waitFor(() => {
      expect(
        screen.queryByText(
          'The number of configuration servers cannot be 1 if the number of data nodes is greater than 1'
        )
      ).not.toBeInTheDocument();
    });

    await waitFor(() => {
      expect(
        screen.getByText('Cannot scale down to a single node')
      ).toBeInTheDocument();
    });
    expect(saveButton).toBeDisabled();
  });

  it('compares quantity fields with original in the same unit so Save stays enabled', async () => {
    mutate.mockClear();

    const sections: Record<string, Section> = {
      resources: {
        label: 'Resources',
        components: {
          cpu: {
            uiType: FieldType.Quantity,
            path: 'spec.components.engine.resources.cpu',
            fieldParams: { label: 'CPU', unitLabel: 'cores' },
            validation: { required: true, min: 0.1 },
          },
          size: {
            uiType: FieldType.Quantity,
            path: 'spec.components.engine.storage.size',
            fieldParams: { label: 'Disk', unit: 'Gi' },
            validation: {
              required: true,
              min: 1,
              modes: {
                [FormMode.Edit]: {
                  celExpressions: [
                    {
                      celExpr:
                        'spec.components.engine.storage.size >= original.spec.components.engine.storage.size',
                      message: 'Disk size cannot be decreased',
                    },
                  ],
                },
              },
            },
          },
        },
      },
    };

    const instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec: {
        topology: { type: 'replicaSet' },
        components: {
          engine: {
            resources: { cpu: '500m' },
            storage: { size: '10240Mi' },
          },
        },
      },
    } as unknown as Instance;

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="resources"
          sections={sections}
          instance={instance}
          provider={{ spec: {} } as Provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );

    const cpuInput = screen.getByLabelText('CPU');
    const saveButton = screen.getByTestId('form-dialog-save');

    fireEvent.change(cpuInput, { target: { value: '1' } });

    await waitFor(() => {
      expect(saveButton).toBeEnabled();
    });
    expect(screen.queryByText(/CEL expression error/i)).not.toBeInTheDocument();
    expect(
      screen.queryByText('Disk size cannot be decreased')
    ).not.toBeInTheDocument();

    fireEvent.click(saveButton);

    await waitFor(() => expect(mutate).toHaveBeenCalled());
    expect(mutate.mock.calls[0][0].spec).toMatchObject({
      components: {
        engine: {
          resources: { cpu: '1' },
          storage: { size: '10240Mi' },
        },
      },
    });
  });
});

describe('SectionEditModal of an instance that names no topology', () => {
  it('writes quantities and badges the way the API takes them', async () => {
    mutate.mockClear();
    const { sections } = preprocessSchema({
      replicaSet: {
        sections: {
          resources: {
            label: 'Resources',
            components: {
              memory: {
                uiType: FieldType.Quantity,
                path: 'spec.components.engine.resources.limits.memory',
                fieldParams: { label: 'Memory', unit: 'Gi' },
              },
              disk: {
                uiType: FieldType.Number,
                path: 'spec.components.engine.storage.size',
                fieldParams: { label: 'Disk', badge: 'Gi', badgeToApi: true },
              },
            },
          },
        },
      },
    }).replicaSet;
    const engine = (memory: string) => ({
      resources: { limits: { memory } },
      storage: { size: '10Gi' },
    });
    const instance: Instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec: {
        providerRef: { name: 'cnpg' },
        components: { engine: engine('768Mi') },
      },
    };
    const provider: Provider = { metadata: { name: 'cnpg' }, spec: {} };

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="resources"
          sections={sections}
          instance={instance}
          provider={provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );

    fireEvent.change(screen.getByLabelText('Memory'), {
      target: { value: '1' },
    });
    const saveButton = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(saveButton).toBeEnabled());
    fireEvent.click(saveButton);

    await waitFor(() => expect(mutate).toHaveBeenCalled());
    expect(mutate.mock.calls[0][0].spec).toEqual({
      providerRef: { name: 'cnpg' },
      components: { engine: engine('1Gi') },
    });
  });
});

describe('SectionEditModal toggleable group', () => {
  it('deletes the saved values of a section switched off on edit', async () => {
    mutate.mockClear();
    const { sections } = preprocessSchema({
      replicaSet: {
        sections: {
          advanced: {
            label: 'Advanced',
            components: {
              monitoring: {
                uiType: 'group',
                groupType: GroupType.Toggleable,
                label: 'Monitoring',
                components: {
                  interval: makeNumber('spec.monitoring.interval', 'Interval'),
                },
              },
            },
          },
        },
      },
    }).replicaSet;

    const instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec: { monitoring: { interval: 30 }, other: 'kept' },
    } as unknown as Instance;

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="advanced"
          sections={sections}
          instance={instance}
          provider={{ spec: {} } as Provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );

    // A saved value means the section loads on.
    const toggle = screen.getByRole('switch', { name: 'Enable Monitoring' });
    expect(toggle).toBeChecked();

    fireEvent.click(toggle);
    const saveButton = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(saveButton).toBeEnabled());
    fireEvent.click(saveButton);

    await waitFor(() => expect(mutate).toHaveBeenCalled());
    // No `monitoring: {}` left behind either.
    expect(mutate.mock.calls[0][0].spec).toEqual({ other: 'kept' });
  });

  it('explains a toggle the API refused to switch off, until the form changes', async () => {
    mutate.mockClear();
    const provider: Provider = {
      spec: {
        topologies: {
          replicaSet: {
            components: {
              hidden: {
                optional: true,
                supportedFields: {
                  openAPIV3Schema: {
                    properties: {
                      schedulingPolicy: {
                        properties: { affinity: {} },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      },
    };
    const { sections } = preprocessSchema(
      {
        replicaSet: {
          sections: {
            resources: {
              label: 'Resources',
              components: {
                hiddenNodes: {
                  uiType: 'group',
                  groupType: GroupType.Toggleable,
                  label: 'Hidden nodes',
                  components: {
                    replicas: makeNumber(
                      'spec.components.hidden.replicas',
                      'Replicas'
                    ),
                    disk: makeNumber(
                      'spec.components.hidden.storage.size',
                      'Disk'
                    ),
                  },
                },
              },
            },
            advanced: {
              label: 'Advanced',
              components: {
                scheduling: {
                  uiType: 'group',
                  label: 'Pod scheduling policy',
                  components: {
                    policy: {
                      uiType: WIDGET_UI_TYPE,
                      widgetType: WidgetType.PodSchedulingPolicy,
                    },
                  },
                },
              },
            },
          },
        },
      },
      provider
    ).replicaSet;
    const instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec: {
        topology: { type: 'replicaSet' },
        components: {
          hidden: {
            type: 'mongod',
            replicas: 2,
            storage: { size: '10Gi', type: 'Persistent' },
            schedulingPolicy: { affinity: { nodeAffinity: {} } },
          },
        },
      },
    } as unknown as Instance;

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="resources"
          sections={sections}
          instance={instance}
          provider={provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );

    fireEvent.click(
      screen.getByRole('switch', { name: 'Enable Hidden nodes' })
    );
    await waitFor(() =>
      expect(screen.getByTestId('form-dialog-save')).toBeEnabled()
    );
    fireEvent.click(screen.getByTestId('form-dialog-save'));
    await waitFor(() => expect(mutate).toHaveBeenCalled());

    const error = new AxiosError('Invalid', '422', undefined, undefined, {
      data: {
        reason: 'Invalid',
        message: 'The instance is invalid.',
        causes: [
          {
            reason: 'FieldValueForbidden',
            field: 'spec.components[hidden].replicas',
            message: 'may not be removed once set',
          },
        ],
      },
      status: 422,
      statusText: 'Invalid',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });
    act(() => mutate.mock.calls[0][1].onError(error));

    const alert = screen.getByRole('alert');
    expect(alert).toHaveFocus();
    [
      "Couldn't switch off Hidden nodes",
      'Pod scheduling policy (Advanced)',
      'spec.components.hidden.type (only in the instance YAML)',
      'delete the whole "hidden" component in the instance YAML',
      'The instance is invalid.',
    ].forEach((text) => expect(alert).toHaveTextContent(text));
    expect(mutationOptions.current?.suppressInvalidNotifications).toBe(true);

    fireEvent.click(
      screen.getByRole('switch', { name: 'Enable Hidden nodes' })
    );
    await waitFor(() =>
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    );
  });
});

describe('SectionEditModal map field', () => {
  it('keeps the saved map of a map field the edit mode hides', async () => {
    mutate.mockClear();
    const { sections } = preprocessSchema({
      replicaSet: {
        sections: {
          advanced: {
            label: 'Advanced',
            components: {
              labels: {
                uiType: FieldType.Map,
                path: 'spec.labels',
                fieldParams: { label: 'Labels' },
                itemTemplate: keyValueRow(),
                // Set on create only.
                modes: { [FormMode.Edit]: { uiType: FieldType.Hidden } },
              },
              replicas: makeNumber('spec.replicas', 'Replicas'),
            },
          },
        },
      },
    }).replicaSet;

    const instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec: { labels: { team: 'db' }, replicas: 3 },
    } as unknown as Instance;

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="advanced"
          sections={sections}
          instance={instance}
          provider={{ spec: {} } as Provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );

    fireEvent.change(screen.getByLabelText('Replicas'), {
      target: { value: '5' },
    });
    const saveButton = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(saveButton).toBeEnabled());
    fireEvent.click(saveButton);

    await waitFor(() => expect(mutate).toHaveBeenCalled());
    expect(mutate.mock.calls[0][0].spec).toEqual({
      labels: { team: 'db' },
      replicas: 5,
    });
  });
});

describe.each<[string, Component, string]>([
  [
    'map',
    {
      uiType: FieldType.Map,
      path: 'spec.labels',
      fieldParams: { label: 'Labels' },
      itemTemplate: keyValueRow(),
    },
    'Key 1',
  ],
  [
    'list',
    {
      uiType: FieldType.List,
      path: 'spec.args',
      fieldParams: { label: 'Arguments' },
      itemTemplate: { uiType: FieldType.Text },
    },
    'Value 1',
  ],
])(
  'SectionEditModal with a %s the instance holds no value for',
  (_, field, input) => {
    const { sections } = preprocessSchema({
      replicaSet: {
        sections: { advanced: { label: 'Advanced', components: { field } } },
      },
    }).replicaSet;
    const instance: Instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec: {
        providerRef: { name: 'psmdb' },
        topology: { type: 'replicaSet' },
      },
    };
    const provider: Provider = { metadata: { name: 'psmdb' }, spec: {} };

    const renderModal = () => {
      const onClose = vi.fn();
      render(
        <TestWrapper>
          <SectionEditModal
            sectionKey="advanced"
            sections={sections}
            instance={instance}
            provider={provider}
            namespace="ns"
            onClose={onClose}
            onSuccess={vi.fn()}
          />
        </TestWrapper>
      );
      return onClose;
    };

    // A click outside closes the dialog only while the form is unchanged.
    const clickOutside = () => {
      const outside = document.querySelector('.MuiDialog-container');
      if (!outside) throw new Error('The dialog is not open');
      fireEvent.mouseDown(outside);
      fireEvent.click(outside);
    };

    it('opens unchanged with its empty row, and saves the instance as it is', async () => {
      mutate.mockClear();
      const onClose = renderModal();

      expect(screen.getByRole('textbox', { name: input })).toHaveValue('');

      const saveButton = screen.getByTestId('form-dialog-save');
      await waitFor(() => expect(saveButton).toBeEnabled());
      fireEvent.click(saveButton);
      await waitFor(() => expect(mutate).toHaveBeenCalled());
      expect(mutate.mock.calls[0][0].spec).toEqual(instance.spec);

      clickOutside();
      expect(onClose).toHaveBeenCalled();
    });

    it('counts as changed once the user types in the row', async () => {
      const onClose = renderModal();

      fireEvent.change(screen.getByRole('textbox', { name: input }), {
        target: { value: 'team' },
      });
      await waitFor(() =>
        expect(screen.getByRole('textbox', { name: input })).toHaveValue('team')
      );

      clickOutside();
      expect(onClose).not.toHaveBeenCalled();
    });
  }
);

describe('SectionEditModal dataSource field disabled on edit', () => {
  const { sections } = preprocessSchema({
    replicaSet: {
      sections: {
        advanced: {
          label: 'Advanced',
          components: {
            storageClass: {
              uiType: FieldType.Select,
              path: 'spec.storageClass',
              fieldParams: {
                label: 'Storage class',
                modes: { [FormMode.Edit]: { disabled: true } },
              },
              dataSource: { provider: 'storageClasses' },
            },
            interval: makeNumber('spec.interval', 'Interval'),
          },
        },
      },
    },
  }).replicaSet;

  const renderModal = (spec: Record<string, unknown>) => {
    const instance = {
      metadata: { name: 'test-db', namespace: 'ns' },
      spec,
    } as unknown as Instance;

    render(
      <TestWrapper>
        <SectionEditModal
          sectionKey="advanced"
          sections={sections}
          instance={instance}
          provider={{ spec: {} } as Provider}
          namespace="ns"
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </TestWrapper>
    );
  };

  beforeEach(() => {
    mutate.mockClear();
    storageClasses.data = [
      { metadata: { name: 'standard' }, provisioner: 'rancher.io/local-path' },
    ];
  });

  afterEach(() => {
    storageClasses.data = undefined;
    vi.restoreAllMocks();
  });

  it.each([
    ['unset', {}],
    ['missing from the options', { storageClass: 'deleted-class' }],
  ])(
    'saves another field without touching a storage class that is %s',
    async (_case, storedStorageClass) => {
      renderModal({ interval: 30, ...storedStorageClass });

      fireEvent.change(screen.getByLabelText('Interval'), {
        target: { value: '60' },
      });
      const saveButton = screen.getByTestId('form-dialog-save');
      await waitFor(() => expect(saveButton).toBeEnabled());
      fireEvent.click(saveButton);

      await waitFor(() => expect(mutate).toHaveBeenCalled());
      expect(mutate.mock.calls[0][0].spec).toEqual({
        interval: 60,
        ...storedStorageClass,
      });
    }
  );

  it('shows a stored storage class missing from the options as unavailable', () => {
    const warn = vi.spyOn(console, 'warn');

    renderModal({ interval: 30, storageClass: 'deleted-class' });

    expect(
      screen.getByText(Messages.unavailableOption('deleted-class'))
    ).toBeInTheDocument();
    expect(
      screen.getByText(Messages.unavailableLockedValueHint)
    ).toBeInTheDocument();
    expect(warn).not.toHaveBeenCalledWith(
      expect.stringContaining('out-of-range')
    );
  });

  it('explains what an unset storage class means', () => {
    renderModal({ interval: 30 });

    expect(
      screen.getByText(ProvidersMessages.storageClassesUnsetValueHint)
    ).toBeInTheDocument();
  });
});

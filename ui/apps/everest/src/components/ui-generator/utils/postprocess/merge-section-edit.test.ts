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
  WIDGET_UI_TYPE,
  WidgetType,
} from 'components/ui-generator/ui-generator.types';
import { TOGGLEABLE_SWITCHES_KEY } from '../toggleable/toggleable';
import { preprocessSchema } from '../preprocess/preprocess-schema';
import { mergeSectionEdit } from './merge-section-edit';

const { sections } = preprocessSchema({
  replicaSet: {
    sections: {
      advanced: {
        components: {
          monitoring: {
            uiType: 'group',
            groupType: GroupType.Toggleable,
            components: {
              url: {
                uiType: FieldType.Text,
                path: 'spec.monitoring.url',
                fieldParams: { label: 'URL' },
              },
            },
          },
          replicas: {
            uiType: FieldType.Number,
            path: 'spec.replicas',
            fieldParams: { label: 'Replicas' },
          },
        },
      },
    },
  },
}).replicaSet;

const savedSpec = () => ({
  replicas: 3,
  monitoring: { url: 'http://pmm' },
  backup: { enabled: true },
});

const merge = (switchOn: boolean, spec = savedSpec()) =>
  mergeSectionEdit({
    spec,
    sections,
    sectionKey: 'advanced',
    formData: {
      [TOGGLEABLE_SWITCHES_KEY]: { 'advanced~monitoring': switchOn },
      spec: { replicas: 5, monitoring: { url: 'http://pmm-2' } },
    },
  });

describe('mergeSectionEdit', () => {
  it('applies the section values and keeps fields it does not own', () => {
    expect(merge(true)).toEqual({
      replicas: 5,
      monitoring: { url: 'http://pmm-2' },
      backup: { enabled: true },
    });
  });

  it('keeps an untouched quantity as stored on section edit', () => {
    const { sections: quantitySections } = preprocessSchema({
      replicaSet: {
        sections: {
          resources: {
            components: {
              cpu: {
                uiType: FieldType.Quantity,
                path: 'spec.resources.cpu',
                fieldParams: { label: 'CPU', unitLabel: 'cores' },
              },
              memory: {
                uiType: FieldType.Quantity,
                path: 'spec.resources.memory',
                fieldParams: { label: 'Memory', unit: 'Gi' },
              },
            },
          },
        },
      },
    }).replicaSet;

    const result = mergeSectionEdit({
      spec: {
        resources: { cpu: '500m', memory: '10240Mi' },
        backup: { enabled: true },
      },
      sections: quantitySections,
      sectionKey: 'resources',
      // Form numbers match the stored quantities — must not rewrite them.
      formData: { spec: { resources: { cpu: 0.5, memory: 10 } } },
    });

    expect(result).toEqual({
      resources: { cpu: '500m', memory: '10240Mi' },
      backup: { enabled: true },
    });
  });

  it('does not mutate the saved spec', () => {
    const spec = savedSpec();
    merge(false, spec);
    expect(spec).toEqual(savedSpec());
  });

  describe('API defaults left after a toggle is switched off', () => {
    const storageDefaults = [
      {
        path: 'spec.components.*.storage.type',
        value: 'Persistent',
      },
      {
        path: 'spec.components.*.service.type',
        value: 'ClusterIP',
      },
    ];
    const { sections: componentSections } = preprocessSchema({
      replicaSet: {
        sections: {
          resources: {
            components: {
              hiddenNodes: {
                uiType: 'group',
                groupType: GroupType.Toggleable,
                components: {
                  replicas: {
                    uiType: FieldType.Number,
                    path: 'spec.components.hidden.replicas',
                    fieldParams: { label: 'Replicas' },
                  },
                  disk: {
                    uiType: FieldType.Number,
                    path: 'spec.components.hidden.storage.size',
                    fieldParams: { label: 'Disk' },
                  },
                },
              },
            },
          },
        },
      },
    }).replicaSet;

    const switchOffComponent = (
      spec: Record<string, unknown>,
      allSections = componentSections
    ) =>
      mergeSectionEdit({
        spec,
        sections: allSections,
        sectionKey: 'resources',
        formData: {
          [TOGGLEABLE_SWITCHES_KEY]: {
            'resources~hiddenNodes': false,
          },
        },
        apiDefaults: storageDefaults,
      });

    it('removes the default and the component it otherwise keeps alive', () => {
      expect(
        switchOffComponent({
          components: {
            engine: {
              storage: { size: '20Gi', type: 'Persistent' },
            },
            hidden: {
              replicas: 2,
              storage: {
                size: '10Gi',
                type: 'Persistent',
              },
            },
          },
        })
      ).toEqual({
        components: {
          engine: {
            storage: { size: '20Gi', type: 'Persistent' },
          },
        },
      });
    });

    it('keeps a value that differs from the API default', () => {
      expect(
        switchOffComponent({
          components: {
            hidden: {
              replicas: 2,
              storage: {
                size: '10Gi',
                type: 'Ephemeral',
              },
            },
          },
        })
      ).toEqual({
        components: {
          hidden: {
            storage: {
              type: 'Ephemeral',
            },
          },
        },
      });
    });

    it('keeps the default next to a value the toggle does not own', () => {
      expect(
        switchOffComponent({
          components: {
            hidden: {
              replicas: 2,
              storage: {
                size: '10Gi',
                type: 'Persistent',
                storageClass: 'fast',
              },
            },
          },
        })
      ).toEqual({
        components: {
          hidden: {
            storage: { type: 'Persistent', storageClass: 'fast' },
          },
        },
      });
    });

    it('keeps a default another form field can edit', () => {
      const { sections } = preprocessSchema({
        replicaSet: {
          sections: {
            resources: {
              components: componentSections.resources.components,
            },
            advanced: {
              components: {
                storageType: {
                  uiType: FieldType.Select,
                  path: 'spec.components.hidden.storage.type',
                  fieldParams: {
                    label: 'Storage type',
                    options: [
                      { label: 'Persistent', value: 'Persistent' },
                      { label: 'Ephemeral', value: 'Ephemeral' },
                    ],
                  },
                },
              },
            },
          },
        },
      }).replicaSet;

      expect(
        switchOffComponent(
          {
            components: {
              hidden: {
                replicas: 2,
                storage: {
                  size: '10Gi',
                  type: 'Persistent',
                },
              },
            },
          },
          sections
        )
      ).toEqual({
        components: {
          hidden: {
            storage: {
              type: 'Persistent',
            },
          },
        },
      });
    });

    it('does not remove a default from another object', () => {
      expect(
        switchOffComponent({
          components: {
            hidden: {
              replicas: 2,
              service: { type: 'ClusterIP' },
              storage: {
                size: '10Gi',
                type: 'Persistent',
              },
            },
          },
        })
      ).toEqual({
        components: {
          hidden: {
            service: { type: 'ClusterIP' },
          },
        },
      });
    });
  });

  describe('widget values', () => {
    const widgetSections = {
      scheduling: {
        components: {
          affinity: {
            uiType: WIDGET_UI_TYPE,
            widgetType: WidgetType.Affinity,
            path: 'spec.affinity',
          },
        },
      },
    };
    const savedAffinity = {
      replicas: 3,
      affinity: { nodeAffinity: { a: 1 }, podAffinity: { b: 2 } },
    };
    const mergeWidget = (affinity: unknown) =>
      mergeSectionEdit({
        spec: savedAffinity,
        sections: widgetSections,
        sectionKey: 'scheduling',
        formData: { spec: { affinity } },
      });

    it('replaces the saved value instead of merging into it', () => {
      expect(mergeWidget({ podAffinity: { b: 3 } })).toEqual({
        replicas: 3,
        affinity: { podAffinity: { b: 3 } },
      });
    });

    it('deletes the saved value when the widget is cleared', () => {
      expect(mergeWidget({})).toEqual({ replicas: 3 });
    });
  });
  describe('cleared optional fields', () => {
    const textSections = {
      engine: {
        components: {
          configuration: {
            uiType: FieldType.Text,
            path: 'spec.engine.configuration',
            fieldParams: { label: 'Configuration' },
          },
        },
      },
    };

    it('deletes the saved value when an optional field is cleared', () => {
      const result = mergeSectionEdit({
        spec: { replicas: 3, engine: { configuration: 'max_connections=100' } },
        sections: textSections,
        sectionKey: 'engine',
        formData: { spec: { engine: { configuration: '' } } },
      });

      expect(result).toEqual({ replicas: 3 });
    });

    it('keeps a saved value the form did not submit', () => {
      const result = mergeSectionEdit({
        spec: { replicas: 3, engine: { configuration: 'max_connections=100' } },
        sections: textSections,
        sectionKey: 'engine',
        formData: { spec: {} },
      });

      expect(result).toEqual({
        replicas: 3,
        engine: { configuration: 'max_connections=100' },
      });
    });
  });
});

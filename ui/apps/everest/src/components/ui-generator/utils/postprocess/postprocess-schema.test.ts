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
import { postprocessSchemaData } from './postprocess-schema';
import { FieldType, TopologyUISchemas } from '../../ui-generator.types';
import { twoTopologySchema } from '../topology-scope/__mocks__/topology-schemas';

describe('postprocessSchemaData', () => {
  it.each([{ order: ['basic'] }, { order: [] }])(
    'postprocesses fields in sections omitted from sectionsOrder ($order)',
    ({ order }) => {
      const schema: TopologyUISchemas = {
        single: {
          sectionsOrder: order,
          sections: {
            basic: { components: {} },
            advanced: {
              components: {
                timeout: {
                  uiType: FieldType.Number,
                  path: 'spec.timeout',
                  fieldParams: { label: 'Timeout' },
                },
                memory: {
                  uiType: FieldType.Number,
                  path: 'spec.memory',
                  fieldParams: {
                    label: 'Memory',
                    badge: 'Gi',
                    badgeToApi: true,
                  },
                },
                logLevel: {
                  uiType: FieldType.Text,
                  path: ['spec.proxy.logLevel', 'spec.engine.logLevel'],
                  fieldParams: { label: 'Log level' },
                },
              },
            },
          },
        },
      };

      expect(
        postprocessSchemaData(
          { spec: { timeout: '30', memory: 2, proxy: { logLevel: 'info' } } },
          { schema, selectedTopology: 'single' }
        )
      ).toEqual({
        spec: {
          timeout: 30,
          memory: '2Gi',
          proxy: { logLevel: 'info' },
          engine: { logLevel: 'info' },
        },
      });
    }
  );

  it('removes empty values recursively and preserves meaningful falsy values', () => {
    const input = {
      provider: 'psmdb',
      dbName: 'my-db',
      resources: {
        nodes: undefined,
        cpu: '',
        memory: null,
        disk: 10,
      },
      monitoring: {
        enabled: false,
      },
      replicas: 0,
      tags: [],
    } as Record<string, unknown>;

    const result = postprocessSchemaData(input);

    expect(result).toEqual({
      provider: 'psmdb',
      dbName: 'my-db',
      resources: {
        disk: 10,
      },
      monitoring: {
        enabled: false,
      },
      replicas: 0,
      tags: [],
    });
  });

  it('maps single RHF field value into all target paths when component path is an array', () => {
    const schema: TopologyUISchemas = {
      single: {
        sections: {
          base: {
            components: {
              engineVersion: {
                uiType: FieldType.Text,
                path: ['spec.engine.version', 'spec.proxy.version'],
                fieldParams: {
                  label: 'Version',
                },
              },
            },
          },
        },
      },
    };

    const input = {
      spec: {
        engine: { version: '8.0.41' },
        notes: '',
      },
    } as Record<string, unknown>;

    const result = postprocessSchemaData(input, {
      schema,
      selectedTopology: 'single',
    });

    expect(result).toEqual({
      spec: {
        engine: { version: '8.0.41' },
        proxy: { version: '8.0.41' },
      },
    });
  });

  it('ignores malformed runtime mapping paths without throwing', () => {
    const input = {
      'g-engineVersion': '8.0.41',
    } as Record<string, unknown>;

    expect(() =>
      postprocessSchemaData(input, {
        multiPathMappings: [
          {
            sourceFieldId: 'g-engineVersion',
            targetPaths: ['spec.engine.version', null as unknown as string],
          },
        ],
      })
    ).not.toThrow();

    const result = postprocessSchemaData(input, {
      multiPathMappings: [
        {
          sourceFieldId: 'g-engineVersion',
          targetPaths: ['spec.engine.version', null as unknown as string],
        },
      ],
    });

    expect(result).toEqual({
      spec: {
        engine: { version: '8.0.41' },
      },
    });
  });

  it('appends badge suffix to field values when badgeToApi is true', () => {
    const schema: TopologyUISchemas = {
      ha: {
        sections: {
          resources: {
            components: {
              memory: {
                uiType: FieldType.Number,
                path: 'spec.resources.memory',
                fieldParams: {
                  label: 'Memory',
                  badge: 'Gi',
                  badgeToApi: true,
                },
              },
              disk: {
                uiType: FieldType.Number,
                path: 'spec.resources.disk',
                fieldParams: {
                  label: 'Disk',
                  badge: 'Gi',
                  badgeToApi: true,
                },
              },
              cpu: {
                uiType: FieldType.Number,
                path: 'spec.resources.cpu',
                fieldParams: {
                  label: 'CPU',
                },
              },
            },
          },
        },
      },
    };

    const input = {
      spec: {
        resources: { memory: '4', disk: '25', cpu: '1' },
      },
    } as Record<string, unknown>;

    const result = postprocessSchemaData(input, {
      schema,
      selectedTopology: 'ha',
    });

    expect(result).toEqual({
      spec: {
        resources: { memory: '4Gi', disk: '25Gi', cpu: 1 },
      },
    });
  });

  it('skips badge for empty values during postprocessing', () => {
    const schema: TopologyUISchemas = {
      single: {
        sections: {
          resources: {
            components: {
              memory: {
                uiType: FieldType.Number,
                path: 'spec.resources.memory',
                fieldParams: {
                  label: 'Memory',
                  badge: 'Gi',
                  badgeToApi: true,
                },
              },
            },
          },
        },
      },
    };

    const input = {
      spec: {
        resources: { memory: '' },
      },
    } as Record<string, unknown>;

    const result = postprocessSchemaData(input, {
      schema,
      selectedTopology: 'single',
    });

    // empty string → removed by removeEmptyFieldValues
    expect(result).toEqual({});
  });

  it('applies badges after multipath mapping', () => {
    const schema: TopologyUISchemas = {
      single: {
        sections: {
          resources: {
            components: {
              memory: {
                uiType: FieldType.Number,
                path: [
                  'spec.engine.resources.memory',
                  'spec.proxy.resources.memory',
                ],
                fieldParams: {
                  label: 'Memory',
                  badge: 'Gi',
                  badgeToApi: true,
                },
              },
            },
          },
        },
      },
    };

    const input = {
      spec: {
        engine: { resources: { memory: '2' } },
      },
    } as Record<string, unknown>;

    const result = postprocessSchemaData(input, {
      schema,
      selectedTopology: 'single',
    });

    expect(result).toEqual({
      spec: {
        engine: { resources: { memory: '2Gi' } },
        proxy: { resources: { memory: '2Gi' } },
      },
    });
  });

  it('drops values left over from a previously selected topology', () => {
    const input = {
      dbName: 'my-db',
      spec: {
        components: {
          standalone: { replicas: 1 },
          mixCoord: { replicas: 1 },
          proxy: { replicas: 2 },
          monitoring: { enabled: true },
        },
      },
    } as Record<string, unknown>;

    const result = postprocessSchemaData(input, {
      schema: twoTopologySchema,
      selectedTopology: 'standalone',
    });

    expect(result).toEqual({
      dbName: 'my-db',
      spec: {
        components: {
          standalone: { replicas: 1 },
          monitoring: { enabled: true },
        },
      },
    });
  });

  describe('quantity fields', () => {
    const quantitySchema: TopologyUISchemas = {
      ha: {
        sections: {
          resources: {
            components: {
              cpu: {
                uiType: FieldType.Quantity,
                path: 'spec.resources.cpu',
                fieldParams: { label: 'CPU', unitLabel: 'cores', step: 0.1 },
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
    };

    it('writes fractional CPU as a string, never a JSON float', () => {
      const result = postprocessSchemaData(
        { spec: { resources: { cpu: 0.5, memory: 10 } } },
        { schema: quantitySchema, selectedTopology: 'ha' }
      );

      expect(result).toEqual({
        spec: { resources: { cpu: '0.5', memory: '10Gi' } },
      });
      expect(
        typeof (result as { spec: { resources: { cpu: unknown } } }).spec
          .resources.cpu
      ).toBe('string');
    });

    it('keeps an untouched quantity as stored when originalData matches', () => {
      const result = postprocessSchemaData(
        { spec: { resources: { cpu: 0.5, memory: 10 } } },
        {
          schema: quantitySchema,
          selectedTopology: 'ha',
          originalData: {
            spec: { resources: { cpu: '500m', memory: '10240Mi' } },
          },
        }
      );

      expect(result).toEqual({
        spec: { resources: { cpu: '500m', memory: '10240Mi' } },
      });
    });

    it('converts a quantity at every path it writes, each against what is stored there', () => {
      const limitsAndRequests: TopologyUISchemas = {
        ha: {
          sections: {
            resources: {
              components: {
                memory: {
                  uiType: FieldType.Quantity,
                  path: [
                    'spec.resources.limits.memory',
                    'spec.resources.requests.memory',
                  ],
                  fieldParams: { label: 'Memory', unit: 'Gi' },
                },
              },
            },
          },
        },
      };

      const result = postprocessSchemaData(
        { spec: { resources: { limits: { memory: 10 } } } },
        {
          schema: limitsAndRequests,
          selectedTopology: 'ha',
          originalData: {
            spec: {
              resources: {
                limits: { memory: '10240Mi' },
                requests: { memory: '8Gi' },
              },
            },
          },
        }
      );

      expect(result).toEqual({
        spec: {
          resources: {
            limits: { memory: '10240Mi' },
            requests: { memory: '10Gi' },
          },
        },
      });
    });

    it('converts a quantity in a section `sectionsOrder` leaves out, since its values are sent too', () => {
      const result = postprocessSchemaData(
        { spec: { resources: { cpu: 0.5, memory: 10 } } },
        {
          schema: { ha: { ...quantitySchema.ha, sectionsOrder: [] } },
          selectedTopology: 'ha',
        }
      );

      expect(result).toEqual({
        spec: { resources: { cpu: '0.5', memory: '10Gi' } },
      });
    });

    it('rewrites a changed quantity in the field unit', () => {
      const result = postprocessSchemaData(
        { spec: { resources: { cpu: 1, memory: 12 } } },
        {
          schema: quantitySchema,
          selectedTopology: 'ha',
          originalData: {
            spec: { resources: { cpu: '500m', memory: '10240Mi' } },
          },
        }
      );

      expect(result).toEqual({
        spec: { resources: { cpu: '1', memory: '12Gi' } },
      });
    });

    it('leaves number + badgeToApi behavior unchanged', () => {
      const schema: TopologyUISchemas = {
        ha: {
          sections: {
            resources: {
              components: {
                disk: {
                  uiType: FieldType.Number,
                  path: 'spec.resources.disk',
                  fieldParams: {
                    label: 'Disk',
                    badge: 'Gi',
                    badgeToApi: true,
                  },
                },
                cpu: {
                  uiType: FieldType.Quantity,
                  path: 'spec.resources.cpu',
                  fieldParams: { label: 'CPU' },
                },
              },
            },
          },
        },
      };

      const result = postprocessSchemaData(
        { spec: { resources: { disk: 25, cpu: 0.5 } } },
        { schema, selectedTopology: 'ha' }
      );

      expect(result).toEqual({
        spec: { resources: { disk: '25Gi', cpu: '0.5' } },
      });
    });
  });
});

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
  FormMode,
  GroupType,
  type GroupModeOverrides,
  type TopologyUISchemas,
} from '../../ui-generator.types';
import { extractInstanceValues } from '../default-values/extract-instance-values';
import { deepMerge } from '../object-path';
import { mergeSectionEdit } from '../postprocess/merge-section-edit';
import { postprocessSchemaData } from '../postprocess/postprocess-schema';
import { preprocessSchema } from '../preprocess/preprocess-schema';
import { buildZodSchema } from '../schema-builder';

type GroupModeOverride = NonNullable<GroupModeOverrides[FormMode]>;

const TOPOLOGY = 'replicaSet';
const SECTION = 'advanced';

const savedSpec = () => ({
  replicas: 3,
  monitoring: { endpoint: 'http://pmm' },
});

const schemaWithMonitoringGroup = (
  mode: FormMode,
  groupModes: GroupModeOverride
): TopologyUISchemas =>
  preprocessSchema(
    {
      [TOPOLOGY]: {
        sections: {
          [SECTION]: {
            components: {
              monitoring: {
                uiType: 'group',
                groupType: GroupType.Bordered,
                modes: { [mode]: groupModes },
                components: {
                  endpoint: {
                    uiType: FieldType.Text,
                    path: 'spec.monitoring.endpoint',
                    fieldParams: { label: 'Endpoint' },
                    validation: { required: true },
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
    },
    undefined,
    mode
  );

describe('group-level modes keep the data of a hidden or disabled group', () => {
  it.each([
    ['hidden', { hidden: true }],
    ['disabled', { disabled: true }],
  ])(
    'carries the value of a %s group through a restore, validated and submitted',
    (_, groupModes) => {
      const schema = schemaWithMonitoringGroup(FormMode.Restore, groupModes);
      const values = extractInstanceValues(
        schema[TOPOLOGY].sections,
        { spec: savedSpec() },
        FormMode.Restore
      );

      const parsed = buildZodSchema(schema, TOPOLOGY, {
        formMode: FormMode.Restore,
      }).schema.safeParse(values);

      expect(parsed.success).toBe(true);
      expect(
        postprocessSchemaData(parsed.data, {
          schema,
          selectedTopology: TOPOLOGY,
        })
      ).toEqual({ spec: savedSpec() });
    }
  );

  it.each([
    ['hidden', { hidden: true }],
    ['disabled', { disabled: true }],
  ])(
    'keeps the saved value of a %s group when a section edit changes another field',
    (_, groupModes) => {
      const { sections } = schemaWithMonitoringGroup(FormMode.Edit, groupModes)[
        TOPOLOGY
      ];
      const formData = deepMerge(
        extractInstanceValues(sections, { spec: savedSpec() }, FormMode.Edit),
        { spec: { replicas: 5 } }
      );

      expect(
        mergeSectionEdit({
          spec: savedSpec(),
          formData,
          sections,
          sectionKey: SECTION,
          topology: TOPOLOGY,
        })
      ).toEqual({ ...savedSpec(), replicas: 5 });
    }
  );
});

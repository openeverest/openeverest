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

import { DbWizardFormFields } from 'consts';
import { MONITORING_DESTINATIONS_FIELD } from 'components/monitoring-destinations-picker';
import { TopologyUISchemas } from 'components/ui-generator/ui-generator.types';
import { generateFieldId } from 'components/ui-generator/utils/component-renderer/generate-field-id';
import {
  deepClone,
  getByPath,
  setByPath,
} from 'components/ui-generator/utils/object-path';
import { getComponentTargetPaths } from 'components/ui-generator/utils/preprocess/normalized-component';
import { walkLeafComponents } from 'components/ui-generator/utils/schema-walker';
import { collectToggleableMetas } from 'components/ui-generator/utils/toggleable/toggleable';
import { getWidgetTargetPaths } from 'components/ui-generator/utils/widget-targets';

type FormValues = Record<string, unknown>;

export interface EditedField {
  name: string;
  isSizing: boolean;
}

const BACKUP_FIELD = 'backup';
// The backup class is left out: the Backups step sets it by itself.
const BACKUP_EDIT_FIELDS = ['backup.schedules', 'backup.pitr'];

// The fields the wizard has in every topology.
const COMMON_FIELDS: string[] = [
  DbWizardFormFields.dbName,
  DbWizardFormFields.k8sNamespace,
  MONITORING_DESTINATIONS_FIELD,
];

// Capacity, as the CLI defines it: replicas are not part of it.
const SIZING_PATH =
  /^spec\.components\.[^.]+\.(resources(\..+)?|storage\.size)$/;

const collectTopologyFields = (
  uiSchema: TopologyUISchemas,
  topology: string
): EditedField[] => {
  const sections = uiSchema[topology]?.sections ?? {};
  const fields: EditedField[] = collectToggleableMetas(sections).map(
    ({ switchName }) => ({ name: switchName, isSizing: false })
  );

  Object.entries(sections).forEach(([sectionKey, section]) => {
    walkLeafComponents(
      section?.components ?? {},
      ({ component, generatedName }) => {
        fields.push({
          name: generateFieldId(component, generatedName),
          isSizing: getComponentTargetPaths(component).some((path) =>
            SIZING_PATH.test(path)
          ),
        });
        getWidgetTargetPaths(component).forEach((path) =>
          fields.push({ name: path, isSizing: SIZING_PATH.test(path) })
        );
      },
      sectionKey
    );
  });

  return fields;
};

const isObjectValue = (value: unknown): boolean =>
  typeof value === 'object' && value !== null;

// A field that was never rendered has no value where a rendered one is empty.
const toComparable = (value: unknown): string => {
  const isBlank =
    value === undefined ||
    value === null ||
    (typeof value === 'object' && Object.keys(value).length === 0);
  return isBlank ? '' : JSON.stringify(value);
};

interface CollectEditsInput {
  uiSchema: TopologyUISchemas;
  topology: string;
  values: FormValues;
  // The values the form was last filled with.
  filledValues: FormValues;
  isFieldDirty: (name: string) => boolean;
}

// The fields the user changed since the form was filled. A plain value is an
// edit only when its field is dirty: selects also pick an option by themselves,
// which marks nothing dirty. Lists and objects are compared instead, because
// adding or removing a row does not mark its list.
export const collectUserEdits = ({
  uiSchema,
  topology,
  values,
  filledValues,
  isFieldDirty,
}: CollectEditsInput): EditedField[] => {
  const isEdited = (name: string): boolean => {
    const current = getByPath(values, name);
    const filled = getByPath(filledValues, name);
    return isObjectValue(current) || isObjectValue(filled)
      ? toComparable(current) !== toComparable(filled)
      : isFieldDirty(name);
  };

  const edited = [
    ...collectTopologyFields(uiSchema, topology),
    ...COMMON_FIELDS.map((name) => ({ name, isSizing: false })),
  ].filter(({ name }) => isEdited(name));

  return BACKUP_EDIT_FIELDS.some(isEdited)
    ? [...edited, { name: BACKUP_FIELD, isSizing: false }]
    : edited;
};

// The edits `topology` has a field for; the others end with their topology.
export const keepEditsOfTopology = (
  edits: EditedField[],
  uiSchema: TopologyUISchemas,
  topology: string
): EditedField[] => {
  const names = new Set([
    ...collectTopologyFields(uiSchema, topology).map(({ name }) => name),
    ...COMMON_FIELDS,
    BACKUP_FIELD,
  ]);
  return edits.filter(({ name }) => names.has(name));
};

export const withFieldValues = (
  base: FormValues,
  fields: EditedField[],
  source: FormValues
): FormValues => {
  const result = deepClone(base);
  fields.forEach(({ name }) =>
    setByPath(result, name, getByPath(source, name))
  );
  return result;
};

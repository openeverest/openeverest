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
  type Component,
  type ComponentGroup,
  type RowRole,
  FieldType,
  ROW_ROLES,
} from '../../ui-generator.types';
import {
  IGNORED_ROW_FIELD_OPTIONS,
  IGNORED_ROW_FIELD_PARAMS,
  IGNORED_ROW_FIELD_RULES,
} from './rows-field.constants';
import { Messages } from './rows-field.messages';

const without = <T extends object>(options: T, ignored: string[]): T => {
  const copy = { ...options };
  ignored.forEach((option) => Reflect.deleteProperty(copy, option));
  return copy;
};

// A row field is the key or the value by the path it writes in the row; the
// name of the component is the author's.
export const getRowFieldRole = (
  field: Component | ComponentGroup
): RowRole | undefined =>
  'components' in field
    ? undefined
    : ROW_ROLES.find((role) => field.path === role);

export const getRowField = (
  row: ComponentGroup,
  role: RowRole
): Component | ComponentGroup | undefined =>
  Object.values(row.components).find(
    (field) => getRowFieldRole(field) === role
  );

// A row field as the form draws it: named `Key` or `Value` until the schema
// says otherwise, and without what a row can't act on yet.
type RowInput = Extract<
  Component,
  { uiType: FieldType.Text | FieldType.Select | FieldType.Number }
>;
const isRowInput = (field: Component | ComponentGroup): field is RowInput =>
  field.uiType === FieldType.Text ||
  field.uiType === FieldType.Number ||
  field.uiType === FieldType.Select;

const toRowField = <T extends RowInput>(field: T): T => {
  const role = getRowFieldRole(field);
  if (!role) return field;
  return {
    ...without(field, IGNORED_ROW_FIELD_OPTIONS),
    fieldParams: {
      ...(field.uiType !== FieldType.Select && { placeholder: Messages[role] }),
      ...without(field.fieldParams, IGNORED_ROW_FIELD_PARAMS),
    },
    ...(field.validation && {
      validation: without(field.validation, IGNORED_ROW_FIELD_RULES),
    }),
  };
};

const withRowFields = (
  row: ComponentGroup,
  toField: (field: RowInput) => RowInput
): ComponentGroup => ({
  ...row,
  components: Object.fromEntries(
    Object.entries(row.components).map(([name, field]) => [
      name,
      isRowInput(field) ? toField(field) : field,
    ])
  ),
});

// The row a schema declares, as the form draws it. Group `modes` on a map's
// template are dropped: the field is not drawn as a group, so hiding or
// locking it belongs on the map or list field itself.
export const prepareRow = (declaredRow: ComponentGroup): ComponentGroup =>
  withRowFields(without(declaredRow, ['modes']), toRowField);

// A row field's `disabled` or `readOnly` fixes what the form opened with, e.g.
// a saved key. A row the user adds has nothing to fix yet: what it holds is
// theirs to type, so its fields are editable and their rules apply.
const toAddedRowField = <T extends RowInput>(field: T): T => {
  if (
    !field.fieldParams.disabled &&
    !('readOnly' in field.fieldParams && field.fieldParams.readOnly)
  )
    return field;
  return {
    ...field,
    fieldParams: { ...field.fieldParams, disabled: false, readOnly: false },
  };
};

// The row as a row added since the form opened draws and validates it. Takes
// the prepared row (`getRow`), with the form mode's overrides applied.
export const toAddedRow = (row: ComponentGroup): ComponentGroup =>
  withRowFields(row, toAddedRowField);

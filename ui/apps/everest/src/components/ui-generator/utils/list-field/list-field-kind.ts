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
  type ComponentGroup,
  type ListItemTemplate,
  FieldType,
  GroupDirection,
} from '../../ui-generator.types';
import { toDisplayText } from '../rows-field/rows';
import type { RowsFieldKind } from '../rows-field/rows-field.types';
import {
  LIST_ROW_ROLES,
  isStringList,
  isNumberList,
  listToRows,
  toList,
} from './list-field';
import { Messages } from './list-field.messages';

const [ENTRY] = LIST_ROW_ROLES;

const listEntries = (value: unknown, numeric = false) => {
  const list = toList(value, numeric);
  return Array.isArray(list)
    ? list.map((entry) => ({
        value: typeof entry === 'number' ? entry : toDisplayText(entry),
      }))
    : [];
};

// A list declares one field, the entry itself. As a row it is that field
// alone, writing the entry in the row.
export const toListRow = (itemTemplate: ListItemTemplate): ComponentGroup => ({
  uiType: 'group',
  groupParams: { direction: GroupDirection.Row },
  components: {
    [ENTRY]: {
      ...itemTemplate,
      fieldParams: itemTemplate.fieldParams ?? {},
      path: ENTRY,
      // Static select membership is also a rule when the author supplied no validation.
      ...(itemTemplate.uiType === FieldType.Select && {
        validation: { required: false, ...itemTemplate.validation },
      }),
    },
  },
});

// What a list is, among the fields edited as rows: a row holds one value,
// which is the entry, and the list may hold it twice unless `unique` is set.
export const LIST_FIELD_KIND: RowsFieldKind = {
  uiType: FieldType.List,
  roles: LIST_ROW_ROLES,
  emptyRow: { [ENTRY]: '' },
  identity: ENTRY,
  isUnique: (validation) => !!validation?.unique,
  messages: {
    identityRequired: Messages.valueRequired,
    duplicate: Messages.duplicateValue,
  },
  toRows: listToRows,
  toEntries: listEntries,
  ignoredRules: [],
  // A row is an entry only once it holds a value, so none is ever missing.
  ignoredRowFieldRules: ['required'],
  isValidDefault: isStringList,
  valueShape: 'list of strings',
  supportedItemTemplate:
    'a text, number or static single-select field with no path or id',
};

const NUMBER_LIST_FIELD_KIND: RowsFieldKind = {
  ...LIST_FIELD_KIND,
  toEntries: (value) => listEntries(value, true),
  isValidDefault: isNumberList,
  valueShape: 'list of numbers',
};

export const getListFieldKind = (item?: ListItemTemplate): RowsFieldKind => {
  if (item?.uiType === FieldType.Number) return NUMBER_LIST_FIELD_KIND;
  if (item?.uiType !== FieldType.Select) return LIST_FIELD_KIND;
  return {
    ...LIST_FIELD_KIND,
    isValidDefault: (value) =>
      isStringList(value) &&
      value.every((entry) =>
        item.fieldParams.options.some((option) => option.value === entry)
      ),
    valueShape: 'list of declared option values',
  };
};

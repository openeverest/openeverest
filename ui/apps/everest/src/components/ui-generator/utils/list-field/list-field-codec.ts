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

import { FieldType, isListComponent } from '../../ui-generator.types';
import type { FieldCodecResolver } from '../field-codecs/field-codecs.types';
import { createRowsFieldCodec } from '../rows-field/rows-field-codec';
import { isNumberList, isStringList, toList } from './list-field';
import { getListFieldKind } from './list-field-kind';

// The form keeps a list as rows ({ value }); the API takes the list. No entry
// leaves no list, so a rule reads what is written.
export const getListFieldCodec: FieldCodecResolver = (component) => {
  if (!isListComponent(component)) return undefined;
  const kind = getListFieldKind(component.itemTemplate);
  const numeric = component.itemTemplate.uiType === FieldType.Number;
  const read = (rows: unknown) => toList(rows, numeric);
  const codec = createRowsFieldCodec(kind, { toApi: read, toCel: read });
  return {
    ...codec,
    toForm: (saved) =>
      saved === undefined ||
      (numeric ? isNumberList(saved) : isStringList(saved))
        ? codec.toForm(saved)
        : { _uneditableList: saved },
  };
};

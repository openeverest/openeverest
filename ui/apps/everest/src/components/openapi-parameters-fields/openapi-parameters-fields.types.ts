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

import { KeyValuePair } from '@openeverest/ui-lib';
import { OpenApiConstraints } from 'components/ui-generator/utils/openapi-constraints';

export enum OpenApiParameterKind {
  Text = 'text',
  StringMap = 'stringMap',
}

export interface OpenApiParameterField {
  name: string;
  kind: OpenApiParameterKind;
  required: boolean;
  description?: string;
  // What the schema asks of a text value beyond being set.
  constraints?: OpenApiConstraints;
}

export interface OpenApiParameterFields {
  fields: OpenApiParameterField[];
  // Top-level properties of a shape the form can't edit.
  skipped: string[];
}

export type OpenApiParameterFormValues = Record<
  string,
  string | KeyValuePair[]
>;

export interface OpenApiParametersFieldsProps {
  // Form path the values are kept at.
  name: string;
  parameterFields: OpenApiParameterFields;
}

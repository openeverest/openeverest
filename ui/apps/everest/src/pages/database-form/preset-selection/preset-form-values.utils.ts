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
  FormMode,
  TopologyUISchemas,
} from 'components/ui-generator/ui-generator.types';
import { getDefaultValues } from 'components/ui-generator/utils/default-values';
import { extractInstanceValues } from 'components/ui-generator/utils/default-values/extract-instance-values';
import { SelectablePreset } from './preset-selection.types';
import { getPresetBackupFormValues } from './preset-selection.utils';

// A preset spec as the wizard form holds it.
export const getPresetFormValues = (
  spec: SelectablePreset['spec'],
  uiSchema: TopologyUISchemas,
  topology: string
): Record<string, unknown> => ({
  // Build a complete, valid spec: extractInstanceValues in New mode reads the
  // preset value where present and falls back to the schema/type default
  // otherwise, so preset values win while fields the preset omits keep a valid
  // empty scaffold (e.g. monitoring off) instead of becoming undefined.
  ...getDefaultValues(uiSchema, topology),
  ...extractInstanceValues(
    uiSchema[topology]?.sections ?? {},
    { spec },
    FormMode.New
  ),
  // Backups and monitoring are not ui-generator sections, so they are mapped
  // onto the wizard's own form shape.
  backup: getPresetBackupFormValues(spec),
  monitoring: { destinations: spec?.monitoring?.destinations ?? [] },
  topology: { type: topology },
});

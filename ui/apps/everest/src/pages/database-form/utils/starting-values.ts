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

import { TopologyUISchemas } from 'components/ui-generator/ui-generator.types';
import { getDefaultValues } from 'components/ui-generator/utils/default-values';
import { dropOtherTopologyValues } from 'components/ui-generator/utils/topology-scope';
import {
  getPresetFormValues,
  SelectablePreset,
} from 'pages/database-form/preset-selection';

type PresetSpec = SelectablePreset['spec'];

// The API returns an unset storage size as "0". The user would create an
// instance with it, so it has to read as empty.
const withoutUnsetStorageSizes = (spec: PresetSpec): PresetSpec => ({
  ...spec,
  components:
    spec.components &&
    Object.fromEntries(
      Object.entries(spec.components).map(([name, component]) => {
        if (String(component.storage?.size) !== '0') return [name, component];
        return [
          name,
          { ...component, storage: { ...component.storage, size: undefined } },
        ];
      })
    ),
});

interface StartingValuesInput {
  uiSchema: TopologyUISchemas;
  // The wizard's defaults, built for its opening topology.
  defaultValues: Record<string, unknown>;
  topology: string;
  preset: SelectablePreset | null;
}

// What the form holds for a topology before the user changes anything: the
// default preset's values, or the uiSchema defaults when there is none.
export const getStartingValues = ({
  uiSchema,
  defaultValues,
  topology,
  preset,
}: StartingValuesInput): Record<string, unknown> => ({
  ...dropOtherTopologyValues(defaultValues, uiSchema, topology),
  ...(preset
    ? getPresetFormValues(
        withoutUnsetStorageSizes(preset.spec),
        uiSchema,
        topology
      )
    : getDefaultValues(uiSchema, topology)),
  topology: { type: topology },
});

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

import { useEffect, useMemo, useRef, useState } from 'react';
import {
  UseFormGetFieldState,
  UseFormGetValues,
  UseFormReset,
} from 'react-hook-form';
import { DbWizardFormFields } from 'consts';
import { TopologyUISchemas } from 'components/ui-generator/ui-generator.types';
import { switchTopologyValues } from 'components/ui-generator/utils/topology-scope';
import { DbWizardType } from '../database-form-schema';
import {
  DefaultPresetPrefill,
  findDefaultPresets,
  PresetStatus,
  SelectablePreset,
} from '../preset-selection';
import {
  collectUserEdits,
  keepEditsOfTopology,
  withFieldValues,
} from '../utils/form-edits';
import { getStartingValues } from '../utils/starting-values';

interface UseTopologyFormSyncArgs {
  uiSchema: TopologyUISchemas;
  defaultValues: Record<string, unknown>;
  // The values the form was last filled with (formState.defaultValues).
  filledValues: Record<string, unknown> | undefined;
  defaultTopology: string;
  selectedTopology: string | undefined;
  provider: string;
  presets: SelectablePreset[];
  pickedPresetStatus: PresetStatus;
  // The default preset of `defaultTopology`: a cleared card reverts to it.
  openingPreset: SelectablePreset | null;
  reset: UseFormReset<DbWizardType>;
  getValues: UseFormGetValues<DbWizardType>;
  getFieldState: UseFormGetFieldState<DbWizardType>;
}

interface LastRun {
  topology: string;
  // The user sized the instance and then switched topology: their sizing stays
  // and no default preset is applied until a card is picked and cleared.
  ownSizing: boolean;
  presetPicked: boolean;
}

// Fills the form for the selected topology while no card is picked: from the
// topology's default preset, once per topology and whenever it arrives, or else
// from the uiSchema defaults. The user's edits are laid over what it fills in
// and stay dirty, so the result does not depend on how fast the presets load.
export const useTopologyFormSync = ({
  uiSchema,
  defaultValues,
  filledValues,
  defaultTopology,
  selectedTopology,
  provider,
  presets,
  pickedPresetStatus,
  openingPreset,
  reset,
  getValues,
  getFieldState,
}: UseTopologyFormSyncArgs): DefaultPresetPrefill => {
  const lastRunRef = useRef<LastRun>();
  const [basePreset, setBasePreset] = useState<SelectablePreset | null>(null);

  const defaultPresets = useMemo(
    () => findDefaultPresets(presets, provider, selectedTopology ?? ''),
    [presets, provider, selectedTopology]
  );
  const defaultPreset = defaultPresets.length === 1 ? defaultPresets[0] : null;

  useEffect(() => {
    if (!selectedTopology) return;
    // A reset is seen here a render before the watched topology follows it, and
    // that render must not be taken for a switch back to the old topology.
    if (getValues(DbWizardFormFields.topology) !== selectedTopology) return;
    const last = lastRunRef.current;

    // A picked card owns the values and the topology; usePresetFormSync fills
    // them in and, once it is cleared, reverts to the opening values.
    if (pickedPresetStatus !== 'none') {
      lastRunRef.current = {
        topology: selectedTopology,
        ownSizing: false,
        presetPicked: true,
      };
      return;
    }
    if (last?.presetPicked) {
      lastRunRef.current = {
        topology: defaultTopology,
        ownSizing: false,
        presetPicked: false,
      };
      setBasePreset(openingPreset);
      return;
    }

    const topologyChanged =
      last !== undefined && last.topology !== selectedTopology;
    const values = getValues();
    const edits = collectUserEdits({
      uiSchema,
      topology: last?.topology ?? selectedTopology,
      values,
      filledValues: filledValues ?? {},
      isFieldDirty: (name) => getFieldState(name as keyof DbWizardType).isDirty,
    });
    const ownSizing =
      last?.ownSizing ||
      (topologyChanged && edits.some(({ isSizing }) => isSizing));
    lastRunRef.current = {
      topology: selectedTopology,
      ownSizing,
      presetPicked: false,
    };

    const nextBasePreset = ownSizing ? null : defaultPreset;
    const presetArrived = basePreset === null && nextBasePreset !== null;
    if (!topologyChanged && !presetArrived) return;

    const startingValues = getStartingValues({
      uiSchema,
      defaultValues,
      topology: selectedTopology,
      preset: nextBasePreset,
    });
    // Values of a default preset end with it. Without one, a shared field keeps
    // what it holds when the topology changes.
    const isPresetReplaced =
      !ownSizing && (basePreset !== null || nextBasePreset !== null);
    const unedited = isPresetReplaced
      ? {
          ...startingValues,
          provider: values.provider,
          dbName: values.dbName,
          k8sNamespace: values.k8sNamespace,
        }
      : switchTopologyValues(values, uiSchema, selectedTopology);
    const keptEdits = keepEditsOfTopology(edits, uiSchema, selectedTopology);

    // Two resets, so that exactly the edits are dirty: first what the form is
    // filled with, then the same with the edits on top.
    reset(
      {
        ...withFieldValues(unedited, keptEdits, {
          ...startingValues,
          dbName: filledValues?.dbName,
          k8sNamespace: filledValues?.k8sNamespace,
        }),
        topology: filledValues?.topology ?? { type: defaultTopology },
      } as DbWizardType,
      { keepIsSubmitted: true }
    );
    reset(withFieldValues(unedited, keptEdits, values) as DbWizardType, {
      keepDefaultValues: true,
      keepIsSubmitted: true,
    });
    setBasePreset(nextBasePreset);
  }, [
    uiSchema,
    defaultValues,
    filledValues,
    defaultTopology,
    selectedTopology,
    defaultPreset,
    pickedPresetStatus,
    openingPreset,
    basePreset,
    reset,
    getValues,
    getFieldState,
  ]);

  const isPicked = pickedPresetStatus !== 'none';
  return useMemo(
    () => ({
      basePreset: isPicked ? openingPreset : basePreset,
      clashingDefaultPresets:
        !isPicked && !basePreset && defaultPresets.length > 1
          ? defaultPresets
          : [],
    }),
    [isPicked, openingPreset, basePreset, defaultPresets]
  );
};

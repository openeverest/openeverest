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

import { useEffect, useMemo } from 'react';
import {
  UseFormGetFieldState,
  UseFormGetValues,
  UseFormReset,
  UseFormSetValue,
} from 'react-hook-form';
import { DbWizardFormFields } from 'consts';
import {
  FormMode,
  TopologyUISchemas,
} from 'components/ui-generator/ui-generator.types';
import {
  DefaultPresetPrefill,
  DroppedPresetNotice,
  findDefaultPreset,
  PresetStatus,
  SelectablePreset,
  usePresetFormSync,
} from '../preset-selection';
import { DbWizardType } from '../database-form-schema';
import { getStartingValues } from '../utils/starting-values';
import { useTopologyFormSync } from './use-topology-form-sync';

interface PresetSource {
  presets: SelectablePreset[];
  selectedPreset: SelectablePreset | null;
  presetId: string;
  status: PresetStatus;
}

interface UseDatabaseFormSyncArgs {
  mode: FormMode;
  uiSchema: TopologyUISchemas;
  defaultValues: Record<string, unknown>;
  // The values the form was last filled with (formState.defaultValues).
  filledValues: Record<string, unknown> | undefined;
  defaultTopology: string;
  selectedTopology: string | undefined;
  defaultNamespace: string | undefined;
  namespace: string;
  provider: string;
  preset: PresetSource;
  reset: UseFormReset<DbWizardType>;
  getValues: UseFormGetValues<DbWizardType>;
  getFieldState: UseFormGetFieldState<DbWizardType>;
  setValue: UseFormSetValue<DbWizardType>;
}

// Single owner of programmatic form writes for the create/edit wizard. Each
// "source" is a self-contained sync with its own precedence; today that is
// the default namespace, preset population and the topology's starting values. New
// sources (e.g. plugins) compose here, so the form never has competing writes
// scattered across components with ad-hoc ordering guards.
//
// Call it after the page's useWatch calls: useWatch ignores a value written
// before its subscription is in place, which is what a write from a step's
// mount effect is.
export const useDatabaseFormSync = ({
  mode,
  uiSchema,
  defaultValues,
  filledValues,
  defaultTopology,
  selectedTopology,
  defaultNamespace,
  namespace,
  provider,
  preset,
  reset,
  getValues,
  getFieldState,
  setValue,
}: UseDatabaseFormSyncArgs): DroppedPresetNotice & DefaultPresetPrefill => {
  // Source 0 — default namespace: a new instance starts in the first
  // namespace. Only an empty value is filled, so a namespace the user chose is
  // never replaced when the list changes.
  useEffect(() => {
    if (mode !== FormMode.New || !defaultNamespace) return;
    if (getValues(DbWizardFormFields.k8sNamespace)) return;

    setValue(DbWizardFormFields.k8sNamespace, defaultNamespace, {
      shouldValidate: true,
    });
  }, [mode, defaultNamespace, getValues, setValue]);

  // What the form opens with, and goes back to when a card is cleared.
  const openingPreset = useMemo(
    () => findDefaultPreset(preset.presets, provider, defaultTopology),
    [preset.presets, provider, defaultTopology]
  );
  const openingValues = useMemo(
    () =>
      openingPreset
        ? getStartingValues({
            uiSchema,
            defaultValues,
            topology: defaultTopology,
            preset: openingPreset,
          })
        : defaultValues,
    [uiSchema, defaultValues, defaultTopology, openingPreset]
  );

  // Source 1 — preset: populates the form from the selected preset and reverts
  // on clear, or when the pick stops being available. Owns topology while a preset is selected.
  const droppedPresetNotice = usePresetFormSync({
    mode,
    uiSchema,
    defaultValues: openingValues,
    defaultTopology,
    selectedPreset: preset.selectedPreset,
    presetId: preset.presetId,
    status: preset.status,
    namespace,
    reset,
    getValues,
  });

  // Source 2 — topology: fills the form for the selected topology from its
  // default preset or the uiSchema defaults, keeping the user's edits.
  // Registered after the preset source so it runs before the page's
  // revalidation effect.
  const defaultPresetPrefill = useTopologyFormSync({
    uiSchema,
    defaultValues,
    filledValues,
    defaultTopology,
    selectedTopology,
    provider,
    presets: preset.presets,
    pickedPresetStatus: preset.status,
    openingPreset,
    reset,
    getValues,
    getFieldState,
  });

  return useMemo(
    () => ({ ...droppedPresetNotice, ...defaultPresetPrefill }),
    [droppedPresetNotice, defaultPresetPrefill]
  );
};

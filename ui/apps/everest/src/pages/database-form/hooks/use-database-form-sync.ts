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

import { useEffect, useRef } from 'react';
import {
  UseFormGetValues,
  UseFormReset,
  UseFormSetValue,
} from 'react-hook-form';
import { DbWizardFormFields } from 'consts';
import {
  FormMode,
  TopologyUISchemas,
} from 'components/ui-generator/ui-generator.types';
import { switchTopologyValues } from 'components/ui-generator/utils/topology-scope';
import {
  DroppedPresetNotice,
  PresetStatus,
  SelectablePreset,
  usePresetFormSync,
} from '../preset-selection';
import { DbWizardType } from '../database-form-schema';

interface PresetSource {
  selectedPreset: SelectablePreset | null;
  presetId: string;
  status: PresetStatus;
}

interface UseDatabaseFormSyncArgs {
  mode: FormMode;
  uiSchema: TopologyUISchemas;
  defaultValues: Record<string, unknown>;
  defaultTopology: string;
  selectedTopology: string | undefined;
  defaultNamespace: string | undefined;
  authorizedNamespaces: string[];
  namespaceReviewLoading: boolean;
  namespace: string;
  preset: PresetSource;
  reset: UseFormReset<DbWizardType>;
  getValues: UseFormGetValues<DbWizardType>;
  setValue: UseFormSetValue<DbWizardType>;
}

// Single owner of programmatic form writes for the create/edit wizard. Each
// "source" is a self-contained sync with its own precedence; today that is
// the default namespace, preset population and topology-default merge. New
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
  defaultTopology,
  selectedTopology,
  defaultNamespace,
  authorizedNamespaces,
  namespaceReviewLoading,
  namespace,
  preset,
  reset,
  getValues,
  setValue,
}: UseDatabaseFormSyncArgs): DroppedPresetNotice => {
  // Source 0 — default namespace: keep an authorized choice, but replace a
  // value that an updated review no longer allows.
  useEffect(() => {
    if (mode !== FormMode.New || namespaceReviewLoading) return;
    const currentNamespace = getValues(DbWizardFormFields.k8sNamespace);
    if (
      currentNamespace &&
      authorizedNamespaces.includes(String(currentNamespace))
    ) {
      return;
    }
    const nextNamespace = defaultNamespace ?? '';
    if (currentNamespace === nextNamespace) return;

    setValue(DbWizardFormFields.k8sNamespace, nextNamespace, {
      shouldValidate: true,
    });
  }, [
    mode,
    defaultNamespace,
    authorizedNamespaces,
    namespaceReviewLoading,
    getValues,
    setValue,
  ]);

  // Source 1 — preset: populates the form from the selected preset and reverts
  // on clear, or when the pick stops being available. Owns topology while a preset is selected.
  const droppedPresetNotice = usePresetFormSync({
    mode,
    uiSchema,
    defaultValues,
    defaultTopology,
    selectedPreset: preset.selectedPreset,
    presetId: preset.presetId,
    status: preset.status,
    namespace,
    reset,
    getValues,
  });

  // Source 2 — topology defaults: on a manual topology switch (no preset),
  // drop the previous topology's values, then merge the new topology's
  // defaults over what remains. Registered after the preset source so it runs
  // before the page's revalidation effect.
  const prevTopologyTypeRef = useRef<string | undefined>(undefined);
  useEffect(() => {
    const topologyType = selectedTopology;
    if (!topologyType || !uiSchema) return;
    if (prevTopologyTypeRef.current === undefined) {
      prevTopologyTypeRef.current = topologyType;
      return;
    }
    if (topologyType === prevTopologyTypeRef.current) return;
    prevTopologyTypeRef.current = topologyType;

    // Preset owns topology while selected; its own sync handles population.
    if (preset.status !== 'none') return;

    const merged = switchTopologyValues(
      getValues() as Record<string, unknown>,
      uiSchema,
      topologyType
    );
    reset(merged as DbWizardType, { keepDirty: true, keepIsSubmitted: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedTopology, uiSchema]);

  return droppedPresetNotice;
};

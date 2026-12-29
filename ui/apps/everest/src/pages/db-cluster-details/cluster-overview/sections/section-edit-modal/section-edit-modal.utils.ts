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

import type { Section } from 'components/ui-generator/ui-generator.types';
import type { StorageClass } from 'shared-types/kubernetes.types';
import type { Instance } from 'shared-types/api.types';
import {
  applyFieldOverrides,
  FieldOverrides,
} from 'components/ui-generator/utils/field-overrides';
import { getByPath } from 'components/ui-generator/utils/object-path/object-path';
import { getComponentTargetPaths } from 'components/ui-generator/utils/preprocess/normalized-component';
import { walkLeafComponents } from 'components/ui-generator/utils/schema-walker';

const STORAGE_SIZE_PATH = 'spec.components.engine.storage.size';
const STORAGE_CLASS_PATH = 'spec.components.engine.storage.storageClass';

// TODO should be moved to ui-schema of provider with "tooltip" property or can be a part of hardcoded module of openeverest errors, needs discussions
const DISABLED_DISK_TOOLTIP =
  "You can't change the disk size as the selected storage class doesn't support volume expansion.";

/**
 * Enriches sections with runtime field overrides based on the cluster's storage classes.
 * Currently checks whether the instance's storage class supports volume expansion
 * and disables the storage size field with a tooltip if it does not.
 */
export const applyRuntimeOverrides = (
  sections: Record<string, Section>,
  instance: Instance,
  storageClasses: StorageClass[] = []
): Record<string, Section> =>
  applyFieldOverrides(
    sections,
    buildStorageSizeOverrides(instance, storageClasses)
  );

const buildStorageSizeOverrides = (
  instance: Instance,
  storageClasses: StorageClass[]
): FieldOverrides => {
  const instanceData = instance as unknown as Record<string, unknown>;
  const storageClass = getByPath(instanceData, STORAGE_CLASS_PATH);

  if (!storageClass || typeof storageClass !== 'string') {
    return {};
  }

  const storageClassInfo = storageClasses.find(
    (sc) => sc.metadata?.name === storageClass
  );

  if (!storageClassInfo || storageClassInfo.allowVolumeExpansion !== false) {
    return {};
  }

  return {
    [STORAGE_SIZE_PATH]: {
      disabled: true,
      tooltip: DISABLED_DISK_TOOLTIP,
    },
  };
};

export const hasEditableField = (
  section: Section | undefined,
  paths: string[]
): boolean => {
  let isFound = false;
  walkLeafComponents(section?.components ?? {}, ({ component }) => {
    isFound ||=
      !component.fieldParams?.disabled &&
      getComponentTargetPaths(component).some((path) => paths.includes(path));
  });
  return isFound;
};

const isSameOrInside = (path: string, parent: string) =>
  path === parent || path.startsWith(`${parent}.`);

// A path may stand for a part of what a field writes, or for an object that
// holds the values of several fields.
export const getFieldLabels = (
  section: Section | undefined,
  paths: string[]
): string[] => {
  const labels = new Set<string>();
  walkLeafComponents(section?.components ?? {}, ({ component }) => {
    const label = component.fieldParams?.label;
    const isAffected = getComponentTargetPaths(component).some((target) =>
      paths.some(
        (path) => isSameOrInside(path, target) || isSameOrInside(target, path)
      )
    );
    if (label && isAffected) {
      labels.add(label);
    }
  });
  return [...labels];
};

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

import { z } from 'zod';
import {
  type Component,
  FieldType,
  type Section,
} from 'components/ui-generator/ui-generator.types';
import type { StorageClass } from 'shared-types/kubernetes.types';
import type { Instance } from 'shared-types/api.types';
import {
  applyFieldOverrides,
  FieldOverrides,
} from 'components/ui-generator/utils/field-overrides';
import {
  deepClone,
  getByPath,
  setByPath,
} from 'components/ui-generator/utils/object-path/object-path';
import {
  getComponentSourcePath,
  getComponentTargetPaths,
} from 'components/ui-generator/utils/preprocess/normalized-component';
import { readQuantity } from 'components/ui-generator/utils/quantity/quantity';
import { walkLeafComponents } from 'components/ui-generator/utils/schema-walker';
import { isKubernetesMemoryUnit } from 'utils/k8ResourceParser';
import {
  getProvisionedSizes,
  isBelowRequested,
} from 'utils/provisioned-storage';
import { Messages } from './section-edit-modal.messages';
import type { PendingResize } from './section-edit-modal.types';

const ENGINE = {
  componentName: 'engine',
  path: 'spec.components.engine.storage.size',
};

/**
 * Enriches sections with runtime field overrides based on the cluster's storage classes.
 * Currently checks whether a component's storage class supports volume expansion
 * and disables its storage size field with a tooltip if it does not. The field stays
 * editable while the instance asks for more than its volumes have, so that the user
 * can go back to the size they do have.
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
  const resizedPaths = getPendingResizes(instance).map(({ path }) => path);
  // The engine always has volumes. Another component may have none yet, such as
  // one with no replicas, and then its size can still be anything.
  return Object.fromEntries(
    [ENGINE, ...getProvisionedSizes(instance)]
      .filter(
        ({ componentName, path }) =>
          !resizedPaths.includes(path) &&
          !canExpandVolumes(instance, componentName, storageClasses)
      )
      .map(({ path }) => [
        path,
        { disabled: true, tooltip: Messages.volumeExpansionUnsupported },
      ])
  );
};

// Kubernetes expands volumes only when the storage class says so explicitly.
// A storage class that isn't known is left to the server to check.
export const canExpandVolumes = (
  { spec }: Instance,
  componentName: string,
  storageClasses: StorageClass[] = []
): boolean => {
  const name = spec.components?.[componentName]?.storage?.storageClass;
  const storageClass = storageClasses.find(
    ({ metadata }) => name && metadata?.name === name
  );
  return !storageClass || storageClass.allowVolumeExpansion === true;
};

export const getPendingResizes = (instance: Instance): PendingResize[] =>
  getProvisionedSizes(instance).flatMap((provisioned) => {
    const requested = getByPath(instance, provisioned.path);
    return typeof requested === 'string' &&
      isBelowRequested(provisioned.size, requested)
      ? [{ ...provisioned, requested }]
      : [];
  });

/**
 * On a storage class that can't expand volumes the size field is editable only to go
 * back to the size they have. The size already requested is accepted as well, so that
 * the other fields can be saved without touching this one.
 */
export const withStorageSizeCheck = (
  schema: z.ZodTypeAny,
  section: Section | undefined,
  instance: Instance,
  storageClasses: StorageClass[] | undefined,
  toInstance: (formData: Record<string, unknown>) => Instance
): z.ZodTypeAny => {
  const checks = getPendingResizes(instance).flatMap((resize) => {
    const fieldName = getFieldName(section, resize.path);
    return fieldName &&
      !canExpandVolumes(instance, resize.componentName, storageClasses)
      ? [
          {
            ...resize,
            fieldName,
            accepted: [resize.size, resize.requested].map((size) =>
              readQuantity(size)
            ),
          },
        ]
      : [];
  });
  if (checks.length === 0) {
    return schema;
  }
  return schema.superRefine((formData, ctx) => {
    const edited = toInstance(formData);
    checks.forEach(({ path, fieldName, accepted, size: currentSize }) => {
      const size = readQuantity(getByPath(edited, path));
      if (size !== undefined && !accepted.includes(size)) {
        ctx.addIssue({
          code: z.ZodIssueCode.custom,
          path: fieldName.split('.'),
          message: Messages.onlyCurrentSize(currentSize),
        });
      }
    });
  });
};

const getFieldName = (
  section: Section | undefined,
  path: string
): string | undefined => {
  let name: string | undefined;
  walkLeafComponents(section?.components ?? {}, ({ component }) => {
    if (getComponentTargetPaths(component).includes(path)) {
      name ??= getComponentSourcePath(component);
    }
  });
  return name;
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

// Reads a stored size the way the field holds it.
const readFieldSize = (
  component: Component,
  size: string
): number | undefined => {
  if (component.uiType === FieldType.Quantity) {
    return readQuantity(size, component.fieldParams.unit);
  }
  const { badge, badgeToApi } = component.fieldParams ?? {};
  return badgeToApi && badge && isKubernetesMemoryUnit(badge)
    ? readQuantity(size, badge)
    : undefined;
};

/**
 * A provider's "the disk can't shrink" rule compares with `original`. The volumes
 * are what can't shrink, so a size they never reached doesn't count. A volume may
 * also be larger than requested, which must not turn the saved size into an error.
 */
export const withProvisionedOriginals = (
  original: Record<string, unknown>,
  instance: Instance,
  sections: Record<string, Section>
): Record<string, unknown> => {
  const sizes = new Map(
    getProvisionedSizes(instance).map(({ path, size }) => [path, size])
  );
  const result = deepClone(original);
  Object.values(sections).forEach((section) =>
    walkLeafComponents(section?.components ?? {}, ({ component }) =>
      getComponentTargetPaths(component).forEach((path) => {
        const size = sizes.get(path);
        const provisioned = size && readFieldSize(component, size);
        if (typeof provisioned !== 'number') {
          return;
        }
        const requested = getByPath(original, path);
        setByPath(
          result,
          path,
          typeof requested === 'number'
            ? Math.min(requested, provisioned)
            : provisioned
        );
      })
    )
  );
  return result;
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

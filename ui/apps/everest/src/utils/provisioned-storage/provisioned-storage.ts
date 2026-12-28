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
  type Section,
} from 'components/ui-generator/ui-generator.types';
import {
  deepClone,
  deleteByPath,
  getByPath,
  isEmptyFieldValue,
  isPlainObject,
  setByPath,
} from 'components/ui-generator/utils/object-path';
import { getComponentTargetPaths } from 'components/ui-generator/utils/preprocess/normalized-component';
import {
  formatQuantity,
  readQuantity,
  writeQuantity,
} from 'components/ui-generator/utils/quantity/quantity';
import { walkLeafComponents } from 'components/ui-generator/utils/schema-walker';
import { resolveValidationForMode } from 'components/ui-generator/utils/validation/resolve-validation-for-mode';
import type { Instance } from 'shared-types/api.types';

export interface ProvisionedSize {
  componentName: string;
  path: string;
  size: string;
}

const STORAGE_SIZE_PATH = /^spec\.components\.[^.]+\.storage\.size$/;
const BYTES = /^[0-9.]+$/;

// A size in plain bytes would read as an amount in the field's own unit.
const normalizeSize = (size: unknown): string | undefined => {
  const amount = readQuantity(size, 'Gi');
  if (amount === undefined) {
    return undefined;
  }
  return typeof size === 'string' && !BYTES.test(size.trim())
    ? size.trim()
    : writeQuantity(amount, 'Gi');
};

// The sizes the volumes have, for the components that keep their data on one
// and whose provider reports it.
export const getProvisionedSizes = ({
  spec,
  status,
}: Pick<Instance, 'spec' | 'status'>): ProvisionedSize[] =>
  (status?.components ?? []).flatMap(({ name, storage }) => {
    const component = spec?.components?.[name];
    const size = normalizeSize(storage?.size);
    return component && component.storage?.type !== 'Ephemeral' && size
      ? [
          {
            componentName: name,
            path: `spec.components.${name}.storage.size`,
            size,
          },
        ]
      : [];
  });

// A resize to `requested` is under way or can't be done.
export const isBelowRequested = (size: string, requested: unknown): boolean => {
  const current = readQuantity(size);
  const wanted = readQuantity(requested);
  return current !== undefined && wanted !== undefined && current < wanted;
};

const getRequiredPaths = (sections: Record<string, Section>): Set<string> => {
  const paths = new Set<string>();
  Object.values(sections).forEach((section) =>
    walkLeafComponents(section?.components ?? {}, ({ component }) => {
      if (
        resolveValidationForMode(component.validation, FormMode.Edit)?.required
      ) {
        getComponentTargetPaths(component).forEach((path) => paths.add(path));
      }
    })
  );
  return paths;
};

const isSizeUnset = (instance: Instance, { path }: ProvisionedSize): boolean =>
  isEmptyFieldValue(getByPath(instance, path));

const hasStorage = (
  { spec }: Instance,
  { componentName }: ProvisionedSize
): boolean => isPlainObject(spec.components?.[componentName]?.storage);

// The sizes an instance stored before they were required doesn't have, though
// its storage needs them: the provider applies no change without them.
export const getUnsizedStorages = (instance: Instance): ProvisionedSize[] =>
  getProvisionedSizes(instance).filter(
    (size) => isSizeUnset(instance, size) && hasStorage(instance, size)
  );

// The same, and the sizes the form needs. Any other empty size means something
// to the provider, such as "the same as the engine", so it is left alone.
export const getMissingSizes = (
  instance: Instance,
  sections: Record<string, Section>
): ProvisionedSize[] => {
  const requiredPaths = getRequiredPaths(sections);
  return getProvisionedSizes(instance).filter(
    (size) =>
      isSizeUnset(instance, size) &&
      (requiredPaths.has(size.path) || hasStorage(instance, size))
  );
};

export const formatSize = (size: string): string =>
  formatQuantity(size, 'Gi') ?? size;

export const formatSizes = (sizes: ProvisionedSize[]): string =>
  sizes
    .map(({ componentName, size }) => {
      const amount = formatSize(size);
      return sizes.length > 1 ? `${componentName} ${amount}` : amount;
    })
    .join(', ');

export const withSizes = (
  instance: Instance,
  sizes: ProvisionedSize[]
): Instance => {
  const result = deepClone(instance);
  sizes.forEach(({ path, size }) => setByPath(result, path, size));
  return result;
};

export const withoutSizes = (
  instance: Instance,
  sizes: ProvisionedSize[]
): Instance => {
  const result = deepClone(instance);
  sizes.forEach(({ path }) => deleteByPath(result, path));
  return result;
};

// What a "the disk can't shrink" rule compares with when neither the instance nor
// its provider tells the size. The rule can't read a missing one, and as the field is
// required, its author has no reason to expect that. Any size is then accepted.
export const withUnknownSizesAsZero = (
  original: Record<string, unknown>,
  sections: Record<string, Section>
): Record<string, unknown> => {
  const result = deepClone(original);
  getRequiredPaths(sections).forEach((path) => {
    if (
      STORAGE_SIZE_PATH.test(path) &&
      isEmptyFieldValue(getByPath(original, path))
    ) {
      setByPath(result, path, 0);
    }
  });
  return result;
};

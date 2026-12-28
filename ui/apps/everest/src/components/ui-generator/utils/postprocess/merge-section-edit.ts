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

import { isSameJsonDocument } from 'utils/json-document';
import { type Section, isWidgetComponent } from '../../ui-generator.types';
import { postprocessSchemaData } from './postprocess-schema';
import {
  deepClone,
  deepMerge,
  deleteByPathAndEmptyParents,
  getByPath,
  isSameOrNestedPath,
  isPlainObject,
  setByPath,
} from '../object-path';
import { getInactiveToggleablePaths } from '../toggleable/toggleable';
import { collectAllSchemaPaths, walkLeafComponents } from '../schema-walker';
import { getComponentSourcePath } from '../preprocess/normalized-component';
import { getWidgetTargetPaths } from '../widget-targets';
import { getWholeValuePaths } from '../field-codecs';

const collectWidgetPaths = (section: Section | undefined): string[] => {
  const paths: string[] = [];
  if (!section?.components) return paths;
  walkLeafComponents(section.components, ({ component }) => {
    const path = isWidgetComponent(component)
      ? getComponentSourcePath(component)
      : undefined;
    if (path) paths.push(path);
    paths.push(...getWidgetTargetPaths(component));
  });
  return paths;
};

export interface ApiDefault {
  // A `*` segment matches one object key in a concrete form target.
  path: string;
  value: unknown;
}

export interface MergeSectionEditParams {
  spec: Record<string, unknown>;
  formData: Record<string, unknown>;
  // Preprocessed sections the form was built from.
  sections: Record<string, Section>;
  sectionKey: string;
  // Defaults added by the API, supplied by the form's host rather than guessed
  // by UI Generator from API shape-specific component names.
  apiDefaults?: ApiDefault[];
}

const pathMatches = (pattern: string, path: string): boolean => {
  const patternParts = pattern.split('.');
  const pathParts = path.split('.');
  return (
    patternParts.length === pathParts.length &&
    patternParts.every(
      (part, index) => part === '*' || part === pathParts[index]
    )
  );
};

const parentPathOf = (path: string): string =>
  path.split('.').slice(0, -1).join('.');

const removeDefaultOnlySiblings = (
  root: Record<string, unknown>,
  deletedPaths: string[],
  schemaPaths: Set<string>,
  apiDefaults: ApiDefault[]
) => {
  if (apiDefaults.length === 0 || deletedPaths.length === 0) return;

  const deleted = new Set(deletedPaths);
  const pathsEditedByOtherFields = [...schemaPaths].filter(
    (path) => !deleted.has(path)
  );
  const parentPaths = new Set(deletedPaths.map(parentPathOf).filter(Boolean));

  parentPaths.forEach((parentPath) => {
    const parent = getByPath(root, parentPath);
    if (!isPlainObject(parent)) return;

    Object.keys(parent).forEach((key) => {
      const candidatePath = `${parentPath}.${key}`;
      const candidateValue = getByPath(root, candidatePath);
      const matchesDefault = apiDefaults.some(
        ({ path, value }) =>
          pathMatches(path, candidatePath) &&
          isSameJsonDocument(candidateValue, value)
      );
      const isEditedByAnotherField = pathsEditedByOtherFields.some((path) =>
        isSameOrNestedPath(candidatePath, path)
      );

      if (matchesDefault && !isEditedByAnotherField) {
        deleteByPathAndEmptyParents(root, candidatePath);
      }
    });
  });
};

// Applies one section's form values to a saved spec for a full update. The
// merge keeps saved values, so a switched-off group's paths are deleted
// explicitly. API defaults next to a just-deleted path are then removed only
// when no other form field edits them, so an object made empty is removed too.
// A widget or a field that owns its value whole, like a map, is replaced, so a
// removed entry doesn't survive the merge.
export const mergeSectionEdit = ({
  spec,
  formData,
  sections,
  sectionKey,
  apiDefaults = [],
}: MergeSectionEditParams): Record<string, unknown> => {
  // The key only names the one entry: how a field converts depends on the
  // sections the form was built from, not on whether the instance names its
  // topology, which is optional.
  const processed = postprocessSchemaData(formData, {
    schema: { [sectionKey]: { sections } },
    selectedTopology: sectionKey,
    // Align with form paths (`spec.*`): keep stored quantities untouched.
    originalData: { spec },
  });
  const updates = processed.spec;
  const root: Record<string, unknown> = {
    spec: isPlainObject(updates)
      ? deepMerge(deepClone(spec), updates)
      : deepClone(spec),
  };

  const inactivePaths = getInactiveToggleablePaths(
    { [sectionKey]: sections[sectionKey] },
    formData
  );
  inactivePaths.forEach((path) => deleteByPathAndEmptyParents(root, path));

  removeDefaultOnlySiblings(
    root,
    inactivePaths,
    collectAllSchemaPaths(sections),
    apiDefaults
  );

  [
    ...collectWidgetPaths(sections[sectionKey]),
    ...getWholeValuePaths(sections[sectionKey]?.components ?? {}),
  ].forEach((path) => {
    const value = getByPath(processed, path);
    if (value === undefined) {
      deleteByPathAndEmptyParents(root, path);
    } else {
      setByPath(root, path, value);
    }
  });

  return isPlainObject(root.spec) ? root.spec : {};
};

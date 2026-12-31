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
// Postprocessing strips a cleared field, so the merge would keep its saved
// value. Only submitted fields count: one the form never had keeps what is stored.
const collectClearedFieldPaths = (
  section: Section | undefined,
  formData: Record<string, unknown>,
  processed: Record<string, unknown>
): string[] => {
  const paths: string[] = [];
  if (!section?.components) return paths;
  walkLeafComponents(section.components, ({ component }) => {
    if (isWidgetComponent(component)) return;
    const path = getComponentSourcePath(component);
    if (
      path &&
      getByPath(formData, path) !== undefined &&
      getByPath(processed, path) === undefined
    ) {
      paths.push(path);
    }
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

// An object is removed only when API defaults are all it holds: next to any other
// value the API would add them back.
const removeDefaultOnlyParents = (
  root: Record<string, unknown>,
  deletedPaths: string[],
  schemaPaths: Set<string>,
  apiDefaults: ApiDefault[]
) => {
  const deleted = new Set(deletedPaths);
  const pathsOfOtherFields = [...schemaPaths].filter(
    (path) => !deleted.has(path)
  );
  const isUneditedDefault = (path: string, value: unknown) =>
    apiDefaults.some(
      (apiDefault) =>
        pathMatches(apiDefault.path, path) &&
        isSameJsonDocument(value, apiDefault.value)
    ) && !pathsOfOtherFields.some((other) => isSameOrNestedPath(path, other));

  new Set(deletedPaths.map(parentPathOf)).forEach((parentPath) => {
    const parent = getByPath(root, parentPath);
    if (!isPlainObject(parent)) return;

    const siblings = Object.entries(parent).map(([key, value]) => ({
      path: `${parentPath}.${key}`,
      value,
    }));
    if (siblings.every(({ path, value }) => isUneditedDefault(path, value))) {
      siblings.forEach(({ path }) => deleteByPathAndEmptyParents(root, path));
    }
  });
};

// Applies one section's form values to a saved spec for a full update. The
// merge keeps saved values, so a switched-off group's paths are deleted
// explicitly. An object they leave with nothing but API defaults that no other
// form field edits is removed too.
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

  removeDefaultOnlyParents(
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

  collectClearedFieldPaths(sections[sectionKey], formData, processed).forEach(
    (path) => {
      deleteByPathAndEmptyParents(root, path);
    }
  );

  return isPlainObject(root.spec) ? root.spec : {};
};

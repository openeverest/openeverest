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

import { type Section, isWidgetComponent } from '../../ui-generator.types';
import { postprocessSchemaData } from './postprocess-schema';
import {
  deepClone,
  deepMerge,
  deleteByPathAndEmptyParents,
  getByPath,
  isPlainObject,
  setByPath,
} from '../object-path';
import { getInactiveToggleablePaths } from '../toggleable/toggleable';
import { walkLeafComponents } from '../schema-walker';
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

export interface MergeSectionEditParams {
  spec: Record<string, unknown>;
  formData: Record<string, unknown>;
  // Preprocessed sections of the instance's topology.
  sections: Record<string, Section>;
  sectionKey: string;
  topology?: string;
}

// Applies one section's form values to a saved spec for a full update. The
// merge keeps saved values, so a switched-off group's paths are deleted
// explicitly (with parents left empty), and the value of a widget or of a field
// that owns it whole, like a map, is replaced, so a removed entry doesn't
// survive the merge.
export const mergeSectionEdit = ({
  spec,
  formData,
  sections,
  sectionKey,
  topology,
}: MergeSectionEditParams): Record<string, unknown> => {
  const processed = postprocessSchemaData(
    formData,
    topology
      ? {
          schema: { [topology]: { sections } },
          selectedTopology: topology,
          // Align with form paths (`spec.*`): keep stored quantities untouched.
          originalData: { spec },
        }
      : undefined
  );
  const updates = processed.spec;
  const root: Record<string, unknown> = {
    spec: isPlainObject(updates)
      ? deepMerge(deepClone(spec), updates)
      : deepClone(spec),
  };

  getInactiveToggleablePaths(
    { [sectionKey]: sections[sectionKey] },
    formData
  ).forEach((path) => deleteByPathAndEmptyParents(root, path));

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

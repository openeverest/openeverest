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

import type { Section } from '../../ui-generator.types';
import { generateFieldId } from './generate-field-id';
import { getComponentTargetPaths } from '../preprocess/normalized-component';
import {
  formatPath,
  getPathPrefixes,
  parsePath,
  toFormId,
} from 'components/ui-generator/utils/object-path';
import { walkLeafComponents } from '../schema-walker';

export interface SectionFieldRegistry {
  fieldToStep: Record<string, string>;
  targetToField: Record<string, string>;
}

export const buildSectionFieldRegistry = (
  sections: { [key: string]: Section },
  sectionsOrder: string[] | undefined
): SectionFieldRegistry => {
  const fieldToStep: Record<string, string> = {};
  const targetToField: Record<string, string> = {};

  const orderedKeys = sectionsOrder || Object.keys(sections);
  orderedKeys.forEach((sectionKey) => {
    const section = sections[sectionKey];
    if (!section?.components) return;

    walkLeafComponents(section.components, ({ component, generatedName }) => {
      const targetPaths = getComponentTargetPaths(component);
      const registeredField = generateFieldId(component, generatedName);

      if (targetPaths.length > 0) {
        targetPaths.forEach((path) => {
          if (!path || typeof path !== 'string') return;

          targetToField[path] = registeredField;
          targetToField[registeredField] = registeredField;

          fieldToStep[path] = sectionKey;
          const formId = toFormId(path);
          targetToField[formId] = registeredField;
          fieldToStep[formId] = sectionKey;

          const canonical = formatPath(parsePath(path));
          if (canonical !== path) fieldToStep[canonical] = sectionKey;

          getPathPrefixes(path).forEach((prefix) => {
            if (!(prefix in fieldToStep)) fieldToStep[prefix] = sectionKey;
          });

          formId.split('.').forEach((_, index, parts) => {
            if (index === 0) return;
            const prefix = parts.slice(0, index).join('.');
            if (!(prefix in fieldToStep)) fieldToStep[prefix] = sectionKey;
          });
        });
        fieldToStep[registeredField] = sectionKey;
      }
    });
  });

  return { fieldToStep, targetToField };
};

export const buildSectionTargetFieldMap = (
  sections: { [key: string]: Section },
  sectionsOrder: string[] | undefined
) => buildSectionFieldRegistry(sections, sectionsOrder).targetToField;

export const buildSectionFieldMap = (
  sections: { [key: string]: Section },
  sectionsOrder: string[] | undefined
) => buildSectionFieldRegistry(sections, sectionsOrder).fieldToStep;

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

import type {
  Component,
  ComponentGroup,
  Section,
  ToggleableMeta,
} from 'components/ui-generator/ui-generator.types';
import {
  getByPath,
  isPlainObject,
  isSameOrNestedPath,
} from 'components/ui-generator/utils/object-path';
import { getComponentTargetPaths } from 'components/ui-generator/utils/preprocess/normalized-component';
import { walkLeafComponents } from 'components/ui-generator/utils/schema-walker';
import {
  getToggleableMeta,
  isToggleableOn,
} from 'components/ui-generator/utils/toggleable/toggleable';
import { getWidgetTargetPaths } from 'components/ui-generator/utils/widget-targets';
import type { Instance, Provider } from 'shared-types/api.types';
import { getInstanceTopology } from 'utils/default-topology';
import { parseInvalidRequestError } from 'utils/invalid-request-error';
import type {
  BlockedToggle,
  RemainingSetting,
  SectionEditValidationIssue,
} from './section-edit-validation-alert.types';

interface SwitchedOffGroup {
  label?: string;
  meta: ToggleableMeta;
}

interface SectionEditValidationContext {
  error: unknown;
  instance: Instance;
  submittedSpec: unknown;
  formData: Record<string, unknown>;
  sections: Record<string, Section>;
  sectionKey: string;
  provider: Provider;
}

const getComponentName = (path: string): string | undefined =>
  path.match(/^spec\.components\.([^.]+)/)?.[1];

const collectSwitchedOffGroups = (
  components: Record<string, Component | ComponentGroup>,
  formData: Record<string, unknown>
): SwitchedOffGroup[] =>
  Object.values(components).flatMap((item) => {
    if (!('components' in item)) return [];
    const meta = getToggleableMeta(item);
    return meta && !isToggleableOn(formData, meta.switchName)
      ? [{ label: item.label, meta }]
      : collectSwitchedOffGroups(item.components, formData);
  });

const collectLeafPaths = (value: unknown, path: string): string[] =>
  isPlainObject(value) && Object.keys(value).length > 0
    ? Object.entries(value).flatMap(([key, child]) =>
        collectLeafPaths(child, `${path}.${key}`)
      )
    : [path];

const collectFormFields = (sections: Record<string, Section>) =>
  Object.entries(sections).flatMap(([sectionKey, section]) => {
    const fields: { paths: string[]; label: string; section: string }[] = [];
    walkLeafComponents(
      section.components ?? {},
      ({ component, key, groupLabel }) => {
        fields.push({
          paths: [
            ...getComponentTargetPaths(component),
            ...getWidgetTargetPaths(component),
          ],
          label: component.fieldParams?.label ?? groupLabel ?? key,
          section: section.label ?? sectionKey,
        });
      }
    );
    return fields;
  });

const getRemainingSettings = (
  componentPath: string,
  value: unknown,
  sections: Record<string, Section>
): RemainingSetting[] => {
  const formFields = collectFormFields(sections);
  const settings = new Map<string, RemainingSetting>();

  collectLeafPaths(value, componentPath).forEach((leafPath) => {
    const field = formFields.find(({ paths }) =>
      paths.some((path) => isSameOrNestedPath(path, leafPath))
    );
    if (field) {
      const { label, section } = field;
      settings.set(`${section}.${label}`, {
        path: leafPath,
        field: { label, section },
      });
      return;
    }
    const [setting] = leafPath.slice(componentPath.length + 1).split('.');
    const path = `${componentPath}.${setting}`;
    settings.set(path, { path });
  });

  return [...settings.values()];
};

// A toggle is to blame only when the API refuses to lose a value the toggle has
// just removed. Any other refusal, such as one on the whole component or on
// `spec`, is not about the switch. A component the topology requires can't be
// removed at all, so there is no advice to give on it either.
export const getSectionEditValidationIssue = ({
  error,
  instance,
  submittedSpec,
  formData,
  sections,
  sectionKey,
  provider,
}: SectionEditValidationContext): SectionEditValidationIssue | undefined => {
  const invalidRequest = parseInvalidRequestError(error);
  if (!invalidRequest) return undefined;

  const original = { spec: instance.spec };
  const submitted = { spec: submittedSpec };
  const refusedRemovals = invalidRequest.fields.filter(
    (path) =>
      getByPath(original, path) !== undefined &&
      getByPath(submitted, path) === undefined
  );
  const topology = getInstanceTopology(instance, provider);
  const topologyComponents = topology
    ? provider.spec?.topologies?.[topology]?.components
    : undefined;

  const blockedToggles = collectSwitchedOffGroups(
    sections[sectionKey]?.components ?? {},
    formData
  ).flatMap(({ label, meta }): BlockedToggle[] => {
    const refusedPaths = meta.childPaths.filter((childPath) =>
      refusedRemovals.some((path) => isSameOrNestedPath(path, childPath))
    );
    return [...new Set(refusedPaths.map(getComponentName))].flatMap(
      (component) => {
        if (!component || !topologyComponents?.[component]?.optional) return [];
        const componentPath = `spec.components.${component}`;
        const value = getByPath(submitted, componentPath);
        return value === undefined
          ? []
          : [
              {
                label: label ?? component,
                component,
                remaining: getRemainingSettings(componentPath, value, sections),
              },
            ];
      }
    );
  });

  return { message: invalidRequest.message, blockedToggles };
};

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

import { isAxiosError } from 'axios';
import {
  isWidgetComponent,
  type Component,
  type ComponentGroup,
  type Section,
  type ToggleableMeta,
} from 'components/ui-generator/ui-generator.types';
import {
  getByPath,
  isPlainObject,
  isSameOrNestedPath,
} from 'components/ui-generator/utils/object-path';
import { getComponentTargetPaths } from 'components/ui-generator/utils/preprocess/normalized-component';
import {
  getToggleableMeta,
  isToggleableOn,
} from 'components/ui-generator/utils/toggleable/toggleable';
import { getWidgetTargetPaths } from 'components/ui-generator/utils/widget-targets';
import { apiErrorCauseSchema } from 'utils/authorization-schemas/authorization-schemas';
import { normalizeApiErrorPath } from 'utils/api-error-path';

interface ToggleableGroup {
  label?: string;
  meta: ToggleableMeta;
}

interface FieldReference {
  path: string;
  label?: string;
  sectionKey: string;
  sectionLabel: string;
}

export interface SectionEditValidationField {
  label: string;
  path: string;
  sectionKey?: string;
  sectionLabel?: string;
}

export interface BlockedToggle {
  component: string;
  groupLabel?: string;
  fields: SectionEditValidationField[];
}

export type SectionEditValidationIssue =
  | {
      kind: 'toggle';
      blocked: BlockedToggle[];
    }
  | {
      kind: 'generic';
      message?: string;
    };

interface SectionEditValidationContext {
  error: unknown;
  originalSpec: unknown;
  submittedSpec: unknown;
  formData: Record<string, unknown>;
  sections: Record<string, Section>;
  sectionKey: string;
}

const componentOf = (path: string): string | undefined =>
  normalizeApiErrorPath(path).match(/^spec\.components\.([^.]+)(?:\.|$)/)?.[1];

const humanizePathKey = (value: string): string => {
  const words = value
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[._-]+/g, ' ');
  return `${words.charAt(0).toUpperCase()}${words.slice(1)}`;
};

const collectInactiveToggleableGroups = (
  components: Record<string, Component | ComponentGroup>,
  formData: Record<string, unknown>
): ToggleableGroup[] =>
  Object.values(components).flatMap((item) => {
    if (!('components' in item)) return [];

    const meta = getToggleableMeta(item);
    const ownGroup =
      meta && !isToggleableOn(formData, meta.switchName)
        ? [{ label: item.label, meta }]
        : [];
    return [
      ...ownGroup,
      ...collectInactiveToggleableGroups(item.components, formData),
    ];
  });

const collectFieldReferences = (
  sections: Record<string, Section>
): FieldReference[] => {
  const references: FieldReference[] = [];

  const visit = (
    components: Record<string, Component | ComponentGroup>,
    sectionKey: string,
    sectionLabel: string,
    groupLabel?: string
  ) => {
    Object.entries(components).forEach(([key, item]) => {
      if ('components' in item) {
        visit(
          item.components,
          sectionKey,
          sectionLabel,
          item.label ?? groupLabel
        );
        return;
      }
      if (
        item.uiType === 'hidden' ||
        (!isWidgetComponent(item) &&
          (item.fieldParams?.disabled === true ||
            ('readOnly' in item.fieldParams &&
              item.fieldParams.readOnly === true)))
      ) {
        return;
      }

      const label = !isWidgetComponent(item)
        ? (item.fieldParams?.label ?? groupLabel)
        : groupLabel;
      [...getComponentTargetPaths(item), ...getWidgetTargetPaths(item)].forEach(
        (path) => {
          references.push({
            path,
            label: label ?? humanizePathKey(key),
            sectionKey,
            sectionLabel,
          });
        }
      );
    });
  };

  Object.entries(sections).forEach(([sectionKey, section]) => {
    visit(
      section.components,
      sectionKey,
      section.label ?? humanizePathKey(sectionKey)
    );
  });

  return references;
};

const collectLeafPaths = (value: unknown, path: string): string[] => {
  if (!isPlainObject(value)) return [path];
  const entries = Object.entries(value);
  if (entries.length === 0) return [path];
  return entries.flatMap(([key, child]) =>
    collectLeafPaths(child, `${path}.${key}`)
  );
};

const describeRemainingFields = (
  component: string,
  value: Record<string, unknown>,
  fieldReferences: FieldReference[]
): SectionEditValidationField[] => {
  const componentPath = `spec.components.${component}`;
  const fields = new Map<string, SectionEditValidationField>();

  collectLeafPaths(value, componentPath).forEach((leafPath) => {
    const reference = fieldReferences
      .filter(({ path }) => isSameOrNestedPath(path, leafPath))
      .sort((left, right) => right.path.length - left.path.length)[0];

    if (reference) {
      const fallbackLabel =
        leafPath.split('.').filter(Boolean).slice(-1)[0] ?? leafPath;
      fields.set(reference.path, {
        label: reference.label ?? humanizePathKey(fallbackLabel),
        path: reference.path,
        sectionKey: reference.sectionKey,
        sectionLabel: reference.sectionLabel,
      });
      return;
    }

    const relative = leafPath.split('.').slice(componentPath.split('.').length);
    const path = [...componentPath.split('.'), relative[0] ?? ''].join('.');
    fields.set(path, {
      label: humanizePathKey(relative[0] ?? component),
      path,
    });
  });

  return [...fields.values()];
};

const parseInvalidRequest = (error: unknown) => {
  if (
    !isAxiosError<unknown>(error) ||
    (error.response?.status ?? error.status) !== 422
  ) {
    return undefined;
  }

  const data = error.response?.data;
  if (!isPlainObject(data)) {
    return { message: undefined, causes: [] };
  }

  const causes = (Array.isArray(data.causes) ? data.causes : []).flatMap(
    (cause) => {
      const parsed = apiErrorCauseSchema.safeParse(cause);
      return parsed.success ? [parsed.data] : [];
    }
  );

  return {
    message: typeof data.message === 'string' ? data.message : undefined,
    causes,
  };
};

export const getSectionEditValidationIssue = ({
  error,
  originalSpec,
  submittedSpec,
  formData,
  sections,
  sectionKey,
}: SectionEditValidationContext): SectionEditValidationIssue | undefined => {
  const invalidRequest = parseInvalidRequest(error);
  if (!invalidRequest) return undefined;
  if (!isPlainObject(originalSpec) || !isPlainObject(submittedSpec)) {
    return { kind: 'generic', message: invalidRequest.message };
  }

  const original = { spec: originalSpec };
  const submitted = { spec: submittedSpec };
  const causePaths = invalidRequest.causes.flatMap(({ field }) =>
    typeof field === 'string' ? [normalizeApiErrorPath(field)] : []
  );
  const references = collectFieldReferences(sections);
  const blocked = new Map<string, BlockedToggle>();

  collectInactiveToggleableGroups(
    sections[sectionKey]?.components ?? {},
    formData
  ).forEach((group) => {
    group.meta.childPaths.forEach((path) => {
      const component = componentOf(path);
      if (
        !component ||
        getByPath(original, path) === undefined ||
        getByPath(submitted, path) !== undefined
      ) {
        return;
      }

      const normalizedPath = normalizeApiErrorPath(path);
      if (
        !causePaths.some((causePath) =>
          isSameOrNestedPath(causePath, normalizedPath)
        )
      ) {
        return;
      }

      const submittedComponent = getByPath(
        submitted,
        `spec.components.${component}`
      );
      if (!isPlainObject(submittedComponent)) return;

      const fields = describeRemainingFields(
        component,
        submittedComponent,
        references
      );
      if (fields.length === 0) return;

      blocked.set(component, {
        component,
        groupLabel: group.label,
        fields,
      });
    });
  });

  if (blocked.size > 0) {
    return { kind: 'toggle', blocked: [...blocked.values()] };
  }

  return { kind: 'generic', message: invalidRequest.message };
};

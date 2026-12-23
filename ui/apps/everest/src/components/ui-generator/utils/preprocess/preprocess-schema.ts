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
  Component,
  ComponentGroup,
  FieldType,
  FormMode,
  GroupType,
  SelectFieldParams,
  TopologyUISchemas,
  isRowsComponent,
} from '../../ui-generator.types';
import { Provider } from 'shared-types/api.types';
import { resolveSelectOptions } from '../../ui-component/utils/select-component-handler';
import { getValueByPath } from '../../ui-component/utils/get-value-by-path';
import { withNormalizedPathMeta } from './normalized-component';
import { applyModeOverrides } from './apply-mode-overrides';
import { providerRegistry } from '../../api-providers';
import {
  ToggleableResolution,
  ToggleableScope,
  createToggleableScope,
  resolveToggleable,
} from '../toggleable/toggleable';
import { findUnguardedCelReferences } from '../toggleable/find-unguarded-cel-references';
import { withWidgetTargets } from '../widget-targets';
import { widgetTargetResolvers } from '../../widget-target-resolvers';
import { parsePath } from '../object-path/object-path';
import {
  type IgnoredRowsField,
  lintRowsFields,
  resolveRowsFields,
  withRow,
} from '../rows-field';
import { stripEngineKeys } from './strip-engine-keys';

const describeIgnoredRowsField = ({
  kind,
  reason,
  overlappingPath,
}: IgnoredRowsField): string => {
  switch (reason) {
    case 'overlap':
      return `overlaps the path "${overlappingPath}" of another field, while a ${kind.uiType} must own its value alone`;
    case 'missing-path':
      return 'has no API path to write, while a rows field needs exactly one';
    case 'multi-path':
      return 'has several paths, while an edit reads only the first one';
    default:
      return `has an itemTemplate this version does not support (only ${kind.supportedItemTemplate})`;
  }
};

const describeDegrade = (
  resolution: ToggleableResolution
): string | undefined => {
  switch (resolution.degradeReason) {
    case 'unsafe-key':
      return 'has a section or group key outside [A-Za-z0-9_-], so it cannot name a switch';
    case 'no-fields':
      return 'has no fields with a `path`, so there is nothing to switch off';
    case 'nested':
      return 'is nested inside another toggleable group';
    case 'overlap':
      return `shares the path "${resolution.overlappingPath}" with a field outside it`;
    default:
      return undefined;
  }
};

const findMalformedPath = (
  item: Component | ComponentGroup
): { path: string; error: string } | undefined => {
  const paths: string[] = [];

  if ('path' in item) {
    if (typeof item.path === 'string') {
      paths.push(item.path);
    } else if (Array.isArray(item.path)) {
      paths.push(...item.path);
    }
  }

  if ('_widgetTargets' in item) {
    item._widgetTargets?.forEach((target) => paths.push(target.path));
  }

  for (const path of paths) {
    if (!path) continue;
    try {
      parsePath(path);
    } catch (error) {
      return {
        path,
        error: error instanceof Error ? error.message : String(error),
      };
    }
  }

  return undefined;
};

// The option named by `optionsPathConfig.defaultValuePath` (e.g. the Provider's
// `spec.defaultVersion`). Undefined when the path is unset, resolves to nothing,
// or names a value outside the options — the caller then falls back to the first option.
const resolveProviderDefault = (
  fieldParams: Extract<SelectFieldParams, { optionsPath: string }>,
  options: { label: string; value: string }[],
  providerObject: Provider,
  keyPath: string[]
): string | undefined => {
  const { defaultValuePath } = fieldParams.optionsPathConfig;
  if (!defaultValuePath) {
    return undefined;
  }

  const resolved = getValueByPath(providerObject, defaultValuePath);
  if (resolved === undefined || resolved === null || resolved === '') {
    return undefined;
  }

  const value = String(resolved);
  if (options.some((option) => option.value === value)) {
    return value;
  }

  if (import.meta.env.DEV) {
    // eslint-disable-next-line no-console
    console.warn(
      `[UISchema] "${keyPath.join('.')}" names default "${value}" via "${defaultValuePath}", which is not one of its options; pre-selecting the first option instead.`
    );
  }
  return undefined;
};

const preprocessComponent = (
  item: Component | ComponentGroup,
  keyPath: string[],
  scope: ToggleableScope,
  providerObject?: Provider,
  formMode?: FormMode
): Component | ComponentGroup => {
  if (
    (item.uiType === 'group' || item.uiType === 'hidden') &&
    'components' in item
  ) {
    const resolution = resolveToggleable(item, keyPath, scope);
    const warning = describeDegrade(resolution);
    if (warning && import.meta.env.DEV) {
      // eslint-disable-next-line no-console
      console.warn(
        `[UISchema] Toggleable group "${keyPath.join('.')}" ${warning}; rendering it as bordered.`
      );
    }
    return {
      ...item,
      ...(resolution.degradeReason && { groupType: GroupType.Bordered }),
      _toggleable: resolution.meta,
      components: preprocessComponents(
        item.components,
        keyPath,
        resolution.childScope,
        providerObject,
        formMode
      ),
    };
  }

  const component = item as Component;
  const malformedPath = findMalformedPath(component);
  if (malformedPath) {
    if (import.meta.env.DEV) {
      // eslint-disable-next-line no-console
      console.warn(
        `[UISchema] Field "${keyPath.join('.')}" has invalid path "${malformedPath.path}": ${malformedPath.error}; it is not rendered.`
      );
    }
    return {
      uiType: FieldType.Hidden,
      id: keyPath.join('.'),
      fieldParams: {},
    };
  }

  // Dev-time validation: warn if a dataSource references an unregistered provider.
  // TODO: Extract into a dedicated dev-time validation pass
  if (
    import.meta.env.DEV &&
    component.dataSource?.provider &&
    !providerRegistry.has(component.dataSource.provider)
  ) {
    const available = providerRegistry.getAvailableKeys().join(', ');
    // eslint-disable-next-line no-console
    console.warn(
      `[UISchema] Unknown API provider "${component.dataSource.provider}". ` +
        `Available providers: ${available}`
    );
  }
  const normalizedComponent = withNormalizedPathMeta(component);

  // Prepare the row a map's or a list's item template declares once here.
  if (isRowsComponent(normalizedComponent)) {
    return withRow(normalizedComponent);
  }

  if (
    !!providerObject &&
    normalizedComponent.uiType === FieldType.Select &&
    'optionsPath' in normalizedComponent.fieldParams &&
    normalizedComponent.fieldParams.optionsPath
  ) {
    const options = resolveSelectOptions(
      normalizedComponent.fieldParams,
      providerObject
    );

    if (options.length === 0) {
      return normalizedComponent;
    }

    // Build params without the optionsPath fields (replaced by resolved static options)
    const rawFieldParams = normalizedComponent.fieldParams as Extract<
      SelectFieldParams,
      { optionsPath: string }
    >;
    const baseParams = (
      Object.keys(rawFieldParams) as (keyof typeof rawFieldParams)[]
    )
      .filter((k) => k !== 'optionsPath' && k !== 'optionsPathConfig')
      .reduce<Partial<SelectFieldParams>>(
        (acc, k) => ({ ...acc, [k]: rawFieldParams[k] }),
        {}
      ) as SelectFieldParams;

    // Precedence: the schema's own defaultValue, then the Provider's declared
    // default, then the first option. The Provider default applies to create only:
    // edit shows the instance's value, and restore/import follow the source.
    const providerDefault =
      formMode === FormMode.New
        ? resolveProviderDefault(
            rawFieldParams,
            options,
            providerObject,
            keyPath
          )
        : undefined;
    const defaultValue =
      baseParams.defaultValue !== undefined
        ? baseParams.defaultValue
        : (providerDefault ?? options[0].value);

    return {
      ...normalizedComponent,
      fieldParams: {
        ...baseParams,
        options,
        defaultValue,
      } as SelectFieldParams,
    };
  }

  return normalizedComponent;
};

const preprocessComponents = (
  components: { [key: string]: Component | ComponentGroup },
  parentKeyPath: string[],
  scope: ToggleableScope,
  providerObject?: Provider,
  formMode?: FormMode
): { [key: string]: Component | ComponentGroup } => {
  return Object.fromEntries(
    Object.entries(components).map(([key, item]) => [
      key,
      preprocessComponent(
        item,
        [...parentKeyPath, key],
        scope,
        providerObject,
        formMode
      ),
    ])
  );
};

export const preprocessSchema = (
  schema: TopologyUISchemas,
  providerObject?: Provider,
  formMode?: FormMode
): TopologyUISchemas => {
  return Object.fromEntries(
    Object.entries(schema).map(([topologyKey, topology]) => {
      if (
        !topology ||
        typeof topology !== 'object' ||
        !('sections' in topology)
      ) {
        return [topologyKey, topology];
      }

      const { sections: declared, stripped } = stripEngineKeys(
        topology.sections
      );
      const withTargets = withWidgetTargets(declared, (widget) =>
        widgetTargetResolvers[widget.widgetType]?.({
          providerObject,
          topology: topologyKey,
        })
      );
      const { sections: withRowsFields, ignored } =
        resolveRowsFields(withTargets);
      if (import.meta.env.DEV) {
        stripped.forEach(({ keyPath, key }) =>
          // eslint-disable-next-line no-console
          console.warn(
            `[UISchema] "${keyPath}" sets "${key}", a key reserved for the engine; it is ignored.`
          )
        );
        ignored.forEach((field) =>
          // eslint-disable-next-line no-console
          console.warn(
            `[UISchema] The ${field.kind.uiType} field "${field.keyPath}" ${describeIgnoredRowsField(field)}; it is not rendered.`
          )
        );
        lintRowsFields(withRowsFields).forEach(({ keyPath, message }) =>
          // eslint-disable-next-line no-console
          console.warn(`[UISchema] Field "${keyPath}" ${message}.`)
        );
      }
      const scope = createToggleableScope(withRowsFields);
      const sections = Object.fromEntries(
        Object.entries(withRowsFields).map(([sectionKey, section]) => [
          sectionKey,
          {
            ...section,
            components: preprocessComponents(
              section.components,
              [sectionKey],
              scope,
              providerObject,
              formMode
            ),
          },
        ])
      );

      if (import.meta.env.DEV) {
        findUnguardedCelReferences(sections).forEach(({ field, group, path }) =>
          // eslint-disable-next-line no-console
          console.warn(
            `[UISchema] A CEL rule on "${field}" reads "${path}" of toggleable group "${group}" without has(${path}); it fails while the group is switched off.`
          )
        );
      }

      return [
        topologyKey,
        {
          ...topology,
          sections: formMode
            ? applyModeOverrides(sections, formMode)
            : sections,
        },
      ];
    })
  ) as TopologyUISchemas;
};

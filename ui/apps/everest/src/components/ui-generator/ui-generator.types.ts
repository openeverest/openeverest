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

import { ComponentType, ReactNode } from 'react';
import { Provider } from 'shared-types/api.types';
import type { kubernetesUnit } from 'utils/k8ResourceParser';

export enum FormMode {
  New = 'new',
  Edit = 'edit',
  Restore = 'restore',
  Import = 'import',
}

export type ComponentModeOverrides = Partial<
  Record<FormMode, { uiType?: FieldType | 'hidden' }>
>;

interface FieldParamsModeOverride {
  disabled?: boolean;
  readOnly?: boolean;
  label?: string;
  helperText?: string;
  defaultValue?: unknown;
  autoFocus?: boolean;
}

export type FieldParamsModeOverrides = Partial<
  Record<FormMode, FieldParamsModeOverride>
>;

type GroupModeFlagKind = 'boolean' | 'string';

// Keeps each flag's kind as a literal so GroupModeOverride can be derived.
const defineGroupModeFlags = <Flags extends Record<string, GroupModeFlagKind>>(
  flags: Flags
): Flags => flags;

// Flags a group's `modes.<formMode>` may set, and whether each is a boolean or
// a string. This table is the TS source of truth: GroupModeOverride and the
// lint flag lists are derived from it.
export const GROUP_MODE_FLAG_TYPES = defineGroupModeFlags({
  hidden: 'boolean',
  disabled: 'boolean',
  description: 'string',
});

type GroupModeFlagValue<Kind extends GroupModeFlagKind> = Kind extends 'boolean'
  ? boolean
  : string;

// One form mode's entry in a group's `modes`. Unlike field `modes` (which hide
// via `uiType: hidden`), groups use explicit `hidden` / `disabled` flags.
// `description` replaces the group's static description in that mode (e.g. to
// explain why a disabled group is locked).
export type GroupModeOverride = {
  [Flag in keyof typeof GROUP_MODE_FLAG_TYPES]?: GroupModeFlagValue<
    (typeof GROUP_MODE_FLAG_TYPES)[Flag]
  >;
};

export type GroupModeOverrides = Partial<Record<FormMode, GroupModeOverride>>;

export type OpenAPIObjectProperties = {
  label?: string;
};

export type NormalizedPathMeta = {
  sourcePath?: string;
  targetPaths: string[];
};

export interface DataSource {
  provider: string;
}

export enum FieldType {
  Number = 'number',
  Quantity = 'quantity',
  Select = 'select',
  Text = 'text',
  Toggle = 'toggle',
  Hidden = 'hidden',
  Secret = 'secret',
  Map = 'map',
  List = 'list',
}

export enum WidgetType {
  // Public marker a provider authors to place the scheduling section; the
  // consumer expands it (per-component support, tabs) at render time.
  PodSchedulingPolicy = 'podSchedulingPolicy',
  // Internal to the scheduling orchestrator's own UIGenerator, not authored by
  // providers.
  Affinity = 'affinity',
}

// Host-rendered component; `widgetType` picks the renderer, like `groupType`
// picks a group's layout.
export const WIDGET_UI_TYPE = 'widget' as const;

export enum GroupType {
  Accordion = 'accordion',
  Bordered = 'bordered',
  Line = 'line',
  Toggleable = 'toggleable',
}

interface CommonFieldParams {
  label?: string;
  defaultValue?: unknown;
  disabled?: boolean;
  autoFocus?: boolean;
  helperText?: string;
  // TODO support tooltip in the ui-schema for all components + documentation
  tooltip?: string;
  badge?: string;
  badgeToApi?: boolean;
  modes?: FieldParamsModeOverrides;
}

export interface NumberFieldParams extends CommonFieldParams {
  step?: number;
  placeholder?: string;
}

// Kubernetes resource quantity (CPU / memory / disk). Prefer `unit` /
// `unitLabel` over badge / badgeToApi — the quantity codec owns conversion.
export interface QuantityFieldParams
  extends Omit<CommonFieldParams, 'badge' | 'badgeToApi'> {
  // Not supported: quantity owns conversion via `unit` / `unitLabel`.
  badge?: never;
  badgeToApi?: never;
  // Target unit for form values and API writes (e.g. Gi). Omit for CPU (cores).
  unit?: kubernetesUnit;
  // End-adornment / display label falls back to `unit` (e.g. "cores").
  unitLabel?: string;
  // Omit to accept "any" fractional value.
  step?: number;
  placeholder?: string;
}

type SelectOptionsItem = { label: string; value: string };

type SelectFieldParamsBase = CommonFieldParams & {
  multiple?: boolean;
  displayEmpty?: boolean;
  defaultOpen?: boolean;
  readOnly?: boolean;
};

export type SelectFieldParams =
  | (SelectFieldParamsBase & {
      options?: SelectOptionsItem[];
      optionsPath?: never;
      optionsPathConfig?: never;
    })
  | (SelectFieldParamsBase & {
      optionsPath: string;
      optionsPathConfig: {
        labelPath: string;
        valuePath: string;
        // Provider path (e.g. spec.defaultVersion) whose value names the option
        // pre-selected on create. Written by `provider-sdk generate`.
        defaultValuePath?: string;
      };
      options?: never;
    });

export type ToggleFieldParams = CommonFieldParams;

export interface SecretFieldParams extends CommonFieldParams {
  // Key of the provider's spec.secrets entry the selectable secrets belong to.
  definition: string;
  readOnly?: boolean;
  createLabel?: string;
  // A Secret is namespaced, so a cluster-wide schema can't name a default one.
  defaultValue?: never;
}

export interface TextFieldParams extends CommonFieldParams {
  placeholder?: string;
  multiline?: boolean;
  rows?: number;
  minRows?: number;
  maxRows?: number;
  type?: 'text' | 'password' | 'email' | 'search' | 'tel';
  readOnly?: boolean;
  variant?: 'outlined' | 'filled' | 'standard';
  // TODO size?: 'small' | 'medium';
  color?: 'primary' | 'secondary' | 'error' | 'info' | 'success' | 'warning';
  fullWidth?: boolean;
  hiddenLabel?: boolean;
  margin?: 'none' | 'dense' | 'normal';
}

// What a field edited as rows lets the user do with them, besides editing.
interface RowLocks {
  // The Add button is disabled.
  disableAdd?: boolean;
  // The Remove button of a row the form opened with is disabled. A row added
  // since can still be removed.
  disableRemove?: boolean;
}

// A map and a list are both edited as rows, so they take the same params but
// for the default, which each writes in its API shape.
export interface RowsFieldParams extends CommonFieldParams, RowLocks {
  addButtonLabel?: string;
  // Only a rows field's modes take the row locks, so the other field types'
  // don't.
  modes?: Partial<Record<FormMode, FieldParamsModeOverride & RowLocks>>;
}

export interface MapFieldParams extends RowsFieldParams {
  // In the API shape: a map of strings.
  defaultValue?: Record<string, string>;
}

export interface ListFieldParams extends RowsFieldParams {
  defaultValue?: string[] | number[];
}

// Toggles are always optional booleans, so `required` is unsupported. Typing it
// as `never` forbids setting it (a compile error), while keeping the property
// present so the generic validation pipeline can still read
// `validation.required` uniformly across field types.
export type ToggleValidation = Omit<CommonValidation, 'required'> & {
  required?: never;
};

export type FieldParamsMap = {
  [FieldType.Number]: NumberFieldParams;
  [FieldType.Quantity]: QuantityFieldParams;
  [FieldType.Select]: SelectFieldParams;
  [FieldType.Text]: TextFieldParams;
  [FieldType.Toggle]: ToggleFieldParams;
  [FieldType.Hidden]: CommonFieldParams;
  [FieldType.Secret]: SecretFieldParams;
  [FieldType.Map]: MapFieldParams;
  [FieldType.List]: ListFieldParams;
};

type PathOrId =
  | { path: string | string[]; id?: never }
  | { id: string; path?: never };

type WholeValuePath = { path: string; id?: never };

export type CelExpression = {
  celExpr: string;
  message?: string;
};

export type RegexValidation = {
  pattern: string;
  message?: string;
};

export type CommonValidation = {
  required?: boolean;
  regex?: RegexValidation;
  celExpressions?: CelExpression[];
};

export type TextValidation = CommonValidation & {
  min?: number;
  max?: number;
  length?: number;
  email?: boolean;
  url?: boolean;
  uuid?: boolean;
  trim?: boolean;
  toLowerCase?: boolean;
  toUpperCase?: boolean;
};

export type NumberValidation = CommonValidation & {
  min?: number;
  max?: number;
  gt?: number;
  lt?: number;
  int?: boolean;
  multipleOf?: number;
  safe?: boolean;
};

// The rules of a field edited as rows. `required` means at least one entry;
// `min` / `max` count entries, the way a text field's count characters. A CEL
// rule reads the field by its path. A pattern has no single text to match, so
// `regex` is forbidden.
export type RowsValidation = Omit<CommonValidation, 'regex'> & {
  regex?: never;
  min?: number;
  max?: number;
  // No value may be set twice.
  unique?: boolean;
};

// A map holds a key once whatever its rules say, so it has no `unique` to set.
export type MapValidation = RowsValidation & {
  unique?: never;
};

// A list may hold a value twice, unless `unique` forbids it.
export type ListValidation = RowsValidation;

export type ValidationMap = {
  [FieldType.Number]: NumberValidation;
  [FieldType.Quantity]: NumberValidation;
  [FieldType.Text]: TextValidation;
  [FieldType.Select]: CommonValidation;
  [FieldType.Toggle]: ToggleValidation;
  [FieldType.Hidden]: CommonValidation;
  [FieldType.Secret]: CommonValidation;
  [FieldType.Map]: MapValidation;
  [FieldType.List]: ListValidation;
};

type ComponentCommonFields = {
  techPreview?: boolean;
  modes?: ComponentModeOverrides;
  _normalized?: NormalizedPathMeta;
  // Set by the engine on a field it renders itself, e.g. a map row's key or a
  // list's entry.
  _renderOverrides?: RenderOverrides;
  dataSource?: DataSource;
};

export interface RenderOverrides {
  // Names an input shown without a visible label, e.g. "Key 2".
  accessibleName?: string;
  disabled?: boolean;
  autoFocus?: boolean;
  // A value too long for its input is shown in full on hover.
  showFullValueOnHover?: boolean;
}

export type ModeAwareValidation<T extends CommonValidation> = T & {
  modes?: Partial<Record<FormMode, T & { inheritShared?: boolean }>>;
};

type FieldComponentOf<K extends keyof FieldParamsMap> =
  ComponentCommonFields & {
    uiType: K;
    validation?: ModeAwareValidation<ValidationMap[K]>;
    fieldParams: FieldParamsMap[K];
  } & PathOrId;

export type RowsFieldType = FieldType.Map | FieldType.List;

type ScalarFieldType = Exclude<keyof FieldParamsMap, RowsFieldType>;

type FieldComponent = {
  [K in ScalarFieldType]: FieldComponentOf<K>;
}[ScalarFieldType];

// What a row's field holds, named by the `path` it writes in the row. A map's
// row has both; a list's row has the value alone.
export const ROW_ROLES = ['key', 'value'] as const;
export type RowRole = (typeof ROW_ROLES)[number];

export type MapComponent = Omit<
  FieldComponentOf<FieldType.Map>,
  keyof PathOrId
> &
  WholeValuePath & {
    // One row: a group of a text field at `key` and a text field at `value`.
    itemTemplate: ComponentGroup;
    // The row as the form draws it, prepared by preprocess.
    _row?: ComponentGroup;
  };

type ScalarItem<
  K extends FieldType.Text | FieldType.Number | FieldType.Select,
> = ComponentCommonFields & {
  uiType: K;
  fieldParams?: FieldParamsMap[K];
  validation?: ModeAwareValidation<ValidationMap[K]>;
  path?: never;
  id?: never;
};

export type ListItemTemplate =
  | ScalarItem<FieldType.Text>
  | ScalarItem<FieldType.Number>
  | (ScalarItem<FieldType.Select> & {
      fieldParams: { options: SelectOptionsItem[]; multiple?: false };
    });

export type ListComponent = Omit<
  FieldComponentOf<FieldType.List>,
  keyof PathOrId
> &
  WholeValuePath & {
    itemTemplate: ListItemTemplate;
    // The row as the form draws it, prepared by preprocess.
    _row?: ComponentGroup;
  };

// A field the form edits as rows the user adds and removes.
export type RowsComponent = MapComponent | ListComponent;

export interface WidgetTarget {
  // Display key, e.g. the Instance component the value belongs to.
  key: string;
  path: string;
}

export type WidgetComponent = ComponentCommonFields & {
  uiType: typeof WIDGET_UI_TYPE;
  widgetType: WidgetType;
  validation?: CommonValidation;
  // No widget type reads schema params yet; add per-widget params here when one does.
  fieldParams?: never;
  // Set by the group-level modes cascade (widgets have no fieldParams.disabled).
  _disabled?: boolean;
  // API paths a marker widget writes, resolved by preprocess from the provider.
  _widgetTargets?: WidgetTarget[];
  // A pure marker widget (e.g. podSchedulingPolicy) binds no value.
} & (PathOrId | { path?: never; id?: never });

export type Component =
  | FieldComponent
  | MapComponent
  | ListComponent
  | WidgetComponent;

export const isWidgetComponent = (
  item: Component | ComponentGroup
): item is WidgetComponent => item.uiType === WIDGET_UI_TYPE;

// A mode-hidden group keeps its children but carries `uiType: 'hidden'`, so a
// container check on `'group'` alone would mistake it for a leaf field.
export const isComponentGroup = (
  item: Component | ComponentGroup
): item is ComponentGroup =>
  (item.uiType === 'group' || item.uiType === 'hidden') && 'components' in item;

// Every walker classifies an item once, then names its hidden-group policy:
// skip the subtree (render, validation, create defaults) or traverse it
// (passthrough values, path collection, preprocess). A hidden leaf is a leaf.
export type ClassifiedComponent =
  | { kind: 'group'; item: ComponentGroup }
  | { kind: 'hidden-group'; item: ComponentGroup }
  | { kind: 'leaf'; item: Component };

export const classifyComponent = (
  item: Component | ComponentGroup
): ClassifiedComponent => {
  if (!isComponentGroup(item)) {
    return { kind: 'leaf', item };
  }
  if (item.uiType === 'hidden') {
    return { kind: 'hidden-group', item };
  }
  return { kind: 'group', item };
};

const isMapRowField = (item: unknown, role: RowRole): boolean =>
  typeof item === 'object' &&
  item !== null &&
  !('components' in item) &&
  'uiType' in item &&
  item.uiType === FieldType.Text &&
  'path' in item &&
  item.path === role;

// A row this version implements: a group, in a line or stacked, of exactly a
// text field at `key` and a text field at `value`. A schema comes from YAML, so
// the template may be anything.
const isKeyValueRow = (template: ComponentGroup | undefined): boolean => {
  if (typeof template !== 'object' || template === null) return false;
  const { uiType, groupType, components } = template;
  if (
    uiType !== 'group' ||
    typeof components !== 'object' ||
    !components ||
    Array.isArray(components)
  ) {
    return false;
  }
  if (groupType !== undefined && groupType !== GroupType.Line) return false;
  const fields = Object.values(components);
  return (
    fields.length === ROW_ROLES.length &&
    ROW_ROLES.every((role) =>
      fields.some((field) => isMapRowField(field, role))
    )
  );
};

// Only the map shape this version implements. Preprocess drops any other
// `uiType: map`, so the stages leave it alone like an unknown uiType.
export const isMapComponent = (item: Component): item is MapComponent =>
  item.uiType === FieldType.Map && isKeyValueRow(item.itemTemplate);

const isStaticSelectParams = (params: unknown): boolean => {
  if (
    !params ||
    typeof params !== 'object' ||
    'optionsPath' in params ||
    'optionsPathConfig' in params ||
    ('multiple' in params && params.multiple !== false) ||
    !('options' in params) ||
    !Array.isArray(params.options) ||
    !params.options.length
  ) {
    return false;
  }
  if (
    'modes' in params &&
    params.modes &&
    typeof params.modes === 'object' &&
    Object.values(params.modes).some(
      (mode: unknown) =>
        mode &&
        typeof mode === 'object' &&
        ('options' in mode ||
          'optionsPath' in mode ||
          'optionsPathConfig' in mode ||
          'multiple' in mode)
    )
  ) {
    return false;
  }
  const values = new Set<string>();
  return params.options.every((option: unknown) => {
    if (
      !option ||
      typeof option !== 'object' ||
      !('label' in option) ||
      typeof option.label !== 'string' ||
      option.label.length === 0 ||
      !('value' in option) ||
      typeof option.value !== 'string' ||
      option.value.length === 0 ||
      values.has(option.value)
    ) {
      return false;
    }
    values.add(option.value);
    return true;
  });
};

const isListItem = (template: unknown): boolean => {
  if (
    !template ||
    typeof template !== 'object' ||
    !('uiType' in template) ||
    'components' in template ||
    'path' in template ||
    'id' in template
  ) {
    return false;
  }
  if (template.uiType !== FieldType.Select) {
    return (
      template.uiType === FieldType.Text || template.uiType === FieldType.Number
    );
  }
  return (
    'fieldParams' in template && isStaticSelectParams(template.fieldParams)
  );
};

export const isListComponent = (item: Component): item is ListComponent =>
  item.uiType === FieldType.List && isListItem(item.itemTemplate);

// A field edited as rows, in a shape this version implements.
export const isRowsComponent = (item: Component): item is RowsComponent =>
  isMapComponent(item) || isListComponent(item);

// Narrows an opaque API payload (e.g. a CRD's uiSchema) to a section.
export const isSection = (value: unknown): value is Section =>
  typeof value === 'object' &&
  value !== null &&
  'components' in value &&
  typeof value.components === 'object' &&
  value.components !== null;

export type WidgetRendererProps = {
  // Engine-resolved RHF field key. A widget is a first-class component: it flows
  // through the same preprocess / name-resolution / render pipeline as a field,
  // and only its final render is delegated to a host renderer. Handing over
  // `name` keeps the widget on that shared pipeline, so it (or parts of it) can
  // later migrate to plain schema fields without reworking name/path handling.
  name: string;
  item: WidgetComponent;
  // True when the widget is read-only because the host/section is disabled.
  disabled?: boolean;
};
export type WidgetRenderer = ComponentType<WidgetRendererProps>;
export type WidgetRegistry = Partial<Record<WidgetType, WidgetRenderer>>;

export type ComponentGroup = {
  uiType: 'group' | 'hidden';
  label?: string;
  description?: string;
  groupType?: GroupType;
  //TODO check groupParams is work
  groupParams?: Record<string, unknown>;
  components: { [key: string]: Component | ComponentGroup };
  componentsOrder?: string[];
  modes?: GroupModeOverrides;
  // Set by the group-level modes cascade.
  _disabled?: boolean;
  _toggleable?: ToggleableMeta;
};

export interface ToggleableMeta {
  // Form-only switch field, e.g. `toggleable-switches.advanced~monitoring`.
  switchName: string;
  // Every API path written by fields nested (at any depth) inside the group.
  childPaths: string[];
}

// What UIGroup forwards to every groupType wrapper.
export interface GroupWrapperProps {
  children: ReactNode;
  label?: string;
  description?: string;
  // True when group-level modes (or a parent group) disabled this group.
  disabled?: boolean;
  // Set only for an active toggleable group.
  toggleable?: ToggleableMeta;
}

export type Section = {
  label?: string;
  description?: string;
  components: { [key: string]: Component | ComponentGroup };
  componentsOrder?: string[];
};

export type Topology = {
  sections: {
    [key: string]: Section;
  };
  sectionsOrder?: string[];
};

export type TopologyUISchemas = {
  // TODISCUSS
  // we can put Sections on the same level as topology key, but lefted for now, for case
  // if we will want more properties for topology
  [K in string]: Topology;
} & Record<string, unknown>;

export type UIGeneratorProps = {
  sectionKey: string;
  sections: { [key: string]: Section };
  // Form path the host mounts the section's own object at; schema paths stay relative to it.
  root?: string;
  providerObject?: Provider;
  loadingDefaultsForEdition?: boolean;
  formMode?: FormMode;
  namespace?: string;
  emptySectionMessage?: ReactNode;
  widgetRegistry?: WidgetRegistry;
};

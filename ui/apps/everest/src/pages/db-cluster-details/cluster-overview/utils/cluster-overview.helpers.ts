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
  WidgetComponent,
} from 'components/ui-generator/ui-generator.types';
import {
  FieldType,
  isRowsComponent,
  isWidgetComponent,
} from 'components/ui-generator/ui-generator.types';
import type {
  WidgetSummary,
  WidgetSummaryRegistry,
} from 'components/ui-generator/widget-summary-registry';
import {
  getByPath,
  formatDisplayValue,
  isEmptyFieldValue,
} from 'components/ui-generator/utils/object-path';
import {
  isPasswordField,
  maskPasswordValue,
} from 'components/ui-generator/utils/display-value';
import { getRowsFieldDisplayEntries } from 'components/ui-generator/utils/rows-field';
import type { RowsDisplayEntry } from 'components/ui-generator/utils/rows-field';
import {
  getComponentSourcePath,
  getComponentTargetPaths,
} from 'components/ui-generator/utils/preprocess/normalized-component';
import { stripBadgeFromValue } from 'components/ui-generator/utils/badge-to-api/badge-to-api';
import {
  formatQuantity,
  readQuantity,
} from 'components/ui-generator/utils/quantity/quantity';
import {
  getToggleableMeta,
  isToggleableOnInInstance,
} from 'components/ui-generator/utils/toggleable/toggleable';
import {
  getWidgetTargets,
  readWidgetTargetValues,
} from 'components/ui-generator/utils/widget-targets';
import {
  isBelowRequested,
  type ProvisionedSize,
} from 'utils/provisioned-storage';
import { Messages } from '../cluster-overview.messages';

export type SectionField = {
  label: string;
  path: string;
  value: string;
  // The entries of a map or a list; the card shows them as a count opening a
  // table.
  entries?: RowsDisplayEntry[];
  // When set, the field renders its own read-only widget summary full-width
  // instead of the scalar `value` row.
  summary?: {
    Component: WidgetSummary['View'];
    value: unknown;
    item: WidgetComponent;
  };
};

// Kubernetes may store a quantity in a different unit than the field's badge —
// e.g. it normalises "0.6Gi" to the milli-byte value "644245094400m" (#2423).
// Render badged fields in their badge unit (0.6Gi, 25Gi) instead of the raw
// stored quantity; leave unconvertible/non-standard values as-is.
const formatBadgedValue = (rawValue: unknown, badge?: string): string => {
  if (badge && typeof rawValue === 'string' && rawValue.trim() !== '') {
    const stripped = stripBadgeFromValue(rawValue, badge);
    if (typeof stripped === 'string' && Number.isFinite(Number(stripped))) {
      return `${stripped}${badge}`;
    }
  }
  return formatDisplayValue(rawValue);
};

const formatFieldDisplayValue = (
  component: Component,
  rawValue: unknown
): string => {
  if (isPasswordField(component) && typeof rawValue === 'string') {
    return maskPasswordValue(component, rawValue);
  }
  if (component.uiType === FieldType.Quantity) {
    const { unit, unitLabel } = component.fieldParams;
    return (
      formatQuantity(readQuantity(rawValue, unit), unit, unitLabel) ??
      formatDisplayValue(rawValue)
    );
  }

  return formatBadgedValue(rawValue, component.fieldParams?.badge);
};

// The requested size alone would pass for the size the instance has. A volume
// larger than requested still gives what was asked for, so it isn't mentioned.
const formatStorageSize = (
  component: Component,
  requested: unknown,
  provisioned: string
): string => {
  const current = formatFieldDisplayValue(component, provisioned);
  if (isEmptyFieldValue(requested)) {
    return current;
  }
  const wanted = formatFieldDisplayValue(component, requested);
  return isBelowRequested(provisioned, requested)
    ? Messages.fields.requestedSize(current, wanted)
    : wanted;
};

export const collectSectionFields = (
  components: Record<string, Component | ComponentGroup>,
  instance: Record<string, unknown>,
  componentsOrder?: string[],
  summaryRegistry?: WidgetSummaryRegistry,
  provisionedSizes: ProvisionedSize[] = []
): SectionField[] => {
  const fields: SectionField[] = [];
  const keys = componentsOrder ?? Object.keys(components);

  for (const key of keys) {
    const comp = components[key];
    if (!comp) continue;

    if (comp.uiType === 'group' || comp.uiType === 'hidden') {
      const group = comp as ComponentGroup;
      const toggleable = getToggleableMeta(group);
      if (toggleable && !isToggleableOnInInstance(toggleable, instance)) {
        fields.push({
          label: group.label || key,
          path: toggleable.switchName,
          value: Messages.fields.disabled,
        });
        continue;
      }
      if (group.components) {
        fields.push(
          ...collectSectionFields(
            group.components,
            instance,
            group.componentsOrder,
            summaryRegistry,
            provisionedSizes
          )
        );
      }
      continue;
    }

    const component = comp as Component;

    // Widget components (e.g. affinity) hold structured values that don't
    // flatten to a scalar row; delegate to their registered read-only summary.
    if (isWidgetComponent(component)) {
      const targets = getWidgetTargets(component);
      const path = getComponentSourcePath(component) ?? targets[0]?.path;
      const summary = summaryRegistry?.[component.widgetType];
      if (!path || !summary) continue;

      fields.push({
        label: summary.label,
        path,
        value: '',
        summary: {
          Component: summary.View,
          value:
            targets.length > 0
              ? readWidgetTargetValues(targets, instance)
              : getByPath(instance, path),
          item: component,
        },
      });
      continue;
    }

    const paths = getComponentTargetPaths(component);
    const path = paths[0];
    if (!path) continue;

    if (isRowsComponent(component)) {
      const entries = getRowsFieldDisplayEntries(
        getByPath(instance, path),
        component
      );
      fields.push({
        label: component.fieldParams?.label ?? key,
        path,
        value: entries.length > 0 ? '' : formatDisplayValue(undefined),
        ...(entries.length > 0 && { entries }),
      });
      continue;
    }

    const value = getByPath(instance, path);
    const provisioned = provisionedSizes.find((size) => size.path === path);
    fields.push({
      label: component.fieldParams?.label ?? key,
      path,
      value: provisioned
        ? formatStorageSize(component, value, provisioned.size)
        : formatFieldDisplayValue(component, value),
    });
  }

  return fields;
};

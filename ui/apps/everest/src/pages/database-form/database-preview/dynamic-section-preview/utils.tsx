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

import { Stack, Typography } from '@mui/material';
import { ExpandableClampedText, KeyValueSummary } from '@openeverest/ui-lib';
import { PreviewContentText } from '../preview-section';
import { orderComponents } from 'components/ui-generator/utils/component-renderer';
import {
  Component,
  ComponentGroup,
  FieldType,
  isRowsComponent,
  isWidgetComponent,
} from 'components/ui-generator/ui-generator.types';
import { getValueByPath } from 'components/ui-generator/ui-component/utils/get-value-by-path';
import { maskPasswordValue } from 'components/ui-generator/utils/display-value';
import { getRowsFieldDisplayEntries } from 'components/ui-generator/utils/rows-field';
import { formatFormQuantity } from 'components/ui-generator/utils/quantity';
import {
  getToggleableMeta,
  isToggleableOn,
} from 'components/ui-generator/utils/toggleable/toggleable';
import {
  getWidgetTargets,
  readWidgetTargetValues,
} from 'components/ui-generator/utils/widget-targets';
import { toFormId } from 'components/ui-generator/utils/object-path';
import { widgetSummaryRegistry } from 'pages/database-form/widget-registry';
import { Messages } from './dynamic-section-preview.messages';
import { WidgetPreview } from './widget-preview';

const getPrimaryPath = (
  path: Component['path'] | undefined
): string | undefined => {
  if (!path) {
    return undefined;
  }

  if (typeof path === 'string') {
    return path;
  }

  // For multipath fields preview reads from the first canonical path.
  return path.find((p): p is string => typeof p === 'string' && !!p);
};

//TODO describe types
export const renderComponent = (
  componentKey: string,
  component: Component | ComponentGroup,
  formValues: Record<string, unknown>,
  parentPrefix = ''
): React.ReactNode => {
  if (!component) return null;

  if (component.uiType === 'group' && 'components' in component) {
    // Sections are preprocessed, so degraded toggleables are already bordered.
    const toggleable = getToggleableMeta(component);
    if (toggleable && !isToggleableOn(formValues, toggleable.switchName)) {
      return (
        <PreviewContentText
          key={`${parentPrefix}:${toggleable.switchName}`}
          text={`${component.label || componentKey.split('.').pop()}: ${Messages.disabled}`}
        />
      );
    }

    return orderComponents(component.components, component.componentsOrder).map(
      ([subKey, subComp]) =>
        renderComponent(
          `${componentKey}.${subKey}`,
          subComp,
          formValues,
          parentPrefix ? `${parentPrefix}.${componentKey}` : componentKey
        )
    );
  }

  const leafComponent = component as Component;

  if (isWidgetComponent(leafComponent)) {
    const summary = widgetSummaryRegistry[leafComponent.widgetType];
    const targets = getWidgetTargets(leafComponent);
    if (summary && targets.length > 0) {
      return (
        <WidgetPreview
          key={`${parentPrefix}:${componentKey}`}
          label={summary.label}
          item={leafComponent}
          value={readWidgetTargetValues(
            targets.map(({ key, path }) => ({ key, path: toFormId(path) })),
            formValues
          )}
          summary={summary}
        />
      );
    }
  }

  const primaryPath = getPrimaryPath(leafComponent.path);
  const value = primaryPath
    ? getValueByPath(formValues, toFormId(primaryPath))
    : undefined;
  const label = leafComponent.fieldParams?.label || componentKey;

  const uniqueKey = `${parentPrefix || ''}:${primaryPath || componentKey}`;

  if (isRowsComponent(leafComponent)) {
    const entries =
      value === null || value === undefined
        ? []
        : getRowsFieldDisplayEntries(value, leafComponent);
    if (entries.length === 0) {
      return <PreviewContentText key={uniqueKey} text={`${label}: -`} />;
    }
    const dataTestId = `preview-${leafComponent.uiType}-field`;
    return (
      <Stack
        key={uniqueKey}
        direction="row"
        spacing={0.5}
        alignItems="center"
        data-testid={dataTestId}
        sx={{ width: '100%' }}
      >
        <Typography variant="caption" sx={{ color: 'text.secondary' }}>
          {label}:
        </Typography>
        <Typography variant="caption" component="div">
          <KeyValueSummary
            entries={entries}
            label={label}
            dataTestId={dataTestId}
          />
        </Typography>
      </Stack>
    );
  }

  let displayValue: string = '-';

  if (value === null || value === undefined) {
    displayValue = '-';
  } else if (typeof value === 'boolean') {
    displayValue = value ? Messages.enabled : Messages.disabled;
  } else if (typeof value === 'object' && !Array.isArray(value)) {
    displayValue = JSON.stringify(value);
  } else if (leafComponent.uiType === FieldType.Quantity) {
    displayValue =
      formatFormQuantity(
        value,
        leafComponent.fieldParams.unit,
        leafComponent.fieldParams.unitLabel
      ) ?? '-';
  } else {
    displayValue = maskPasswordValue(leafComponent, String(value));
  }

  const isMultilineText =
    leafComponent.uiType === FieldType.Text &&
    !!leafComponent.fieldParams?.multiline;

  if (isMultilineText && displayValue !== '-') {
    return (
      <Stack
        key={uniqueKey}
        spacing={0.25}
        data-testid="preview-truncated-field"
        sx={{ alignItems: 'flex-start', width: '100%' }}
      >
        <Typography
          variant="caption"
          data-testid="preview-truncated-field-label"
          sx={{
            color: 'text.secondary',
          }}
        >
          {label}:
        </Typography>
        <ExpandableClampedText
          value={displayValue}
          dataTestId="preview-truncated-field"
          expandStrategy={{
            type: 'inline',
            dialogTitle: label,
            autoEscalateToDialog: true,
          }}
          textTypographyProps={{
            variant: 'caption',
            color: 'text.secondary',
          }}
        />
      </Stack>
    );
  }

  return (
    <PreviewContentText key={uniqueKey} text={`${label}: ${displayValue}`} />
  );
};

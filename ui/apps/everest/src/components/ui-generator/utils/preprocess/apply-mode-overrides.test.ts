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

import { describe, it, expect } from 'vitest';
import { applyModeOverrides } from './apply-mode-overrides';
import {
  FieldType,
  Section,
  Component,
  ComponentGroup,
  FormMode,
  WIDGET_UI_TYPE,
  WidgetType,
  isComponentGroup,
  isMapComponent,
  isWidgetComponent,
} from '../../ui-generator.types';
import { keyValueRow } from '../../test-fixtures/key-value-row.fixture';

const makeComponent = (overrides: Partial<Component> = {}): Component =>
  ({
    uiType: FieldType.Text,
    path: 'spec.name',
    fieldParams: { label: 'Name' },
    ...overrides,
  }) as Component;

describe('applyModeOverrides', () => {
  it('returns components unchanged when no modes are defined', () => {
    const sections: Record<string, Section> = {
      basic: {
        label: 'Basic',
        components: { name: makeComponent() },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect(comp.uiType).toBe(FieldType.Text);
    expect(comp.fieldParams?.disabled).toBeUndefined();
  });

  it('disables a component via fieldParams.modes', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            fieldParams: {
              label: 'Name',
              modes: { [FormMode.Edit]: { disabled: true } },
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect(comp.fieldParams?.disabled).toBe(true);
  });

  it('does not disable when a different mode is active', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            fieldParams: {
              label: 'Name',
              modes: { [FormMode.Edit]: { disabled: true } },
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.New);
    const comp = result.basic.components.name as Component;
    expect(comp.fieldParams?.disabled).toBeUndefined();
  });

  it('hides a component via component.modes uiType override and strips CEL', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          secret: makeComponent({
            modes: { [FormMode.Edit]: { uiType: 'hidden' } },
            validation: {
              required: true,
              celExpressions: [
                { celExpr: 'self.length > 0', message: 'required' },
              ],
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.secret as Component;
    expect(comp.uiType).toBe('hidden');
    expect(comp.validation?.celExpressions).toBeUndefined();
    expect(comp.validation?.required).toBe(true);
  });

  it('component.modes uiType=hidden takes precedence over fieldParams.modes disabled', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            modes: { [FormMode.Edit]: { uiType: 'hidden' } },
            fieldParams: {
              label: 'Name',
              modes: { [FormMode.Edit]: { disabled: true } },
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect(comp.uiType).toBe('hidden');
  });

  it('processes nested groups recursively', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      components: {
        inner: makeComponent({
          fieldParams: {
            label: 'Inner',
            modes: { [FormMode.Edit]: { disabled: true } },
          },
        }),
      },
    };
    const sections: Record<string, Section> = {
      resources: { components: { group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const g = result.resources.components.group as ComponentGroup;
    const inner = g.components.inner as Component;
    expect(inner.fieldParams?.disabled).toBe(true);
  });

  it('applies readOnly from fieldParams.modes', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            fieldParams: {
              label: 'Name',
              modes: { [FormMode.Edit]: { readOnly: true } },
            },
          } as Partial<Component>),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect((comp.fieldParams as Record<string, unknown>).readOnly).toBe(true);
  });

  it('applies label override from fieldParams.modes', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            fieldParams: {
              label: 'Name',
              modes: { [FormMode.Edit]: { label: 'Name (read-only)' } },
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect(comp.fieldParams?.label).toBe('Name (read-only)');
  });

  it('applies helperText override from fieldParams.modes', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            fieldParams: {
              label: 'Name',
              helperText: 'Enter a name',
              modes: {
                [FormMode.Edit]: {
                  helperText: 'Name cannot be changed after creation',
                },
              },
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect(comp.fieldParams?.helperText).toBe(
      'Name cannot be changed after creation'
    );
  });

  it('applies defaultValue override from fieldParams.modes', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            fieldParams: {
              label: 'Name',
              defaultValue: 'default-new',
              modes: {
                [FormMode.Edit]: { defaultValue: 'default-edit' },
              },
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect(comp.fieldParams?.defaultValue).toBe('default-edit');
  });

  it('applies autoFocus override from fieldParams.modes', () => {
    const sections: Record<string, Section> = {
      basic: {
        components: {
          name: makeComponent({
            fieldParams: {
              label: 'Name',
              modes: { [FormMode.Edit]: { autoFocus: true } },
            },
          }),
        },
      },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const comp = result.basic.components.name as Component;
    expect(comp.fieldParams?.autoFocus).toBe(true);
  });

  it('hides a group via group.modes and drops the subtree from rendering type', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      groupType: undefined,
      modes: { [FormMode.Restore]: { hidden: true } },
      components: {
        endpoint: makeComponent({ path: 'spec.monitoring.endpoint' }),
      },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { monitoring: group } },
    };

    const result = applyModeOverrides(sections, FormMode.Restore);
    const hidden = result.advanced.components.monitoring as ComponentGroup;
    expect(hidden.uiType).toBe('hidden');
    expect(hidden._disabled).toBeUndefined();
  });

  it('does not hide a group when a different mode is active', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Restore]: { hidden: true } },
      components: {
        endpoint: makeComponent({ path: 'spec.monitoring.endpoint' }),
      },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { monitoring: group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const visible = result.advanced.components.monitoring as ComponentGroup;
    expect(visible.uiType).toBe('group');
  });

  it('disables a group via group.modes and cascades disabled to children', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { disabled: true } },
      components: {
        endpoint: makeComponent({ path: 'spec.monitoring.endpoint' }),
        interval: makeComponent({
          path: 'spec.monitoring.interval',
          fieldParams: { label: 'Interval' },
        }),
      },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { monitoring: group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const disabledGroup = result.advanced.components
      .monitoring as ComponentGroup;
    expect(disabledGroup.uiType).toBe('group');
    expect(disabledGroup._disabled).toBe(true);
    expect(
      (disabledGroup.components.endpoint as Component).fieldParams?.disabled
    ).toBe(true);
    expect(
      (disabledGroup.components.interval as Component).fieldParams?.disabled
    ).toBe(true);
  });

  it('cascades disabled onto a field that omits fieldParams', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { disabled: true } },
      components: {
        endpoint: makeComponent({
          path: 'spec.monitoring.endpoint',
          fieldParams: undefined,
        }),
      },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { monitoring: group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const field = (result.advanced.components.monitoring as ComponentGroup)
      .components.endpoint as Component;
    expect(field.fieldParams?.disabled).toBe(true);
  });

  it('applies a mode-aware description onto a disabled group', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      description: 'Monitoring settings',
      modes: {
        [FormMode.Edit]: {
          disabled: true,
          description: "Can't be changed after creation",
        },
      },
      components: {
        endpoint: makeComponent({ path: 'spec.monitoring.endpoint' }),
      },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { monitoring: group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const disabledGroup = result.advanced.components
      .monitoring as ComponentGroup;
    expect(disabledGroup.description).toBe("Can't be changed after creation");
    expect(disabledGroup._disabled).toBe(true);
  });

  it('cascades disabled through nested groups', () => {
    const inner: ComponentGroup = {
      uiType: 'group',
      components: {
        cpu: makeComponent({ path: 'spec.resources.cpu' }),
      },
    };
    const outer: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { disabled: true } },
      components: { resources: inner },
    };
    const sections: Record<string, Section> = {
      basic: { components: { outer } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const outerResult = result.basic.components.outer as ComponentGroup;
    const innerResult = outerResult.components.resources as ComponentGroup;
    expect(outerResult._disabled).toBe(true);
    expect(innerResult._disabled).toBe(true);
    expect(
      (innerResult.components.cpu as Component).fieldParams?.disabled
    ).toBe(true);
  });

  it('group disabled wins over a child fieldParams.modes disabled: false', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { disabled: true } },
      components: {
        name: makeComponent({
          fieldParams: {
            label: 'Name',
            modes: { [FormMode.Edit]: { disabled: false } },
          },
        }),
      },
    };
    const sections: Record<string, Section> = {
      basic: { components: { group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const g = result.basic.components.group as ComponentGroup;
    expect((g.components.name as Component).fieldParams?.disabled).toBe(true);
  });

  it('group hidden takes precedence over group disabled in the same mode', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { hidden: true, disabled: true } },
      components: {
        name: makeComponent(),
      },
    };
    const sections: Record<string, Section> = {
      basic: { components: { group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const g = result.basic.components.group as ComponentGroup;
    expect(g.uiType).toBe('hidden');
    expect(g._disabled).toBeUndefined();
    expect(
      (g.components.name as Component).fieldParams?.disabled
    ).toBeUndefined();
  });

  it('cascades disabled onto nested widgets', () => {
    const group: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { disabled: true } },
      components: {
        policy: {
          uiType: WIDGET_UI_TYPE,
          widgetType: WidgetType.PodSchedulingPolicy,
        },
      },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { scheduling: group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const widget = (result.advanced.components.scheduling as ComponentGroup)
      .components.policy;
    expect(isWidgetComponent(widget) && widget._disabled).toBe(true);
  });

  it('nested group hidden overrides a parent disabled cascade for that subtree', () => {
    const inner: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { hidden: true } },
      components: {
        secret: makeComponent({ path: 'spec.secret' }),
      },
    };
    const outer: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { disabled: true } },
      components: {
        visible: makeComponent({ path: 'spec.visible' }),
        nested: inner,
      },
    };
    const sections: Record<string, Section> = {
      basic: { components: { outer } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const outerResult = result.basic.components.outer as ComponentGroup;
    const nested = outerResult.components.nested as ComponentGroup;
    expect(outerResult._disabled).toBe(true);
    expect(
      (outerResult.components.visible as Component).fieldParams?.disabled
    ).toBe(true);
    expect(nested.uiType).toBe('hidden');
    expect(nested._disabled).toBeUndefined();
  });

  it('disables a map in a disabled group and still applies modes to its own row', () => {
    const labels: Component = {
      uiType: FieldType.Map,
      path: 'spec.labels',
      fieldParams: { label: 'Labels' },
      itemTemplate: keyValueRow(),
      _row: keyValueRow({
        key: {
          fieldParams: { modes: { [FormMode.Edit]: { disabled: true } } },
        },
      }),
    };
    const group: ComponentGroup = {
      uiType: 'group',
      modes: { [FormMode.Edit]: { disabled: true } },
      components: { labels },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { group } },
    };

    const result = applyModeOverrides(sections, FormMode.Edit);
    const { labels: mapItem } = (
      result.advanced.components.group as ComponentGroup
    ).components;
    if (
      isComponentGroup(mapItem) ||
      !isMapComponent(mapItem) ||
      !mapItem._row
    ) {
      throw new Error('expected a map with a prepared row');
    }

    expect(mapItem.fieldParams.disabled).toBe(true);
    expect(mapItem._row._disabled).toBeUndefined();
    const { key, value } = mapItem._row.components;
    expect(isComponentGroup(key) ? undefined : key.fieldParams?.disabled).toBe(
      true
    );
    expect(
      isComponentGroup(value) ? undefined : value.fieldParams?.disabled
    ).toBeUndefined();
  });

  it('ignores group modes on a map itemTemplate, so the row stays a group', () => {
    const labels: Component = {
      uiType: FieldType.Map,
      path: 'spec.labels',
      fieldParams: { label: 'Labels' },
      itemTemplate: {
        ...keyValueRow(),
        modes: {
          [FormMode.Edit]: { hidden: true },
          [FormMode.Restore]: { disabled: true },
        },
      },
      _row: {
        ...keyValueRow(),
        modes: {
          [FormMode.Edit]: { hidden: true },
          [FormMode.Restore]: { disabled: true },
        },
      },
    };
    const sections: Record<string, Section> = {
      advanced: { components: { labels } },
    };

    const hidden = applyModeOverrides(sections, FormMode.Edit).advanced
      .components.labels;
    const disabled = applyModeOverrides(sections, FormMode.Restore).advanced
      .components.labels;
    if (
      isComponentGroup(hidden) ||
      !isMapComponent(hidden) ||
      !hidden._row ||
      isComponentGroup(disabled) ||
      !isMapComponent(disabled) ||
      !disabled._row
    ) {
      throw new Error('expected a map with a prepared row');
    }

    expect(hidden.uiType).toBe(FieldType.Map);
    expect(hidden._row.uiType).toBe('group');
    expect(disabled.fieldParams?.disabled).toBeUndefined();
    expect(disabled._row._disabled).toBeUndefined();
    const { key, value } = disabled._row.components;
    expect(
      isComponentGroup(key) ? undefined : key.fieldParams?.disabled
    ).toBeUndefined();
    expect(
      isComponentGroup(value) ? undefined : value.fieldParams?.disabled
    ).toBeUndefined();
  });
});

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

import { act, renderHook } from '@testing-library/react';
import { useForm, useWatch } from 'react-hook-form';
import { vi } from 'vitest';
import {
  Component,
  FieldType,
  FormMode,
  ListFieldParams,
  MapFieldParams,
  TopologyUISchemas,
} from 'components/ui-generator/ui-generator.types';
import { getDefaultValues } from 'components/ui-generator/utils/default-values';
import { isPlainObject } from 'components/ui-generator/utils/object-path';
import { preprocessSchema } from 'components/ui-generator/utils/preprocess/preprocess-schema';
import { DbWizardFormFields } from 'consts';
import { DbWizardType } from '../database-form-schema';
import { useDatabaseFormSync } from './use-database-form-sync';

vi.mock('../preset-selection', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../preset-selection')>()),
  usePresetFormSync: vi.fn(),
}));

const numberField = (path: string, defaultValue: number): Component => ({
  uiType: FieldType.Number,
  path,
  fieldParams: { label: path, defaultValue },
});

const uiSchema: TopologyUISchemas = {
  standalone: {
    sections: {
      resources: {
        components: {
          replicas: numberField('spec.components.standalone.replicas', 1),
        },
      },
    },
  },
  cluster: {
    sections: {
      resources: {
        components: {
          coordinator: numberField('spec.components.mixCoord.replicas', 1),
        },
      },
    },
  },
};

const NO_PRESET: Parameters<typeof useDatabaseFormSync>[0]['preset'] = {
  presets: [],
  selectedPreset: null,
  presetId: '',
  status: 'none',
};

// A list and a map both topologies bind at one path, with a default in
// `cluster` alone.
const listField = (fieldParams: ListFieldParams = {}): Component => ({
  uiType: FieldType.List,
  path: 'spec.args',
  fieldParams,
  itemTemplate: { uiType: FieldType.Text, fieldParams: {} },
});
const mapField = (fieldParams: MapFieldParams = {}): Component => ({
  uiType: FieldType.Map,
  path: 'spec.labels',
  fieldParams,
  itemTemplate: {
    uiType: 'group',
    components: {
      key: { uiType: FieldType.Text, path: 'key', fieldParams: {} },
      value: { uiType: FieldType.Text, path: 'value', fieldParams: {} },
    },
  },
});
const sharedRowsSchema = preprocessSchema({
  standalone: {
    sections: {
      advanced: { components: { args: listField(), labels: mapField() } },
    },
  },
  cluster: {
    sections: {
      advanced: {
        components: {
          args: listField({ defaultValue: ['a', 'b'] }),
          labels: mapField({ defaultValue: { team: 'db' } }),
        },
      },
    },
  },
});

const specOf = (values: Record<string, unknown>): Record<string, unknown> =>
  isPlainObject(values.spec) ? values.spec : {};

interface SetupArgs {
  schema: TopologyUISchemas;
  topology: string;
  spec: Record<string, unknown>;
}

interface TopologyProps {
  selectedTopology: string;
  preset?: typeof NO_PRESET;
}

const setup = (
  { schema, topology, spec }: SetupArgs = {
    schema: uiSchema,
    topology: 'cluster',
    spec: { components: { mixCoord: { replicas: 1 } } },
  }
) => {
  const initialProps: TopologyProps = { selectedTopology: topology };
  const view = renderHook(
    ({ selectedTopology, preset = NO_PRESET }: TopologyProps) => {
      const methods = useForm<DbWizardType>({
        defaultValues: {
          dbName: 'my-db',
          topology: { type: topology },
          spec,
        },
      });
      useDatabaseFormSync({
        mode: FormMode.New,
        uiSchema: schema,
        defaultValues: {},
        filledValues: methods.formState.defaultValues,
        defaultTopology: topology,
        selectedTopology,
        defaultNamespace: undefined,
        namespace: '',
        provider: 'milvus',
        preset,
        reset: methods.reset,
        getValues: methods.getValues,
        getFieldState: methods.getFieldState,
        setValue: methods.setValue,
      });
      return methods;
    },
    { initialProps }
  );
  const switchTopology = (selectedTopology: string) => {
    act(() => {
      view.result.current.setValue(
        DbWizardFormFields.topology,
        selectedTopology
      );
    });
    view.rerender({ selectedTopology });
  };
  return { ...view, switchTopology };
};

interface NamespaceProps {
  mode: FormMode;
  defaultNamespace: string | undefined;
}

const setupNamespace = (
  initialProps: NamespaceProps = {
    mode: FormMode.New,
    defaultNamespace: 'team-a',
  }
) =>
  renderHook(
    ({ mode, defaultNamespace }: NamespaceProps) => {
      const methods = useForm<DbWizardType>({
        defaultValues: {
          dbName: 'my-db',
          k8sNamespace: '',
          topology: { type: 'cluster' },
        },
      });
      // Subscribed before the sync runs, the way the wizard page reads it.
      const watchedNamespace = useWatch({
        control: methods.control,
        name: DbWizardFormFields.k8sNamespace,
      });
      useDatabaseFormSync({
        mode,
        uiSchema,
        defaultValues: {},
        filledValues: methods.formState.defaultValues,
        defaultTopology: 'cluster',
        selectedTopology: 'cluster',
        defaultNamespace,
        namespace: defaultNamespace ?? '',
        provider: 'milvus',
        preset: NO_PRESET,
        reset: methods.reset,
        getValues: methods.getValues,
        getFieldState: methods.getFieldState,
        setValue: methods.setValue,
      });
      return { methods, watchedNamespace };
    },
    { initialProps }
  );

describe('useDatabaseFormSync topology switch', () => {
  it('drops the previous topology components and applies the new defaults', () => {
    const { result, switchTopology } = setup();

    switchTopology('standalone');

    expect(
      result.current.getValues('spec.components.mixCoord.replicas')
    ).toBeUndefined();
    expect(result.current.getValues('spec.components')).toMatchObject({
      standalone: { replicas: 1 },
    });
    expect(result.current.getValues('dbName')).toBe('my-db');
  });

  it('restores defaults, not stale values, when switching back', () => {
    const { result, switchTopology } = setup();
    act(() => {
      result.current.setValue('spec.components.mixCoord.replicas', 5);
    });

    switchTopology('standalone');
    switchTopology('cluster');

    expect(result.current.getValues('spec.components.mixCoord.replicas')).toBe(
      1
    );
  });

  // Once a card is cleared, the form goes back to the topology it opened with a
  // render before the watched topology does.
  it('does not take a topology the form has left for a switch', () => {
    const { result, rerender, switchTopology } = setup();
    switchTopology('standalone');
    rerender({
      selectedTopology: 'standalone',
      preset: { ...NO_PRESET, presetId: 'cluster/small', status: 'ready' },
    });
    rerender({ selectedTopology: 'standalone' });

    act(() => {
      result.current.reset({
        topology: { type: 'cluster' },
        spec: { components: { mixCoord: { replicas: 5 } } },
      });
    });

    expect(result.current.getValues('spec.components')).toEqual({
      mixCoord: { replicas: 5 },
    });
  });

  describe('for a map and a list both topologies have', () => {
    const defaultsOf = (topology: string) =>
      specOf(getDefaultValues(sharedRowsSchema, topology));
    const openedIn = (topology: string) =>
      setup({
        schema: sharedRowsSchema,
        topology,
        spec: defaultsOf(topology),
      });

    it('gives a field the user left empty the default of the new topology', () => {
      const { result, switchTopology } = openedIn('standalone');

      switchTopology('cluster');

      expect(result.current.getValues('spec')).toEqual({
        args: [{ value: 'a' }, { value: 'b' }],
        labels: [{ key: 'team', value: 'db' }],
      });
    });

    it('keeps the default the user did not change when the new topology has none', () => {
      const { result, switchTopology } = openedIn('cluster');

      switchTopology('standalone');

      expect(result.current.getValues('spec')).toEqual(defaultsOf('cluster'));
    });
  });
});

describe('useDatabaseFormSync default namespace', () => {
  it('starts a new instance in the first namespace', () => {
    const { result } = setupNamespace();

    expect(
      result.current.methods.getValues(DbWizardFormFields.k8sNamespace)
    ).toBe('team-a');
  });

  // useWatch ignores a value written before its subscription is in place. The
  // page reads the namespace through useWatch, so a default it cannot see
  // leaves it working with an empty namespace.
  it('writes the default where the page subscription sees it', () => {
    const { result } = setupNamespace();

    expect(result.current.watchedNamespace).toBe('team-a');
  });

  it('waits for the namespaces to load', () => {
    const { result, rerender } = setupNamespace({
      mode: FormMode.New,
      defaultNamespace: undefined,
    });
    expect(
      result.current.methods.getValues(DbWizardFormFields.k8sNamespace)
    ).toBe('');

    rerender({ mode: FormMode.New, defaultNamespace: 'team-a' });

    expect(result.current.watchedNamespace).toBe('team-a');
  });

  it('keeps the chosen namespace when the list gets a new first entry', () => {
    const { result, rerender } = setupNamespace();
    act(() => {
      result.current.methods.setValue(
        DbWizardFormFields.k8sNamespace,
        'team-b'
      );
    });

    rerender({ mode: FormMode.New, defaultNamespace: 'another-team' });

    expect(
      result.current.methods.getValues(DbWizardFormFields.k8sNamespace)
    ).toBe('team-b');
  });

  it.each([FormMode.Restore, FormMode.Import])(
    'leaves the namespace to the source in %s mode',
    (mode) => {
      const { result } = setupNamespace({ mode, defaultNamespace: 'team-a' });

      expect(
        result.current.methods.getValues(DbWizardFormFields.k8sNamespace)
      ).toBe('');
    }
  );
});

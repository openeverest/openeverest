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

vi.mock('../preset-selection', () => ({ usePresetFormSync: vi.fn() }));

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

const setup = (
  { schema, topology, spec }: SetupArgs = {
    schema: uiSchema,
    topology: 'cluster',
    spec: { components: { mixCoord: { replicas: 1 } } },
  }
) =>
  renderHook(
    ({ selectedTopology }: { selectedTopology: string }) => {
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
        defaultTopology: topology,
        selectedTopology,
        defaultNamespace: undefined,
        authorizedNamespaces: [],
        namespaceReviewLoading: false,
        namespace: '',
        preset: NO_PRESET,
        reset: methods.reset,
        getValues: methods.getValues,
        setValue: methods.setValue,
      });
      return methods;
    },
    { initialProps: { selectedTopology: topology } }
  );

interface NamespaceProps {
  mode: FormMode;
  defaultNamespace: string | undefined;
  authorizedNamespaces: string[];
  namespaceReviewLoading: boolean;
}

const setupNamespace = (
  initialProps: NamespaceProps = {
    mode: FormMode.New,
    defaultNamespace: 'team-a',
    authorizedNamespaces: ['team-a'],
    namespaceReviewLoading: false,
  }
) =>
  renderHook(
    ({
      mode,
      defaultNamespace,
      authorizedNamespaces,
      namespaceReviewLoading,
    }: NamespaceProps) => {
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
        defaultTopology: 'cluster',
        selectedTopology: 'cluster',
        defaultNamespace,
        authorizedNamespaces,
        namespaceReviewLoading,
        namespace: defaultNamespace ?? '',
        preset: NO_PRESET,
        reset: methods.reset,
        getValues: methods.getValues,
        setValue: methods.setValue,
      });
      return { methods, watchedNamespace };
    },
    { initialProps }
  );

describe('useDatabaseFormSync topology switch', () => {
  it('drops the previous topology components and applies the new defaults', () => {
    const { result, rerender } = setup();

    rerender({ selectedTopology: 'standalone' });

    expect(
      result.current.getValues('spec.components.mixCoord.replicas')
    ).toBeUndefined();
    expect(result.current.getValues('spec.components')).toMatchObject({
      standalone: { replicas: 1 },
    });
    expect(result.current.getValues('dbName')).toBe('my-db');
  });

  it('restores defaults, not stale values, when switching back', () => {
    const { result, rerender } = setup();
    act(() => {
      result.current.setValue('spec.components.mixCoord.replicas', 5);
    });

    rerender({ selectedTopology: 'standalone' });
    rerender({ selectedTopology: 'cluster' });

    expect(result.current.getValues('spec.components.mixCoord.replicas')).toBe(
      1
    );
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
      const { result, rerender } = openedIn('standalone');

      rerender({ selectedTopology: 'cluster' });

      expect(result.current.getValues('spec')).toEqual({
        args: [{ value: 'a' }, { value: 'b' }],
        labels: [{ key: 'team', value: 'db' }],
      });
    });

    it('keeps the default the user did not change when the new topology has none', () => {
      const { result, rerender } = openedIn('cluster');

      rerender({ selectedTopology: 'standalone' });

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
      authorizedNamespaces: [],
      namespaceReviewLoading: true,
    });
    expect(
      result.current.methods.getValues(DbWizardFormFields.k8sNamespace)
    ).toBe('');

    rerender({
      mode: FormMode.New,
      defaultNamespace: 'team-a',
      authorizedNamespaces: ['team-a'],
      namespaceReviewLoading: false,
    });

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

    rerender({
      mode: FormMode.New,
      defaultNamespace: 'another-team',
      authorizedNamespaces: ['team-b', 'another-team'],
      namespaceReviewLoading: false,
    });

    expect(
      result.current.methods.getValues(DbWizardFormFields.k8sNamespace)
    ).toBe('team-b');
  });

  it.each([FormMode.Restore, FormMode.Import])(
    'leaves the namespace to the source in %s mode',
    (mode) => {
      const { result } = setupNamespace({
        mode,
        defaultNamespace: 'team-a',
        authorizedNamespaces: ['team-a'],
        namespaceReviewLoading: false,
      });

      expect(
        result.current.methods.getValues(DbWizardFormFields.k8sNamespace)
      ).toBe('');
    }
  );

  it('replaces a selected namespace that a review no longer authorizes', () => {
    const { result, rerender } = setupNamespace();

    rerender({
      mode: FormMode.New,
      defaultNamespace: 'team-b',
      authorizedNamespaces: ['team-b'],
      namespaceReviewLoading: false,
    });

    expect(result.current.watchedNamespace).toBe('team-b');
  });

  it('waits for reviews before replacing an existing namespace', () => {
    const { result, rerender } = setupNamespace();

    rerender({
      mode: FormMode.New,
      defaultNamespace: undefined,
      authorizedNamespaces: [],
      namespaceReviewLoading: true,
    });

    expect(result.current.watchedNamespace).toBe('team-a');
  });
});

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
  type Component,
  FieldType,
  type Section,
} from 'components/ui-generator/ui-generator.types';
import type { Instance } from 'shared-types/api.types';
import { formatSizes, getMissingSizes } from './provisioned-storage';

type Components = NonNullable<Instance['spec']['components']>;
type ComponentStatuses = NonNullable<
  NonNullable<Instance['status']>['components']
>;

const makeInstance = (
  components: Components,
  statuses: ComponentStatuses
): Instance => ({
  metadata: { name: 'test-db', namespace: 'ns' },
  spec: { providerRef: { name: 'psmdb' }, components },
  status: { components: statuses },
});

const sizeField = (component: string, required: boolean): Component => ({
  uiType: FieldType.Quantity,
  path: `spec.components.${component}.storage.size`,
  fieldParams: { label: 'Disk', unit: 'Gi' },
  validation: { required },
});

const sections: Record<string, Section> = {
  resources: {
    label: 'Resources',
    components: {
      engine: sizeField('engine', true),
      hidden: sizeField('hidden', false),
    },
  },
};

const getSizes = (components: Components, statuses: ComponentStatuses) =>
  getMissingSizes(makeInstance(components, statuses), sections).map(
    ({ componentName, size }) => [componentName, size]
  );

describe('getMissingSizes', () => {
  it('finds the size a required field has no value for', () => {
    expect(
      getSizes({ engine: {} }, [{ name: 'engine', storage: { size: '10Gi' } }])
    ).toEqual([['engine', '10Gi']]);
  });

  it('leaves an optional size empty, as the provider gives it a meaning', () => {
    expect(
      getSizes({ hidden: {} }, [{ name: 'hidden', storage: { size: '10Gi' } }])
    ).toEqual([]);
  });

  it('finds the size of a storage without one, even if the form has no field for it', () => {
    expect(
      getSizes({ proxy: { storage: { type: 'Persistent' } } }, [
        { name: 'proxy', storage: { size: '2Gi' } },
      ])
    ).toEqual([['proxy', '2Gi']]);
  });

  it('skips ephemeral storage, which must have no size', () => {
    expect(
      getSizes({ engine: { storage: { type: 'Ephemeral' } } }, [
        { name: 'engine', storage: { size: '10Gi' } },
      ])
    ).toEqual([]);
  });

  it('skips a size that is set and one the provider does not report', () => {
    expect(
      getSizes(
        { engine: { storage: { size: '25Gi' } }, proxy: { storage: {} } },
        [{ name: 'engine', storage: { size: '10Gi' } }, { name: 'proxy' }]
      )
    ).toEqual([]);
  });

  it('gives a size reported in bytes a unit', () => {
    expect(
      getSizes({ engine: {} }, [
        { name: 'engine', storage: { size: String(10 * 1024 ** 3) } },
      ])
    ).toEqual([['engine', '10Gi']]);
  });
});

describe('formatSizes', () => {
  const engine = { componentName: 'engine', path: 'engine', size: '10240Mi' };
  const proxy = { componentName: 'proxy', path: 'proxy', size: '2Gi' };

  it('names the components only when there are several', () => {
    expect(formatSizes([engine])).toBe('10 Gi');
    expect(formatSizes([engine, proxy])).toBe('engine 10 Gi, proxy 2 Gi');
  });
});

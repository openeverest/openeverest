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

import type { Provider } from 'shared-types/api.types';
import {
  humanizeName,
  providerInitial,
  resolveProviderDisplay,
} from './provider-identity.utils';

const ICON = 'data:image/png;base64,iVBORw0KGgo=';

const provider = (name: string, spec: Partial<Provider['spec']> = {}) =>
  ({ metadata: { name }, spec }) as Provider;

describe('resolveProviderDisplay', () => {
  it('reads the identity from the Provider', () => {
    expect(
      resolveProviderDisplay(
        provider('percona-server-mongodb', {
          displayName: 'Percona Server for MongoDB',
          description: 'MongoDB, run by the Percona Operator.',
          iconData: ICON,
        })
      )
    ).toEqual({
      name: 'percona-server-mongodb',
      label: 'Percona Server for MongoDB',
      description: 'MongoDB, run by the Percona Operator.',
      icon: ICON,
    });
  });

  it('falls back to a readable form of the name', () => {
    expect(resolveProviderDisplay(provider('percona-server-mongodb'))).toEqual({
      name: 'percona-server-mongodb',
      label: 'Percona Server Mongodb',
      description: undefined,
      icon: undefined,
    });
  });

  it('ignores a blank display name', () => {
    expect(
      resolveProviderDisplay(provider('valkey', { displayName: '  ' })).label
    ).toBe('Valkey');
  });
});

describe('humanizeName', () => {
  it.each([
    ['percona-server-mongodb', 'Percona Server Mongodb'],
    ['cloudnative_pg', 'Cloudnative Pg'],
    ['kserve', 'Kserve'],
    ['a--b', 'A B'],
    ['', ''],
  ])('%s -> %s', (name, readable) => {
    expect(humanizeName(name)).toBe(readable);
  });
});

describe('providerInitial', () => {
  it('is the first letter of the label, in upper case', () => {
    expect(providerInitial('valkey')).toBe('V');
    expect(providerInitial('')).toBe('');
  });
});

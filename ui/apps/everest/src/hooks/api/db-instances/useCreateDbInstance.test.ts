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

import { describe, expect, it } from 'vitest';
import { AxiosError, AxiosHeaders } from 'axios';
import {
  buildCreateInstanceSpec,
  createDbInstance,
} from './useCreateDbInstance';
import type { DbWizardType } from 'pages/database-form/database-form-schema';

const { createDbInstanceFn } = vi.hoisted(() => ({
  createDbInstanceFn: vi.fn().mockResolvedValue({}),
}));

vi.mock('api/instanceApi', () => ({ createDbInstanceFn }));

const forbidden = new AxiosError('Forbidden', '403', undefined, undefined, {
  data: {},
  status: 403,
  statusText: 'Forbidden',
  headers: new AxiosHeaders(),
  config: { headers: new AxiosHeaders() },
});
const createArgs = {
  formValue: {
    provider: 'percona-server-mongodb',
    dbName: 'orders',
    k8sNamespace: 'dev',
  },
};

describe('createDbInstance', () => {
  beforeEach(() => createDbInstanceFn.mockClear());

  it('keeps 403 notifications for callers without a form handler', async () => {
    await createDbInstance('main', createArgs);

    const config = createDbInstanceFn.mock.calls[0][5];
    expect(config.disableNotifications(forbidden)).toBe(false);
  });

  it('suppresses 403 notifications when the form handles the response', async () => {
    await createDbInstance('main', createArgs, true);

    const config = createDbInstanceFn.mock.calls[0][5];
    expect(config.disableNotifications(forbidden)).toBe(true);
  });
});

describe('buildCreateInstanceSpec', () => {
  it('preserves topology.type when spec.topology.config is present', () => {
    const formValue = {
      provider: 'percona-server-mongodb',
      dbName: 'test-db',
      k8sNamespace: 'ns',
      topology: { type: 'sharded' },
      spec: {
        topology: {
          config: {
            shards: 1,
          },
        },
      },
    } as unknown as DbWizardType;

    const result = buildCreateInstanceSpec(formValue);

    expect(result).toMatchObject({
      providerRef: { name: 'percona-server-mongodb' },
      topology: {
        type: 'sharded',
        config: {
          shards: 1,
        },
      },
    });
  });
});

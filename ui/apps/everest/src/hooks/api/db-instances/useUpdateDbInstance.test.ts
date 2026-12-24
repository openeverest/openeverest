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

import { AxiosError, AxiosHeaders } from 'axios';
import type { Instance } from 'shared-types/api.types';
import { updateDbInstance } from './useUpdateDbInstance';

const { updateDbInstanceFn } = vi.hoisted(() => ({
  updateDbInstanceFn: vi.fn().mockResolvedValue({}),
}));

vi.mock('api/instanceApi', () => ({ updateDbInstanceFn }));

const forbidden = new AxiosError('Forbidden', '403', undefined, undefined, {
  data: {},
  status: 403,
  statusText: 'Forbidden',
  headers: new AxiosHeaders(),
  config: { headers: new AxiosHeaders() },
});
const instance: Instance = {
  spec: { providerRef: { name: 'percona-server-mongodb' } },
};

describe('updateDbInstance', () => {
  beforeEach(() => updateDbInstanceFn.mockClear());

  it('keeps 403 notifications for callers without a form handler', async () => {
    await updateDbInstance('dev', 'orders', instance);

    const config = updateDbInstanceFn.mock.calls[0][4];
    expect(config.disableNotifications(forbidden)).toBe(false);
  });

  it('suppresses 403 notifications when the form handles the response', async () => {
    await updateDbInstance('dev', 'orders', instance, true);

    const config = updateDbInstanceFn.mock.calls[0][4];
    expect(config.disableNotifications(forbidden)).toBe(true);
  });
});

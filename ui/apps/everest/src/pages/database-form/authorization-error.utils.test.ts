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
import { buildDatabaseFormAuthorizationError } from './authorization-error.utils';

const forbidden = (data: unknown) =>
  new AxiosError('Forbidden', '403', undefined, undefined, {
    data,
    status: 403,
    statusText: 'Forbidden',
    headers: new AxiosHeaders(),
    config: { headers: new AxiosHeaders() },
  });

describe('database form authorization errors', () => {
  it('builds field errors and form-level messages from one response', () => {
    const result = buildDatabaseFormAuthorizationError(
      forbidden({
        reason: 'Forbidden',
        message: 'Request denied',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'spec.backup.storages',
            message: 'Backup schedules require additional access.',
          },
          {
            reason: 'MissingPermission',
            required: [
              {
                resource: 'instances',
                action: 'create',
                cluster: 'main',
                namespace: 'dev',
                name: '*',
              },
            ],
          },
        ],
      }),
      ['backup.schedules', 'dbName']
    );

    expect(result).toEqual({
      fieldErrors: [
        {
          field: 'backup.schedules',
          message: 'Backup schedules require additional access.',
        },
      ],
      messages: [
        'You need create on instances main/dev/* to submit this value.',
      ],
    });
  });

  it('shows a safe fallback for an admission denial', () => {
    expect(
      buildDatabaseFormAuthorizationError(
        forbidden({ message: 'Admission policy rejected the body' }),
        []
      )
    ).toEqual({
      fieldErrors: [],
      messages: ['Admission policy rejected the body'],
    });
  });

  it('maps nested storage causes to the custom schedules widget', () => {
    const result = buildDatabaseFormAuthorizationError(
      forbidden({
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'spec.backup.storages[0].schedules[1].cron',
            message: 'You cannot save this backup schedule.',
          },
        ],
      }),
      ['backup.schedules']
    );

    expect(result).toEqual({
      fieldErrors: [
        {
          field: 'backup.schedules',
          message: 'You cannot save this backup schedule.',
        },
      ],
      messages: [],
    });
  });

  it('returns undefined for errors owned by the generic interceptor', () => {
    expect(
      buildDatabaseFormAuthorizationError(new Error('network unavailable'), [
        'dbName',
      ])
    ).toBeUndefined();
  });
});

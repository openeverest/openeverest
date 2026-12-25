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
import {
  mapAuthorizationErrorFields,
  parseAuthorizationError,
  renderAuthorizationError,
} from './authorization-errors';

const forbidden = (data: unknown) =>
  new AxiosError('Forbidden', '403', undefined, undefined, {
    data,
    status: 403,
    statusText: 'Forbidden',
    headers: new AxiosHeaders(),
    config: { headers: new AxiosHeaders() },
  });

describe('authorization errors', () => {
  it('parses structured RBAC causes', () => {
    const error = forbidden({
      message: 'Request denied',
      reason: 'Forbidden',
      causes: [
        {
          reason: 'MissingPermission',
          field: 'spec.backup.storages',
          message: 'Backups cannot be created here',
          required: [
            {
              resource: 'backups',
              action: 'create',
              cluster: 'main',
              namespace: 'dev',
              name: '*',
            },
          ],
        },
      ],
    });

    expect(parseAuthorizationError(error)).toMatchObject({
      structured: true,
      malformedCauseCount: 0,
      message: 'Request denied',
      causes: [{ reason: 'MissingPermission' }],
    });
  });

  it('preserves an admission-only 403 as an unmapped message', () => {
    expect(
      parseAuthorizationError(
        forbidden({ message: 'Admission policy rejected this request' })
      )
    ).toEqual({
      structured: false,
      message: 'Admission policy rejected this request',
      causes: [],
      malformedCauseCount: 0,
    });
  });

  it('ignores non-403 errors and malformed cause values', () => {
    expect(parseAuthorizationError(new Error('offline'))).toBeUndefined();
    expect(
      parseAuthorizationError(
        forbidden({
          reason: 'Forbidden',
          causes: [null, 'invalid', { reason: 42 }],
        })
      )
    ).toMatchObject({
      structured: false,
      causes: [],
      malformedCauseCount: 3,
    });
  });

  it('keeps valid causes and warns when part of the payload is malformed', () => {
    const rendered = renderAuthorizationError(
      forbidden({
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'spec.monitoring.destinations',
          },
          { reason: 42 },
        ],
      }),
      ['monitoring.destinations'],
      { 'spec.monitoring.destinations': 'monitoring.destinations' }
    );

    expect(rendered).toEqual({
      fieldErrors: [
        {
          field: 'monitoring.destinations',
          message: 'Your current access does not allow this value.',
        },
      ],
      messages: [
        'Some access details could not be displayed. Retry the request or contact an administrator.',
      ],
    });
  });

  it('maps exact fields, descendants and explicit API aliases', () => {
    const mapped = mapAuthorizationErrorFields(
      {
        structured: true,
        malformedCauseCount: 0,
        causes: [
          { reason: 'MissingPermission', field: 'spec.backup.storages' },
          {
            reason: 'ReferenceNotPermitted',
            field: 'spec.backup.storages[primary].name',
          },
          { reason: 'PresetMismatch', field: 'metadata.name' },
          { reason: 'MissingPermission' },
          { reason: 'NotFoundOrDenied', field: 'spec.dataSource' },
        ],
      },
      ['spec.backup.storages', 'dbName'],
      { 'metadata.name': 'dbName' }
    );

    expect(mapped.fieldErrors.map(({ field }) => field)).toEqual([
      'spec.backup.storages',
      'spec.backup.storages',
      'dbName',
    ]);
    expect(mapped.unmappedCauses.map(({ reason }) => reason)).toEqual([
      'MissingPermission',
      'NotFoundOrDenied',
    ]);
  });

  it('does not guess a field from a suffix match', () => {
    const mapped = mapAuthorizationErrorFields(
      {
        structured: true,
        malformedCauseCount: 0,
        causes: [
          {
            reason: 'ReferenceNotPermitted',
            field: 'spec.other.storages',
          },
        ],
      },
      ['spec.backup.storages']
    );

    expect(mapped.fieldErrors).toEqual([]);
    expect(mapped.unmappedCauses).toHaveLength(1);
  });

  it('renders field and form-level messages consistently', () => {
    const rendered = renderAuthorizationError(
      forbidden({
        reason: 'Forbidden',
        causes: [
          {
            reason: 'ReferenceNotPermitted',
            field: 'spec.monitoring.destinations[0].destinationRef.name',
            message: 'You cannot use this monitoring destination.',
          },
          {
            reason: 'MissingPermission',
            field: 'spec.monitoring.destinations',
            message: 'Updating monitoring destinations requires more access.',
          },
          {
            reason: 'MissingPermission',
            required: [
              {
                resource: 'instances',
                action: 'update',
                cluster: 'main',
                namespace: 'dev',
                name: 'orders',
              },
            ],
          },
        ],
      }),
      ['monitoring.destinations'],
      { 'spec.monitoring.destinations': 'monitoring.destinations' }
    );

    expect(rendered).toEqual({
      fieldErrors: [
        {
          field: 'monitoring.destinations',
          message:
            'You cannot use this monitoring destination. Updating monitoring destinations requires more access.',
        },
      ],
      messages: [
        'You need update on instances main/dev/orders to submit this value.',
      ],
    });
  });
});

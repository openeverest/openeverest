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

import { renderHook } from '@testing-library/react';
import { useCanCreateClusterFromBackup } from './useCanCreateClusterFromBackup';

interface Review {
  answerKind: 'none' | 'scope' | 'decision';
  scope?: 'all' | 'some' | 'none';
  isAllowed?: boolean;
  answer?: {
    conditions?: Array<{
      field?: string;
      scope?: 'some' | 'none';
    }>;
  };
}

const mocks = vi.hoisted(() => {
  const reviews: Review[] = [{ answerKind: 'none' }];
  return {
    reviews,
    reviewRequests: vi.fn<(requests: unknown[], options: unknown) => void>(),
    reviewOptions: vi.fn<(options: unknown) => void>(),
  };
});

vi.mock('hooks/api/useClusterName', () => ({ useClusterName: () => 'main' }));
vi.mock('hooks/api/self-access-reviews/useOperationReview', () => ({
  useOperationReviews: (requests: unknown[], options: unknown) => {
    mocks.reviewRequests(requests, options);
    mocks.reviewOptions(options);
    return mocks.reviews;
  },
}));
vi.mock('hooks/api/self-access-reviews/useOperationReviewPreflight', () => ({
  useOperationReviewsPreflight: () => ({
    preflight: vi.fn(),
    isPreflighting: false,
    preflightError: null,
  }),
}));

describe('useCanCreateClusterFromBackup', () => {
  beforeEach(() => {
    mocks.reviews = [{ answerKind: 'none' }];
    vi.clearAllMocks();
  });

  it('asks whether some new instance names can be created from the source', () => {
    renderHook(() => useCanCreateClusterFromBackup('team-a', 'orders-db'));

    expect(mocks.reviewRequests).toHaveBeenCalledWith(
      [
        {
          operation: 'createInstance',
          params: {
            cluster: 'main',
            namespace: 'team-a',
            sourceInstance: 'orders-db',
          },
        },
      ],
      { enabled: true }
    );
    expect(mocks.reviewOptions).toHaveBeenCalledWith({ enabled: true });
  });

  const availableScopes: Array<'all' | 'some'> = ['all', 'some'];
  it.each(availableScopes)('opens the clone flow for %s scope', (scope) => {
    mocks.reviews = [{ answerKind: 'scope', scope }];

    const { result } = renderHook(() =>
      useCanCreateClusterFromBackup('team-a', 'orders-db')
    );

    expect(result.current).toEqual(
      expect.objectContaining({ canCreateClusterFromBackup: true })
    );
  });

  it('closes the clone flow when no target name is authorized', () => {
    mocks.reviews = [{ answerKind: 'scope', scope: 'none' }];

    const { result } = renderHook(() =>
      useCanCreateClusterFromBackup('team-a', 'orders-db')
    );

    expect(result.current).toEqual(
      expect.objectContaining({ canCreateClusterFromBackup: false })
    );
  });

  it('closes a scheduled clone when no target name can create backups', () => {
    mocks.reviews = [
      {
        answerKind: 'scope',
        scope: 'some',
        answer: {
          conditions: [{ field: 'spec.backup.storages', scope: 'none' }],
        },
      },
    ];

    const { result } = renderHook(() =>
      useCanCreateClusterFromBackup('team-a', 'orders-db', {
        hasSchedules: true,
      })
    );

    expect(result.current).toEqual(
      expect.objectContaining({ canCreateClusterFromBackup: false })
    );
  });

  it('keeps a scheduled clone open when some target names meet the condition', () => {
    mocks.reviews = [
      {
        answerKind: 'scope',
        scope: 'some',
        answer: {
          conditions: [{ field: 'spec.backup.storages', scope: 'some' }],
        },
      },
    ];

    const { result } = renderHook(() =>
      useCanCreateClusterFromBackup('team-a', 'orders-db', {
        hasSchedules: true,
      })
    );

    expect(result.current).toEqual(
      expect.objectContaining({ canCreateClusterFromBackup: true })
    );
  });

  it('fails closed when the review is not a scope answer', () => {
    mocks.reviews = [{ answerKind: 'none' }];

    const { result } = renderHook(() =>
      useCanCreateClusterFromBackup('team-a', 'orders-db')
    );

    expect(result.current).toEqual(
      expect.objectContaining({ canCreateClusterFromBackup: false })
    );
  });

  it('requires every inherited monitoring destination to be readable', () => {
    mocks.reviews = [
      { answerKind: 'scope', scope: 'all' },
      { answerKind: 'decision', isAllowed: true },
      { answerKind: 'decision', isAllowed: false },
    ];

    const { result } = renderHook(() =>
      useCanCreateClusterFromBackup('team-a', 'orders-db', {
        monitoringDestinations: ['pmm', 'prometheus'],
      })
    );

    expect(result.current).toEqual(
      expect.objectContaining({ canCreateClusterFromBackup: false })
    );
    expect(mocks.reviewRequests).toHaveBeenCalledWith(
      [
        {
          operation: 'createInstance',
          params: {
            cluster: 'main',
            namespace: 'team-a',
            sourceInstance: 'orders-db',
          },
        },
        {
          operation: 'getMonitoringDestination',
          params: { cluster: 'main', namespace: 'team-a', name: 'pmm' },
        },
        {
          operation: 'getMonitoringDestination',
          params: {
            cluster: 'main',
            namespace: 'team-a',
            name: 'prometheus',
          },
        },
      ],
      { enabled: true }
    );
  });
});

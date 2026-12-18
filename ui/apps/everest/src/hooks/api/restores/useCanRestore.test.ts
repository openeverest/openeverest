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
import { useCanRestore } from './useCanRestore';

const mocks = vi.hoisted(() => ({
  review: { isAllowed: false },
  reviewRequest: vi.fn(),
  reviewOptions: vi.fn(),
}));

vi.mock('hooks/api/useClusterName', () => ({ useClusterName: () => 'main' }));
vi.mock('hooks/api/self-access-reviews/useOperationReview', () => ({
  useOperationReview: (request: unknown, options: unknown) => {
    mocks.reviewRequest(request);
    mocks.reviewOptions(options);
    return mocks.review;
  },
}));
vi.mock('hooks/api/self-access-reviews/useOperationReviewPreflight', () => ({
  useOperationReviewPreflight: () => ({
    preflight: vi.fn(),
    isPreflighting: false,
    preflightError: null,
  }),
}));

describe('useCanRestore', () => {
  beforeEach(() => {
    mocks.review = { isAllowed: false };
    vi.clearAllMocks();
  });

  it('asks about a restore from the target instance', () => {
    renderHook(() => useCanRestore('team-a', 'orders-db'));

    expect(mocks.reviewRequest).toHaveBeenCalledWith({
      operation: 'createRestore',
      params: {
        cluster: 'main',
        namespace: 'team-a',
        instance: 'orders-db',
        sourceInstance: 'orders-db',
      },
    });
    expect(mocks.reviewOptions).toHaveBeenCalledWith({ enabled: true });
  });

  it.each([
    [true, true],
    [false, false],
  ])('returns %s for strict operation permission %s', (allowed, expected) => {
    mocks.review = { isAllowed: allowed };

    const { result } = renderHook(() => useCanRestore('team-a', 'orders-db'));

    expect(result.current.canRestore).toBe(expected);
  });

  it('does not request an incomplete restore review', () => {
    renderHook(() => useCanRestore('', 'orders-db'));

    expect(mocks.reviewOptions).toHaveBeenCalledWith({ enabled: false });
  });
});

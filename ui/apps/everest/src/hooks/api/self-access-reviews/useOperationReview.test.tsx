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
import type { OperationReviewRequest } from 'utils/self-access-reviews/self-access-reviews.types';
import { useOperationReview } from './useOperationReview';

const mockUseSelfAccessReview = vi.fn();

vi.mock('./useSelfAccessReview', () => ({
  useSelfAccessReview: (request: OperationReviewRequest, enabled: boolean) =>
    mockUseSelfAccessReview(request, enabled),
}));

const request: OperationReviewRequest = {
  operation: 'deleteInstance',
  params: { cluster: 'main', namespace: 'team-a', instance: 'orders-db' },
};

describe('useOperationReview', () => {
  beforeEach(() => mockUseSelfAccessReview.mockReset());

  it.each([
    ['allowed', true, true, false, false],
    ['conditional', false, true, false, true],
    ['denied', false, false, true, false],
  ])(
    'maps an authoritative %s decision',
    (decision, isAllowed, canOpenForm, isDenied, isConditional) => {
      mockUseSelfAccessReview.mockReturnValue({
        state: 'authoritative',
        answer: { id: 'operation', decision },
        isFetching: false,
      });

      const { result } = renderHook(() => useOperationReview(request));

      expect(result.current).toMatchObject({
        state: 'authoritative',
        answerKind: 'decision',
        decision,
        isAllowed,
        canOpenForm,
        isDenied,
        isConditional,
        isLoading: false,
        isRevalidating: false,
        isError: false,
      });
      expect(mockUseSelfAccessReview).toHaveBeenCalledWith(request, true);
    }
  );

  it('keeps the previous permitted verdict while revalidating', () => {
    mockUseSelfAccessReview.mockReturnValue({
      state: 'revalidating',
      previousAnswer: { id: 'operation', decision: 'conditional' },
      isFetching: true,
    });

    const { result } = renderHook(() => useOperationReview(request));

    expect(result.current).toMatchObject({
      state: 'revalidating',
      decision: 'conditional',
      isAllowed: false,
      canOpenForm: true,
      isConditional: true,
      isRevalidating: true,
      effectiveAnswer: { decision: 'conditional' },
    });
  });

  it('fails closed when a transport request fails', () => {
    const error = new Error('review unavailable');
    mockUseSelfAccessReview.mockReturnValue({
      state: 'error',
      previousAnswer: { id: 'operation', decision: 'allowed' },
      error,
      isFetching: false,
    });

    const { result } = renderHook(() => useOperationReview(request));

    expect(result.current).toMatchObject({
      state: 'error',
      answerKind: 'none',
      isAllowed: false,
      canOpenForm: false,
      isError: true,
      previousAnswer: { decision: 'allowed' },
      transportError: error,
    });
    expect(result.current.effectiveAnswer).toBeUndefined();
  });

  it('treats an in-band review error as unknown rather than denied', () => {
    mockUseSelfAccessReview.mockReturnValue({
      state: 'authoritative',
      answer: {
        id: 'operation',
        decision: 'error',
        error: { reason: 'Unavailable', message: 'policy unavailable' },
      },
      isFetching: false,
    });

    const { result } = renderHook(() => useOperationReview(request));

    expect(result.current).toMatchObject({
      state: 'error',
      answerKind: 'decision',
      decision: 'error',
      isAllowed: false,
      canOpenForm: false,
      isDenied: false,
      isError: true,
      answerError: {
        reason: 'Unavailable',
        message: 'policy unavailable',
      },
    });
  });

  it('exposes scope separately from a decision', () => {
    mockUseSelfAccessReview.mockReturnValue({
      state: 'authoritative',
      answer: { id: 'operation', scope: 'all' },
      isFetching: false,
    });

    const { result } = renderHook(() => useOperationReview(request));

    expect(result.current).toMatchObject({
      state: 'authoritative',
      answerKind: 'scope',
      scope: 'all',
      isAllowed: false,
      canOpenForm: false,
      isDenied: false,
    });
    expect(result.current.decision).toBeUndefined();
  });

  it('does not request a disabled review', () => {
    mockUseSelfAccessReview.mockReturnValue({
      state: 'idle',
      isFetching: false,
    });

    const { result } = renderHook(() =>
      useOperationReview(request, { enabled: false })
    );

    expect(result.current).toMatchObject({
      state: 'idle',
      answerKind: 'none',
      isAllowed: false,
      canOpenForm: false,
      isLoading: false,
    });
    expect(mockUseSelfAccessReview).toHaveBeenCalledWith(request, false);
  });
});

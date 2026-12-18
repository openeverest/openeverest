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

import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook, waitFor } from '@testing-library/react';
import { decisionReview } from './__mocks__/operation-review.fixtures';
import { useOperationReviewPreflight } from './useOperationReviewPreflight';

const queryClient = new QueryClient();
const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);

describe('useOperationReviewPreflight', () => {
  it('does not open a flow when a stale allow becomes a fresh deny', async () => {
    const action = vi.fn();
    const ensureFresh = vi.fn().mockResolvedValue({
      id: 'fresh-review',
      decision: 'denied',
      reasons: [{ reason: 'Forbidden' }],
    });
    const { result } = renderHook(
      () =>
        useOperationReviewPreflight({
          ...decisionReview('allowed'),
          ensureFresh,
        }),
      { wrapper }
    );

    act(() =>
      result.current.preflight((freshReview) => {
        if (freshReview.canOpenForm) {
          action();
        }
      })
    );

    await waitFor(() => expect(ensureFresh).toHaveBeenCalledOnce());
    expect(action).not.toHaveBeenCalled();
  });

  it('opens a flow from a fresh allow instead of relying on a stale deny', async () => {
    const action = vi.fn();
    const ensureFresh = vi.fn().mockResolvedValue({
      id: 'fresh-review',
      decision: 'allowed',
    });
    const { result } = renderHook(
      () =>
        useOperationReviewPreflight({
          ...decisionReview('denied'),
          ensureFresh,
        }),
      { wrapper }
    );

    act(() =>
      result.current.preflight((freshReview) => {
        if (freshReview.canOpenForm) {
          action();
        }
      })
    );

    await waitFor(() => expect(action).toHaveBeenCalledOnce());
  });

  it('keeps the flow closed when the fresh review fails', async () => {
    const action = vi.fn();
    const error = new Error('review unavailable');
    const ensureFresh = vi.fn().mockRejectedValue(error);
    const { result } = renderHook(
      () =>
        useOperationReviewPreflight({
          ...decisionReview('allowed'),
          ensureFresh,
        }),
      { wrapper }
    );

    act(() => result.current.preflight(action));

    await waitFor(() => expect(result.current.preflightError).toBe(error));
    expect(action).not.toHaveBeenCalled();
  });
});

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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook, waitFor } from '@testing-library/react';
import { ReactNode } from 'react';
import type { Instance } from 'shared-types/api.types';
import {
  MaintenanceRetryTimeoutError,
  OBSERVED_TIMEOUT_MS,
  useRetryMaintenance,
} from './useRetryMaintenance';

const { patchDbInstanceFn, getDbInstanceFn } = vi.hoisted(() => ({
  patchDbInstanceFn: vi.fn(),
  getDbInstanceFn: vi.fn(),
}));

vi.mock('api/instanceApi', () => ({ patchDbInstanceFn, getDbInstanceFn }));

const TOKEN = 'rotate-certs-2026H2';
const REF = { namespace: 'prod', instanceName: 'pg-orders' };

const instanceAt = (generation: number, observedGeneration: number) =>
  ({
    metadata: { generation },
    spec: { providerRef: { name: 'pg' } },
    status: { observedGeneration },
  }) satisfies Instance;

const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient()}>
    {children}
  </QueryClientProvider>
);

const approvalsWritten = () =>
  patchDbInstanceFn.mock.calls.map(
    ([, , , patch]) => patch.spec.maintenance.approved
  );

describe('useRetryMaintenance', () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    patchDbInstanceFn.mockReset().mockResolvedValue(instanceAt(5, 4));
    getDbInstanceFn.mockReset();
  });
  afterEach(() => vi.useRealTimers());

  it('approves the token at once for an action approved by the auto-apply level', async () => {
    const { result } = renderHook(() => useRetryMaintenance(REF), { wrapper });

    await act(() =>
      result.current.mutateAsync({ kind: 'approve', token: TOKEN })
    );

    expect(approvalsWritten()).toEqual([TOKEN]);
    expect(getDbInstanceFn).not.toHaveBeenCalled();
  });

  it('re-sets the token only after the provider has seen it cleared', async () => {
    getDbInstanceFn
      .mockResolvedValueOnce(instanceAt(5, 4))
      .mockResolvedValueOnce(instanceAt(5, 5));
    const { result } = renderHook(() => useRetryMaintenance(REF), { wrapper });

    await act(() =>
      result.current.mutateAsync({ kind: 'reapprove', token: TOKEN })
    );

    expect(approvalsWritten()).toEqual(['', TOKEN]);
    expect(getDbInstanceFn).toHaveBeenCalledTimes(2);
  });

  it('reports how the retry ended after the window that started it is gone', async () => {
    getDbInstanceFn.mockResolvedValue(instanceAt(5, 4));
    const onError = vi.fn();
    const { result, unmount } = renderHook(
      () => useRetryMaintenance(REF, { onError }),
      { wrapper }
    );

    act(() => {
      result.current.mutate({ kind: 'reapprove', token: TOKEN });
    });
    unmount();
    await act(() => vi.advanceTimersByTimeAsync(OBSERVED_TIMEOUT_MS + 1000));

    expect(onError.mock.calls[0][0]).toBeInstanceOf(
      MaintenanceRetryTimeoutError
    );
  });

  it('leaves the approval cleared when the provider never answers', async () => {
    getDbInstanceFn.mockResolvedValue(instanceAt(5, 4));
    const { result } = renderHook(() => useRetryMaintenance(REF), { wrapper });

    act(() => {
      result.current.mutate({ kind: 'reapprove', token: TOKEN });
    });
    await act(() => vi.advanceTimersByTimeAsync(OBSERVED_TIMEOUT_MS + 1000));

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error).toBeInstanceOf(MaintenanceRetryTimeoutError);
    expect(approvalsWritten()).toEqual(['']);
  });
});

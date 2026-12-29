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
import { act, renderHook } from '@testing-library/react';
import { AxiosError, AxiosHeaders } from 'axios';
import type { Instance } from 'shared-types/api.types';
import {
  updateDbInstance,
  useUpdateDbInstanceWithConflictRetry,
} from './useUpdateDbInstance';
import { Messages } from './useUpdateDbInstance.messages';

const { updateDbInstanceFn, getDbInstanceFn, enqueueSnackbar } = vi.hoisted(
  () => ({
    updateDbInstanceFn: vi.fn().mockResolvedValue({}),
    getDbInstanceFn: vi.fn(),
    enqueueSnackbar: vi.fn(),
  })
);

vi.mock('api/instanceApi', () => ({ updateDbInstanceFn, getDbInstanceFn }));
vi.mock('notistack', () => ({ enqueueSnackbar }));

const httpError = (status: number) =>
  new AxiosError('Refused', String(status), undefined, undefined, {
    data: {},
    status,
    statusText: 'Refused',
    headers: new AxiosHeaders(),
    config: { headers: new AxiosHeaders() },
  });
const forbidden = httpError(403);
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
    await updateDbInstance('dev', 'orders', instance, {
      suppressForbiddenNotifications: true,
    });

    const config = updateDbInstanceFn.mock.calls[0][4];
    expect(config.disableNotifications(forbidden)).toBe(true);
  });

  it('suppresses 422 notifications when the form handles the response', async () => {
    await updateDbInstance('dev', 'orders', instance, {
      suppressInvalidNotifications: true,
    });

    const config = updateDbInstanceFn.mock.calls[0][4];
    expect(config.disableNotifications(httpError(422))).toBe(true);
  });
});

describe('useUpdateDbInstanceWithConflictRetry', () => {
  const stored: Instance = {
    ...instance,
    metadata: { name: 'orders', namespace: 'dev', resourceVersion: '2' },
  };
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={new QueryClient()}>
      {children}
    </QueryClientProvider>
  );

  beforeEach(() => {
    vi.useFakeTimers();
    enqueueSnackbar.mockClear();
    updateDbInstanceFn.mockReset().mockResolvedValue(stored);
    getDbInstanceFn.mockReset().mockResolvedValue(stored);
  });
  afterEach(() => vi.useRealTimers());

  it("runs the caller's next step once a conflicting update goes through", async () => {
    updateDbInstanceFn.mockRejectedValueOnce(httpError(409));
    const startBackup = vi.fn();
    const { result } = renderHook(
      () => useUpdateDbInstanceWithConflictRetry(stored),
      { wrapper }
    );

    act(() => result.current.mutate(stored, { onSuccess: startBackup }));
    await act(() => vi.advanceTimersByTimeAsync(1000));

    expect(updateDbInstanceFn).toHaveBeenCalledTimes(2);
    expect(startBackup).toHaveBeenCalledTimes(1);
  });

  it('gives up on an instance that keeps changing', async () => {
    updateDbInstanceFn.mockRejectedValue(httpError(409));
    const onError = vi.fn();
    const { result } = renderHook(
      () => useUpdateDbInstanceWithConflictRetry(stored, { onError }),
      { wrapper }
    );

    act(() => result.current.mutate(stored));
    await act(() => vi.advanceTimersByTimeAsync(10_000));

    expect(onError).toHaveBeenCalledTimes(1);
    expect(enqueueSnackbar).toHaveBeenCalledWith(Messages.conflict, {
      variant: 'error',
    });
    expect(result.current.isPending).toBe(false);
  });

  describe('of an instance stored without a disk size', () => {
    const makeInstance = (size?: string, replicas = 1): Instance => ({
      ...stored,
      spec: {
        ...stored.spec,
        components: { engine: { replicas, storage: { size } } },
      },
      status: { components: [{ name: 'engine', storage: { size: '10Gi' } }] },
    });
    const unsized = makeInstance();

    const saveAfterConflictWith = async (latest: Instance) => {
      updateDbInstanceFn.mockRejectedValueOnce(httpError(409));
      getDbInstanceFn.mockResolvedValue(latest);
      const { result } = renderHook(
        () => useUpdateDbInstanceWithConflictRetry(unsized),
        { wrapper }
      );
      act(() => result.current.mutate(makeInstance(undefined, 2)));
      await act(() => vi.advanceTimersByTimeAsync(1000));
      return updateDbInstanceFn.mock.calls.map(([, , , { spec }]) => spec);
    };

    it('saves the size its volumes have with any edit and says so once', async () => {
      const saved = await saveAfterConflictWith(unsized);

      const expected = {
        components: { engine: { replicas: 2, storage: { size: '10Gi' } } },
      };
      expect(saved).toEqual([
        expect.objectContaining(expected),
        expect.objectContaining(expected),
      ]);
      expect(enqueueSnackbar).toHaveBeenCalledTimes(1);
      expect(enqueueSnackbar).toHaveBeenCalledWith(
        expect.stringContaining('10 Gi'),
        { variant: 'info' }
      );
    });

    it('keeps the size somebody else set in the meantime', async () => {
      const saved = await saveAfterConflictWith(makeInstance('25Gi'));

      expect(saved[1]).toMatchObject({
        components: { engine: { replicas: 2, storage: { size: '25Gi' } } },
      });
      expect(enqueueSnackbar).not.toHaveBeenCalled();
    });
  });

  it('does not put back a disk size the edit removed', async () => {
    const withStorage = (storage: { size?: string }): Instance => ({
      ...stored,
      spec: { ...stored.spec, components: { engine: { storage } } },
      status: { components: [{ name: 'engine', storage: { size: '10Gi' } }] },
    });
    const { result } = renderHook(
      () => useUpdateDbInstanceWithConflictRetry(withStorage({ size: '10Gi' })),
      { wrapper }
    );
    act(() => result.current.mutate(withStorage({})));
    await act(() => vi.advanceTimersByTimeAsync(0));

    expect(
      updateDbInstanceFn.mock.calls[0][3].spec.components.engine.storage
    ).toEqual({});
    expect(enqueueSnackbar).not.toHaveBeenCalled();
  });
});

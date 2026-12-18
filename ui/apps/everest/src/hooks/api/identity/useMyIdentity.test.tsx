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
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { HttpApi } from '@generated/api-types';
import { getWhoAmI } from 'api/whoami';
import {
  invalidateAuthorizationReviews,
  resetAuthorizationRevision,
} from 'api/authorization-revision-source';
import { startSelfAccessReviewRevalidation } from 'hooks/api/self-access-reviews/self-access-review-revalidation';
import { useMyIdentity } from './useMyIdentity';

vi.mock('api/whoami', () => ({ getWhoAmI: vi.fn() }));

const firstIdentity: HttpApi.components['schemas']['WhoAmI'] = {
  kind: 'local',
  issuer: '',
  subject: 'alice:local',
  groups: [],
  roles: [],
  effectiveRules: 1,
};
const refreshedIdentity = {
  ...firstIdentity,
  effectiveRules: 0,
};

const wrapperFor = (client: QueryClient) =>
  function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
  };

describe('useMyIdentity', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('refetches open identity diagnostics when access is revalidated', async () => {
    vi.mocked(getWhoAmI)
      .mockResolvedValueOnce(firstIdentity)
      .mockResolvedValueOnce(refreshedIdentity);
    resetAuthorizationRevision();
    const client = new QueryClient();
    const stop = startSelfAccessReviewRevalidation(client);
    const { result } = renderHook(() => useMyIdentity(), {
      wrapper: wrapperFor(client),
    });

    await waitFor(() =>
      expect(result.current.query.data?.effectiveRules).toBe(1)
    );
    act(() => invalidateAuthorizationReviews());

    await waitFor(() =>
      expect(result.current.query.data?.effectiveRules).toBe(0)
    );
    expect(getWhoAmI).toHaveBeenCalledTimes(2);
    stop();
  });

  it('does not refetch identity diagnostics for a duplicate 403', async () => {
    vi.mocked(getWhoAmI).mockResolvedValue(firstIdentity);
    resetAuthorizationRevision();
    const client = new QueryClient();
    const stop = startSelfAccessReviewRevalidation(client);
    renderHook(() => useMyIdentity(), {
      wrapper: wrapperFor(client),
    });

    await waitFor(() => expect(getWhoAmI).toHaveBeenCalledTimes(1));
    act(() => invalidateAuthorizationReviews('http-403', 'DELETE /same'));
    act(() => invalidateAuthorizationReviews('http-403', 'DELETE /same'));

    await waitFor(() => expect(getWhoAmI).toHaveBeenCalledTimes(2));
    stop();
  });
});

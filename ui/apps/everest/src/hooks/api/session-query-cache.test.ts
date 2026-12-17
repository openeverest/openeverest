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

import { QueryClient } from '@tanstack/react-query';
import { SELF_ACCESS_REVIEWS_QUERY_KEY } from 'hooks/api/self-access-reviews/useSelfAccessReview';
import { startSessionQueryCacheReset } from './session-query-cache';

const mocks = vi.hoisted(() => ({
  sessionSubscribers: new Set<(generation: number) => void>(),
}));

vi.mock('api/session-token', async (importOriginal) => ({
  ...(await importOriginal<typeof import('api/session-token')>()),
  subscribeAuthorizationSession: (subscriber: (generation: number) => void) => {
    mocks.sessionSubscribers.add(subscriber);
    return () => mocks.sessionSubscribers.delete(subscriber);
  },
}));

const changeSession = (generation: number) =>
  mocks.sessionSubscribers.forEach((subscriber) => subscriber(generation));

describe('startSessionQueryCacheReset', () => {
  const instanceKey = ['instance', 'team-a', 'orders-db', 'main'];
  const reviewKey = [SELF_ACCESS_REVIEWS_QUERY_KEY, 2, 'getInstance', []];

  it('drops what the previous identity read when the session changes', () => {
    const queryClient = new QueryClient();
    queryClient.setQueryData(instanceKey, { metadata: { name: 'orders-db' } });
    queryClient.setQueryData(reviewKey, { answer: { decision: 'allowed' } });
    const stop = startSessionQueryCacheReset(queryClient);

    changeSession(2);

    expect(queryClient.getQueryData(instanceKey)).toBeUndefined();
    expect(queryClient.getQueryData(reviewKey)).toBeDefined();
    stop();
  });
});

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

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useId, useMemo, useRef, useSyncExternalStore } from 'react';
import { getWhoAmI } from 'api/whoami';
import { renewSession } from 'api/session-token';
import {
  getAuthorizationRevisionSnapshot,
  subscribeAuthorizationRevision,
} from 'api/authorization-revision-source';

const MINIMUM_REFRESH_FEEDBACK_MS = 400;

const wait = (milliseconds: number) =>
  new Promise<void>((resolve) => setTimeout(resolve, milliseconds));

export const useMyIdentity = () => {
  const client = useQueryClient();
  // Never reuse another opening's snapshot, even if its request is still in flight.
  const identityId = useId();
  const identityKey = useMemo(() => ['whoami', identityId], [identityId]);
  const query = useQuery({
    queryKey: identityKey,
    queryFn: ({ signal }) => getWhoAmI(signal),
    gcTime: 0,
    refetchOnMount: 'always',
    retry: false,
  });
  const revisionSnapshot = useSyncExternalStore(
    subscribeAuthorizationRevision,
    getAuthorizationRevisionSnapshot,
    getAuthorizationRevisionSnapshot
  );
  const previousRevisionVersion = useRef(revisionSnapshot.version);
  useEffect(() => {
    if (previousRevisionVersion.current === revisionSnapshot.version) {
      return;
    }
    previousRevisionVersion.current = revisionSnapshot.version;
    void client.invalidateQueries({ queryKey: identityKey });
  }, [client, identityKey, revisionSnapshot.version]);
  const renew = useMutation({
    mutationFn: async () => {
      const startedAt = Date.now();
      const renewedToken = await renewSession();
      await wait(
        Math.max(0, MINIMUM_REFRESH_FEEDBACK_MS - (Date.now() - startedAt))
      );
      if (!renewedToken) {
        throw new Error('SSO session renewal failed');
      }
    },
    onSuccess: () => client.invalidateQueries({ queryKey: identityKey }),
  });
  return { query, renew };
};

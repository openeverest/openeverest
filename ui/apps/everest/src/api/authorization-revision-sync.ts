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

import {
  updateAuthorizationReviewRevision,
  type AuthorizationRevisionChangeSource,
} from './authorization-revision-source';
import {
  getAuthToken,
  renewSession,
  subscribeAuthorizationCredential,
  subscribeAuthorizationSession,
} from './session-token';

const AUTHORIZATION_REVISION_HEADER = 'everest-authz-revision';
const SNAPSHOT_INTERVAL_MS = 30_000;
const AUTHORIZATION_SNAPSHOT_URL = '/v1/authorization/revision';
const LEGACY_SNAPSHOT_URL = '/v1/whoami';

interface RevisionSnapshotRequest {
  token: string;
  controller: AbortController;
  promise: Promise<void>;
}

let started = false;
let lastRevisionActivityAt = 0;
let snapshotEtag: string | null = null;
let snapshotUrl = AUTHORIZATION_SNAPSHOT_URL;
let snapshotTimer: ReturnType<typeof setTimeout> | undefined;
let snapshotRequest: RevisionSnapshotRequest | null = null;
let unsubscribeCredential: (() => void) | undefined;
let unsubscribeSession: (() => void) | undefined;

const isVisibleAndOnline = () =>
  typeof document !== 'undefined' &&
  !document.hidden &&
  navigator.onLine !== false;

export const observeAuthorizationRevisionHeader = (revision: string) => {
  lastRevisionActivityAt = Date.now();
  updateAuthorizationReviewRevision(revision, 'http-response');
  scheduleSnapshot();
};

const observeSnapshotRevision = (
  revision: string | undefined,
  source: AuthorizationRevisionChangeSource
) => {
  lastRevisionActivityAt = Date.now();
  updateAuthorizationReviewRevision(revision, source);
};

const readRevision = async (
  response: Response
): Promise<string | undefined> => {
  const revision = response.headers.get(AUTHORIZATION_REVISION_HEADER);
  if (revision) {
    return revision;
  }
  if (!response.headers.get('content-type')?.includes('application/json')) {
    return undefined;
  }
  const data: unknown = await response.json();
  if (
    typeof data === 'object' &&
    data !== null &&
    'revision' in data &&
    typeof data.revision === 'string'
  ) {
    return data.revision;
  }
  return undefined;
};

const refreshAuthorizationRevision = async () => {
  if (!started || !isVisibleAndOnline()) {
    return;
  }
  const token = getAuthToken();
  if (!token) {
    return;
  }
  if (snapshotRequest?.token === token) {
    return snapshotRequest.promise;
  }
  snapshotRequest?.controller.abort();
  const controller = new AbortController();
  const request: RevisionSnapshotRequest = {
    token,
    controller,
    promise: Promise.resolve(),
  };
  request.promise = (async () => {
    try {
      let response = await fetch(snapshotUrl, {
        headers: {
          Authorization: `Bearer ${token}`,
          ...(snapshotEtag ? { 'If-None-Match': snapshotEtag } : {}),
        },
        signal: controller.signal,
      });
      if (response.status === 401) {
        await renewSession(token);
        return;
      }
      if (
        snapshotUrl === AUTHORIZATION_SNAPSHOT_URL &&
        response.status === 404
      ) {
        snapshotUrl = LEGACY_SNAPSHOT_URL;
        snapshotEtag = null;
        response = await fetch(snapshotUrl, {
          headers: { Authorization: `Bearer ${token}` },
          signal: controller.signal,
        });
        if (response.status === 401) {
          await renewSession(token);
          return;
        }
      }
      if (response.status === 304) {
        lastRevisionActivityAt = Date.now();
        return;
      }
      if (!response.ok) {
        lastRevisionActivityAt = Date.now();
        return;
      }
      snapshotEtag = response.headers.get('ETag');
      const revision = await readRevision(response);
      observeSnapshotRevision(revision, 'snapshot');
    } catch (error) {
      if (!controller.signal.aborted) {
        lastRevisionActivityAt = Date.now();
        throw error;
      }
    } finally {
      if (snapshotRequest === request) {
        snapshotRequest = null;
      }
      scheduleSnapshot();
    }
  })();
  snapshotRequest = request;
  return request.promise;
};

const runSnapshotRefresh = () => {
  void refreshAuthorizationRevision().catch((error) => {
    const reportError = globalThis.reportError;
    if (typeof reportError === 'function') {
      reportError(error);
    }
  });
};

export const refreshAuthorizationRevisionSnapshot = runSnapshotRefresh;

function scheduleSnapshot() {
  if (!started) {
    return;
  }
  if (snapshotTimer !== undefined) {
    clearTimeout(snapshotTimer);
  }
  const delay = Math.max(
    0,
    SNAPSHOT_INTERVAL_MS - (Date.now() - lastRevisionActivityAt)
  );
  snapshotTimer = setTimeout(runSnapshotRefresh, delay);
}

const handleVisibilityChange = () => {
  if (!document.hidden) {
    runSnapshotRefresh();
  }
};

const handleOnline = () => runSnapshotRefresh();
const handleAuthorizationSessionChange = () => {
  snapshotEtag = null;
  snapshotRequest?.controller.abort();
  runSnapshotRefresh();
};

export const startAuthorizationRevisionSync = () => {
  if (started) {
    return;
  }
  started = true;
  snapshotEtag = null;
  snapshotUrl = AUTHORIZATION_SNAPSHOT_URL;
  lastRevisionActivityAt = Date.now();
  unsubscribeCredential = subscribeAuthorizationCredential(runSnapshotRefresh);
  unsubscribeSession = subscribeAuthorizationSession(
    handleAuthorizationSessionChange
  );
  document.addEventListener('visibilitychange', handleVisibilityChange);
  window.addEventListener('online', handleOnline);
  runSnapshotRefresh();
  scheduleSnapshot();
};

export const stopAuthorizationRevisionSync = () => {
  started = false;
  snapshotRequest?.controller.abort();
  snapshotRequest = null;
  if (snapshotTimer !== undefined) {
    clearTimeout(snapshotTimer);
    snapshotTimer = undefined;
  }
  document.removeEventListener('visibilitychange', handleVisibilityChange);
  window.removeEventListener('online', handleOnline);
  unsubscribeCredential?.();
  unsubscribeCredential = undefined;
  unsubscribeSession?.();
  unsubscribeSession = undefined;
};

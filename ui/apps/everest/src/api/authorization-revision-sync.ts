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
  getAuthorizationRevisionSnapshot,
  invalidateAuthorizationReviews,
  resetAuthorizationRevision,
  updateAuthorizationReviewRevision,
  type AuthorizationRevisionChangeSource,
} from './authorization-revision-source';
import {
  getAuthorizationLifecycleVersion,
  getAuthToken,
  renewSession,
  subscribeAuthorizationCredential,
  subscribeAuthorizationSession,
} from './session-token';

const AUTHORIZATION_REVISION_HEADER = 'everest-authz-revision';
const SNAPSHOT_INTERVAL_MS = 30_000;
const AUTHORIZATION_SNAPSHOT_URL = '/v1/authorization/revision';

interface RevisionSnapshotRequest {
  token: string;
  lifecycleVersion: number;
  controller: AbortController;
  promise: Promise<void>;
}

let started = false;
let lastRevisionActivityAt = 0;
let snapshotEtag: string | null = null;
let snapshotTimer: ReturnType<typeof setTimeout> | undefined;
let snapshotRequest: RevisionSnapshotRequest | null = null;
let unsubscribeCredential: (() => void) | undefined;
let unsubscribeSession: (() => void) | undefined;

const isVisibleAndOnline = () =>
  typeof document !== 'undefined' &&
  !document.hidden &&
  navigator.onLine !== false;

export const observeAuthorizationRevisionHeader = (
  revision: string,
  sentAtRevisionVersion?: number
) => {
  lastRevisionActivityAt = Date.now();
  updateAuthorizationReviewRevision(
    revision,
    'http-response',
    sentAtRevisionVersion
  );
  scheduleSnapshot();
};

const observeSnapshotRevision = (
  revision: string | undefined,
  source: AuthorizationRevisionChangeSource,
  sentAtRevisionVersion: number
) => {
  lastRevisionActivityAt = Date.now();
  updateAuthorizationReviewRevision(revision, source, sentAtRevisionVersion);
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
  const lifecycleVersion = getAuthorizationLifecycleVersion();
  if (
    snapshotRequest?.token === token &&
    snapshotRequest.lifecycleVersion === lifecycleVersion
  ) {
    return snapshotRequest.promise;
  }
  snapshotRequest?.controller.abort();
  const controller = new AbortController();
  const { revisionVersion: sentAtRevisionVersion } =
    getAuthorizationRevisionSnapshot();
  const request: RevisionSnapshotRequest = {
    token,
    lifecycleVersion,
    controller,
    promise: Promise.resolve(),
  };
  request.promise = (async () => {
    try {
      const response = await fetch(AUTHORIZATION_SNAPSHOT_URL, {
        headers: {
          Authorization: `Bearer ${token}`,
          ...(snapshotEtag ? { 'If-None-Match': snapshotEtag } : {}),
        },
        signal: controller.signal,
      });
      if (
        !started ||
        snapshotRequest !== request ||
        getAuthorizationLifecycleVersion() !== request.lifecycleVersion ||
        getAuthToken() !== request.token
      ) {
        return;
      }
      if (response.status === 401) {
        await renewSession(token);
        return;
      }
      if (response.status === 304) {
        lastRevisionActivityAt = Date.now();
        invalidateAuthorizationReviews('periodic');
        return;
      }
      if (!response.ok) {
        lastRevisionActivityAt = Date.now();
        return;
      }
      snapshotEtag = response.headers.get('ETag');
      const revision = await readRevision(response);
      if (
        getAuthorizationLifecycleVersion() !== request.lifecycleVersion ||
        getAuthToken() !== request.token
      ) {
        return;
      }
      observeSnapshotRevision(revision, 'snapshot', sentAtRevisionVersion);
      invalidateAuthorizationReviews('periodic');
    } catch (error) {
      if (!controller.signal.aborted) {
        lastRevisionActivityAt = Date.now();
        throw error;
      }
    } finally {
      if (snapshotRequest === request) {
        snapshotRequest = null;
        scheduleSnapshot();
      }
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

export const observeAuthorizationReviewActivity = () => {
  lastRevisionActivityAt = Date.now();
  scheduleSnapshot();
};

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
  resetAuthorizationRevision('session');
  runSnapshotRefresh();
};

export const startAuthorizationRevisionSync = () => {
  if (started) {
    return;
  }
  started = true;
  snapshotEtag = null;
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

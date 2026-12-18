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
  getAccessToken as readAccessToken,
  getAccessTokenExpiry as readAccessTokenExpiry,
  getAuthToken as readAuthToken,
  getAuthorizationLifecycleVersion as readAuthorizationLifecycleVersion,
  getAuthorizationSessionGeneration as syncAuthorizationSessionGeneration,
  isAuthorizationLifecycleCurrent as checkAuthorizationLifecycleCurrent,
  readAuthorizationSessionGeneration as readSessionGeneration,
  refreshSession as refreshStoredSession,
  renewSession as renewStoredSession,
  setSsoTokenRefresher as configureSsoTokenRefresher,
  subscribeAuthorizationCredential as subscribeCredential,
  subscribeAuthorizationSession as subscribeSession,
} from './session-token-store';

export const getAuthorizationLifecycleVersion = () =>
  readAuthorizationLifecycleVersion();

export const isAuthorizationLifecycleCurrent = (version: number) =>
  checkAuthorizationLifecycleCurrent(version);

export const getAccessToken = () => readAccessToken();

export const getAccessTokenExpiry = () => readAccessTokenExpiry();

export const getAuthToken = () => readAuthToken();

export const getAuthorizationSessionGeneration = () =>
  syncAuthorizationSessionGeneration();

export const readAuthorizationSessionGeneration = () => readSessionGeneration();

export const subscribeAuthorizationSession = (
  subscriber: (generation: number) => void
) => subscribeSession(subscriber);

export const subscribeAuthorizationCredential = (subscriber: () => void) =>
  subscribeCredential(subscriber);

export const refreshSession = () => refreshStoredSession();

export const setSsoTokenRefresher = (
  refresher: (() => Promise<string | null>) | null
) => configureSsoTokenRefresher(refresher);

export const renewSession = (rejectedToken?: string) =>
  renewStoredSession(rejectedToken);

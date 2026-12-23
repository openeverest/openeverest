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
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  ReactNode,
} from 'react';
import AuthContext from 'contexts/auth/auth.context';
import {
  getAuthorizationRevisionSnapshot,
  subscribeAuthorizationRevision,
} from 'api/authorization-revision-source';
import { useClusterName } from 'hooks/api/useClusterName';
import { useOperationReviews } from 'hooks/api/self-access-reviews';
import type { OperationReviewRequest } from 'api/self-access-reviews';
import {
  readAuthorizationSessionGeneration,
  subscribeAuthorizationSession,
} from 'api/session-token';
import { loadPluginDescriptors, loadPluginRegistration } from './plugin-loader';
import type {
  PluginContextValue,
  PluginDescriptor,
  PluginRegistration,
} from './plugins.context.types';

type DescriptorState =
  | {
      status: 'loading';
      clusterName: string;
      authorizationSession: number;
      descriptors: PluginDescriptor[];
    }
  | {
      status: 'ready';
      clusterName: string;
      authorizationSession: number;
      descriptors: PluginDescriptor[];
    }
  | {
      status: 'error';
      clusterName: string;
      authorizationSession: number;
      descriptors: PluginDescriptor[];
    };

const PluginContext = createContext<PluginContextValue>({
  plugins: [],
  loading: true,
});

export const usePlugins = () => useContext(PluginContext);

export const PluginProvider = ({ children }: { children: ReactNode }) => {
  const { authStatus } = useContext(AuthContext);
  const clusterName = useClusterName();
  const authorizationSession = useSyncExternalStore(
    subscribeAuthorizationSession,
    readAuthorizationSessionGeneration,
    readAuthorizationSessionGeneration
  );
  const authorizationRevision = useSyncExternalStore(
    subscribeAuthorizationRevision,
    getAuthorizationRevisionSnapshot,
    getAuthorizationRevisionSnapshot
  );
  const [descriptorState, setDescriptorState] = useState<DescriptorState>({
    status: 'loading',
    clusterName,
    authorizationSession,
    descriptors: [],
  });
  const [plugins, setPlugins] = useState<PluginRegistration[]>([]);
  const [loadingRegistrations, setLoadingRegistrations] = useState(false);
  const registrationCache = useRef(new Map<string, PluginRegistration>());
  const descriptorIdentity = useRef({
    authStatus,
    clusterName,
    authorizationSession,
  });

  useEffect(() => {
    const identityChanged =
      descriptorIdentity.current.authStatus !== authStatus ||
      descriptorIdentity.current.clusterName !== clusterName ||
      descriptorIdentity.current.authorizationSession !== authorizationSession;
    descriptorIdentity.current = {
      authStatus,
      clusterName,
      authorizationSession,
    };

    if (authStatus !== 'loggedIn') {
      registrationCache.current.clear();
      setPlugins([]);
      setLoadingRegistrations(false);
      setDescriptorState({
        status: 'ready',
        clusterName,
        authorizationSession,
        descriptors: [],
      });
      return;
    }

    if (identityChanged) {
      registrationCache.current.clear();
      setPlugins([]);
      setLoadingRegistrations(false);
      setDescriptorState({
        status: 'loading',
        clusterName,
        authorizationSession,
        descriptors: [],
      });
    }

    let cancelled = false;

    void loadPluginDescriptors(clusterName)
      .then((descriptors) => {
        if (!cancelled) {
          setDescriptorState({
            status: 'ready',
            clusterName,
            authorizationSession,
            descriptors,
          });
        }
      })
      .catch((error: unknown) => {
        if (!cancelled) {
          setDescriptorState({
            status: 'error',
            clusterName,
            authorizationSession,
            descriptors: [],
          });
          // eslint-disable-next-line no-console
          console.error('[plugins] Failed to load plugin descriptors:', error);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [
    authStatus,
    authorizationRevision.version,
    authorizationSession,
    clusterName,
  ]);

  const descriptors = useMemo(
    () =>
      descriptorState.clusterName === clusterName &&
      descriptorState.authorizationSession === authorizationSession
        ? descriptorState.descriptors
        : [],
    [authorizationSession, clusterName, descriptorState]
  );
  const reviewRequests = useMemo<OperationReviewRequest[]>(
    () =>
      descriptors.map((descriptor) => ({
        operation: 'usePlugin',
        params: {
          cluster: clusterName,
          name: descriptor.name,
        },
      })),
    [clusterName, descriptors]
  );
  const reviews = useOperationReviews(reviewRequests, {
    enabled:
      authStatus === 'loggedIn' &&
      descriptorState.status === 'ready' &&
      reviewRequests.length > 0,
  });
  const allowedDescriptorState = descriptors
    .map((_, index) => {
      const review = reviews[index];
      return review?.isAllowed === true && review.error === undefined
        ? '1'
        : '0';
    })
    .join('');
  const allowedDescriptors = useMemo(
    () =>
      descriptors.filter((_, index) => allowedDescriptorState[index] === '1'),
    [allowedDescriptorState, descriptors]
  );

  useEffect(() => {
    let cancelled = false;
    const currentPlugins = allowedDescriptors.flatMap((descriptor) => {
      const registration = registrationCache.current.get(
        `${clusterName}:${descriptor.name}:${descriptor.bundleUrl}`
      );
      return registration ? [registration] : [];
    });
    setPlugins(currentPlugins);
    const pendingDescriptors = allowedDescriptors.filter(
      (descriptor) =>
        !registrationCache.current.has(
          `${clusterName}:${descriptor.name}:${descriptor.bundleUrl}`
        )
    );

    if (pendingDescriptors.length === 0) {
      setLoadingRegistrations(false);
      return () => {
        cancelled = true;
      };
    }

    setLoadingRegistrations(true);
    void Promise.all(
      pendingDescriptors.map(async (descriptor) => {
        try {
          const registration = await loadPluginRegistration(
            clusterName,
            descriptor
          );
          if (registration && !cancelled) {
            registrationCache.current.set(
              `${clusterName}:${descriptor.name}:${descriptor.bundleUrl}`,
              registration
            );
          }
        } catch (error) {
          if (!cancelled) {
            // eslint-disable-next-line no-console
            console.error(
              `[plugins] Failed to load plugin "${descriptor.name}":`,
              error
            );
          }
        }
      })
    ).finally(() => {
      if (cancelled) {
        return;
      }
      setPlugins(
        allowedDescriptors.flatMap((descriptor) => {
          const registration = registrationCache.current.get(
            `${clusterName}:${descriptor.name}:${descriptor.bundleUrl}`
          );
          return registration ? [registration] : [];
        })
      );
      setLoadingRegistrations(false);
    });

    return () => {
      cancelled = true;
    };
  }, [allowedDescriptors, clusterName]);

  const allowedNames = new Set(
    allowedDescriptors.map((descriptor) => descriptor.name)
  );
  const visiblePlugins =
    authStatus === 'loggedIn'
      ? plugins.filter((plugin) => allowedNames.has(plugin.name))
      : [];
  const loading =
    descriptorState.clusterName !== clusterName ||
    descriptorState.authorizationSession !== authorizationSession ||
    descriptorState.status === 'loading' ||
    reviews.some((review) => review.isLoading) ||
    loadingRegistrations;

  return (
    <PluginContext.Provider value={{ plugins: visiblePlugins, loading }}>
      {children}
    </PluginContext.Provider>
  );
};

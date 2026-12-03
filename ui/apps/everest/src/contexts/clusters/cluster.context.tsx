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

import { Alert, Box } from '@mui/material';
import LoadingPageSkeleton from 'components/loading-page-skeleton/LoadingPageSkeleton';
import { useClusters } from 'hooks/api/clusters/useClusters';
import AuthContext from 'contexts/auth/auth.context';
import { ReactNode, useCallback, useContext, useMemo, useState } from 'react';
import { ClusterContext, ClusterSelectionContext } from './cluster';
import { SELECTED_CLUSTER_STORAGE_KEY } from './cluster.constants';
import { Messages } from './cluster.messages';

export const ClusterProvider = ({ children }: { children: ReactNode }) => {
  const { authStatus } = useContext(AuthContext);
  const [storedCluster, setStoredCluster] = useState(() =>
    localStorage.getItem(SELECTED_CLUSTER_STORAGE_KEY)
  );
  const { data, error, isPending } = useClusters(authStatus === 'loggedIn');

  const clusters = useMemo(
    () => data?.items.map((cluster) => cluster.name) ?? [],
    [data]
  );
  // The first cluster is the local one, so a stale or missing choice lands there.
  const clusterName =
    authStatus === 'loggedIn'
      ? storedCluster && clusters.includes(storedCluster)
        ? storedCluster
        : (clusters[0] ?? '')
      : '';

  const selectCluster = useCallback((name: string) => {
    localStorage.setItem(SELECTED_CLUSTER_STORAGE_KEY, name);
    setStoredCluster(name);
  }, []);
  const selection = useMemo(
    () => ({ clusters, selectCluster }),
    [clusters, selectCluster]
  );

  if (authStatus === 'loggedIn' && isPending) {
    return <LoadingPageSkeleton />;
  }

  if (authStatus === 'loggedIn' && (error || !clusterName)) {
    return (
      <Box sx={{ p: 3 }}>
        <Alert severity="error">{Messages.noCluster}</Alert>
      </Box>
    );
  }

  return (
    <ClusterContext.Provider value={clusterName}>
      <ClusterSelectionContext.Provider value={selection}>
        {children}
      </ClusterSelectionContext.Provider>
    </ClusterContext.Provider>
  );
};

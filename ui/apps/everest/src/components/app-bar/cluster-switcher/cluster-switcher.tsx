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

import { Add } from '@mui/icons-material';
import { Box, Typography } from '@mui/material';
import { SearchableSelect } from '@percona/ui-lib';
import { useClusterName } from 'hooks/api/useClusterName';
import { useClusterSelection } from 'hooks/api/useClusterSelection';
import { useRBACPermissions } from 'hooks/rbac';
import { RegisterClusterDialog } from 'pages/settings/clusters/register-cluster-dialog/register-cluster-dialog';
import { useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Messages } from './cluster-switcher.messages';

export const ClusterSwitcher = () => {
  const cluster = useClusterName();
  const { clusters, selectCluster } = useClusterSelection();
  const { canCreate: canRegisterCluster } = useRBACPermissions('clusters');
  const [isRegistering, setIsRegistering] = useState(false);
  const navigate = useNavigate();
  const localCluster = clusters[0];
  const orderedClusters = useMemo(
    () =>
      [...clusters].sort((left, right) => {
        if (left === localCluster) {
          return -1;
        }
        if (right === localCluster) {
          return 1;
        }
        return left.localeCompare(right);
      }),
    [clusters, localCluster]
  );

  if (!clusters.length) {
    return null;
  }

  const handleChange = (name: string) => {
    selectCluster(name);
    navigate('/');
  };

  return (
    <>
      <SearchableSelect
        value={cluster}
        options={orderedClusters}
        getOptionLabel={(name) => name}
        isOptionEqualToValue={(option, selected) => option === selected}
        onChange={handleChange}
        label={Messages.label}
        noOptionsText={Messages.noOptions}
        renderOptionContent={(name) => (
          <Box sx={{ display: 'flex', alignItems: 'baseline', gap: 1 }}>
            <Box component="span">{name}</Box>
            {name === localCluster && (
              <Typography variant="caption" color="text.secondary">
                {Messages.local}
              </Typography>
            )}
          </Box>
        )}
        action={
          canRegisterCluster
            ? {
                label: Messages.registerCluster,
                icon: <Add fontSize="small" />,
                onSelect: () => setIsRegistering(true),
              }
            : undefined
        }
        dataTestId="cluster-switcher"
        sx={{ mr: 2, minWidth: 180 }}
      />
      {isRegistering && (
        <RegisterClusterDialog onClose={() => setIsRegistering(false)} />
      )}
    </>
  );
};

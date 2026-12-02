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

import { MenuItem, Select } from '@mui/material';
import { useClusterName } from 'hooks/api/useClusterName';
import { useClusterSelection } from 'hooks/api/useClusterSelection';
import { useNavigate } from 'react-router-dom';
import { Messages } from './cluster-switcher.messages';

export const ClusterSwitcher = () => {
  const cluster = useClusterName();
  const { clusters, selectCluster } = useClusterSelection();
  const navigate = useNavigate();

  if (clusters.length < 2) {
    return null;
  }

  // Pages of the previous cluster don't exist in the next one, so start from the top.
  const handleChange = (name: string) => {
    selectCluster(name);
    navigate('/');
  };

  return (
    <Select
      size="small"
      value={cluster}
      onChange={(event) => handleChange(event.target.value)}
      inputProps={{ 'aria-label': Messages.label }}
      data-testid="cluster-switcher"
      sx={{ mr: 2, color: 'text.primary', minWidth: 140 }}
    >
      {clusters.map((name) => (
        <MenuItem key={name} value={name}>
          {name}
        </MenuItem>
      ))}
    </Select>
  );
};

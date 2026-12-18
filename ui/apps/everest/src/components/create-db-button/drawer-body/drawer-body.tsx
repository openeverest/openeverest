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

import { Box, ButtonBase } from '@mui/material';
import { useNavigate } from 'react-router-dom';
import {
  ProviderIdentity,
  resolveProviderDisplay,
} from 'components/provider-identity';
import { useExtensionCatalog } from 'hooks/api/extension-catalog';
import { usePrefetchPresets } from 'hooks/api/instance-presets';
import { useCreateInstancePreflight } from 'hooks/api/self-access-reviews/useCreateInstancePreflight';
import type { DrawerBodyProps } from './drawer-body.types';
import { listSx, rowSx } from './drawer-body.constants';

export const DrawerBody = ({ providers, onClose }: DrawerBodyProps) => {
  const { getProviderMeta } = useExtensionCatalog();
  const prefetchPresets = usePrefetchPresets();
  const navigate = useNavigate();
  const { preflight, isPreflighting } = useCreateInstancePreflight();

  return (
    <Box role="list" sx={listSx}>
      {providers.map((provider) => {
        const { name, label, meta } = resolveProviderDisplay(
          provider,
          getProviderMeta
        );
        return (
          <Box role="listitem" key={name}>
            <Box
              data-testid={`add-db-cluster-button-${name}`}
              component={ButtonBase}
              disabled={isPreflighting}
              onClick={() =>
                preflight(() => {
                  onClose();
                  navigate('/databases/new', {
                    state: { selectedDbProvider: provider },
                  });
                })
              }
              onMouseEnter={() => prefetchPresets(provider)}
              onFocus={() => prefetchPresets(provider)}
              sx={rowSx}
            >
              <ProviderIdentity label={label} meta={meta} ellipsis />
            </Box>
          </Box>
        );
      })}
    </Box>
  );
};

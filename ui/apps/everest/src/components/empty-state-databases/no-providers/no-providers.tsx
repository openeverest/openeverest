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

import { Box, Button, Typography } from '@mui/material';
import ArrowForwardIcon from '@mui/icons-material/ArrowForward';
import OpenInNewIcon from '@mui/icons-material/OpenInNew';
import { Link } from 'react-router-dom';
import { usePlugins } from 'contexts/plugins';
import { useOperationReview } from 'hooks/api/self-access-reviews';
import { useClusterName } from 'hooks/api/useClusterName';
import { Messages } from '../messages';
import {
  actionsSx,
  INSTALL_PROVIDERS_DOCS_URL,
} from './no-providers.constants';

// Shown when no provider is installed. It needs nothing beyond core: the
// install guidance is static, and the catalogs plugins declare come from the
// plugin list, without loading any plugin. Who may install extensions is the
// question Plugin Hub asks too: createPlugin on every plugin of the cluster.
export const NoProviders = () => {
  const cluster = useClusterName();
  const { extensionCatalogs } = usePlugins();
  const installReview = useOperationReview({
    operation: 'createPlugin',
    params: { cluster },
  });
  const canInstall = installReview.scope === 'all';
  const hasActions = canInstall || extensionCatalogs.length > 0;

  return (
    <>
      <Typography variant="h5" sx={{ mb: 0.5 }}>
        {Messages.noProvidersTitle}
      </Typography>
      <Typography color="text.secondary" textAlign="center">
        {Messages.noProvidersBody}
      </Typography>
      {/* The next step and its buttons appear together, once the review has
          answered, so no button moves under the pointer. */}
      {!installReview.isLoading && (
        <>
          <Typography
            color="text.secondary"
            textAlign="center"
            data-testid="no-providers-next-step"
          >
            {canInstall ? Messages.installProvider : Messages.askAdminToInstall}
          </Typography>
          {hasActions && (
            <Box sx={actionsSx} data-testid="no-providers-actions">
              {canInstall && (
                <Button
                  variant="contained"
                  href={INSTALL_PROVIDERS_DOCS_URL}
                  target="_blank"
                  rel="noopener noreferrer"
                  endIcon={<OpenInNewIcon />}
                  data-testid="install-provider-docs-button"
                >
                  {Messages.howToInstall}
                </Button>
              )}
              {extensionCatalogs.map((catalog) => (
                <Button
                  key={catalog.to}
                  variant="outlined"
                  component={Link}
                  to={catalog.to}
                  endIcon={<ArrowForwardIcon />}
                  data-testid={`extension-catalog-link-${catalog.pluginName}`}
                >
                  {Messages.browseCatalog(catalog.label)}
                </Button>
              ))}
            </Box>
          )}
        </>
      )}
    </>
  );
};

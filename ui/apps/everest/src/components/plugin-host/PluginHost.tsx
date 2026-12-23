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

import { useParams } from 'react-router-dom';
import { usePlugins } from 'contexts/plugins';
import type { RouteExtension } from '@openeverest/plugin-sdk';
import { Box, Typography } from '@mui/material';
import PluginErrorBoundary from './PluginErrorBoundary';
import { Messages } from './plugin-host.messages';

const PluginHost = () => {
  const { pluginName, '*': subPath } = useParams();
  const { plugins, loading } = usePlugins();
  const plugin = plugins.find((candidate) => candidate.name === pluginName);

  if (loading && !plugin) {
    return <Typography>{Messages.loading}</Typography>;
  }

  if (!plugin) {
    return (
      <Box>
        <Typography variant="h5">{Messages.unavailable}</Typography>
        <Typography
          sx={{
            color: 'text.secondary',
          }}
        >
          {Messages.unavailableDescription}
        </Typography>
      </Box>
    );
  }
  // Find the first route extension with a component
  const routeExtension = plugin.extensions.find(
    (ext): ext is RouteExtension => ext.type === 'route'
  );
  if (!routeExtension?.component) {
    return (
      <Box>
        <Typography variant="h5">{plugin.name}</Typography>
        <Typography
          sx={{
            color: 'text.secondary',
          }}
        >
          {Messages.noRoute}
        </Typography>
      </Box>
    );
  }
  const PluginComponent = routeExtension.component;
  return (
    <PluginErrorBoundary pluginName={pluginName ?? ''}>
      <PluginComponent pluginName={pluginName ?? ''} subPath={subPath} />
    </PluginErrorBoundary>
  );
};
export default PluginHost;

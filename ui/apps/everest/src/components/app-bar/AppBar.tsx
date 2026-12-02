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

import { useContext } from 'react';
import { Box, IconButton, AppBar as MuiAppBar, Toolbar } from '@mui/material';
import KeyboardDoubleArrowRightIcon from '@mui/icons-material/KeyboardDoubleArrowRight';
import { EverestHorizontalIcon } from '@percona/ui-lib';
import { Link } from 'react-router-dom';
import { DrawerContext } from 'contexts/drawer/drawer.context';
import { ClusterSwitcher } from './cluster-switcher/cluster-switcher';
import AppBarHelpIcon from './help-icon/HelpIcon';
import AppBarUserIcon from './user-icon/UserIcon';

export const AppBar = () => {
  const { activeBreakpoint, toggleOpen } = useContext(DrawerContext);

  return (
    <Box>
      <MuiAppBar
        position="fixed"
        sx={(theme) => ({
          ...(activeBreakpoint !== 'mobile' && {
            zIndex: theme.zIndex.drawer + 1,
          }),
        })}
      >
        <Toolbar>
          {activeBreakpoint === 'mobile' && (
            <IconButton
              color="inherit"
              aria-label="open drawer"
              onClick={toggleOpen}
              edge="start"
              sx={{ mr: 2 }}
            >
              <KeyboardDoubleArrowRightIcon />
            </IconButton>
          )}
          <Link to="/">
            <EverestHorizontalIcon sx={{ height: '32px', width: 'auto' }} />
          </Link>
          <Box sx={{ ml: 'auto', display: 'flex', alignItems: 'center' }}>
            <ClusterSwitcher />
            <AppBarHelpIcon />
            <AppBarUserIcon />
          </Box>
        </Toolbar>
      </MuiAppBar>
    </Box>
  );
};

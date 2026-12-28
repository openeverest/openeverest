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

import { Avatar, Typography } from '@mui/material';
import type { ProviderIdentityProps } from './provider-identity.types';
import { providerInitial } from './provider-identity.utils';

const avatarSx = {
  width: 36,
  height: 36,
  flexShrink: 0,
  fontSize: '1rem',
  textTransform: 'uppercase',
  color: (theme: { palette: { text: { primary: string } } }) =>
    theme.palette.text.primary,
};

const ellipsisLabelSx = {
  flexGrow: 1,
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
};

// Presentational atom that renders a provider's identity: its icon, or the
// first letter of its label without one, and the label. Composed by the
// CreateDbButton drawer rows.
export const ProviderIdentity = ({
  label,
  icon,
  ellipsis = false,
}: ProviderIdentityProps) => {
  return (
    <>
      <Avatar
        src={icon}
        alt=""
        variant="rounded"
        sx={{
          ...avatarSx,
          bgcolor: icon ? 'transparent' : 'action.selected',
        }}
      >
        {providerInitial(label)}
      </Avatar>
      <Typography
        sx={ellipsis ? ellipsisLabelSx : { flexGrow: 1, textAlign: 'left' }}
      >
        {label}
      </Typography>
    </>
  );
};

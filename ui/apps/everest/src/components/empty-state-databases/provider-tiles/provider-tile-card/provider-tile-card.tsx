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

import { useState } from 'react';
import { Avatar, Box, Card, CardContent, Typography } from '@mui/material';
import { providerInitial } from 'components/provider-identity';
import type { ProviderTileCardProps } from './provider-tile-card.types';
import {
  bodyAnchorSx,
  cardActionAreaSx,
  cardContentSx,
  cardFooterEndSx,
  cardHeaderSx,
  descriptionFullSx,
  descriptionSx,
  expandedSx,
  headerAvatarSx,
  installedCardSx,
} from '../provider-tiles.constants';
import { TileActionArea } from '../tile-action-area';

export const ProviderTileCard = ({
  testId,
  label,
  description,
  icon,
  link,
  footer,
  onActivate,
}: ProviderTileCardProps) => {
  const [active, setActive] = useState(false);

  const activate = () => {
    setActive(true);
    onActivate?.();
  };

  // Provider version (issue #3051) is intentionally not shown: it isn't
  // meaningful when picking a provider and only adds noise.
  const renderTail = (expanded: boolean) => (
    <>
      <CardContent sx={cardContentSx}>
        <Typography variant="sectionHeading" noWrap>
          {label}
        </Typography>
        {description && (
          <Typography
            variant="body2"
            sx={expanded ? descriptionFullSx : descriptionSx}
          >
            {description}
          </Typography>
        )}
      </CardContent>
      <Box sx={cardFooterEndSx}>{footer}</Box>
    </>
  );

  const content = (
    <>
      <Box sx={cardHeaderSx}>
        <Avatar
          src={icon}
          alt=""
          variant="rounded"
          sx={{
            ...headerAvatarSx,
            bgcolor: icon ? 'transparent' : 'action.selected',
          }}
        >
          {providerInitial(label)}
        </Avatar>
      </Box>
      <Box sx={bodyAnchorSx}>
        {renderTail(false)}
        {/* Extension overlay, revealed on hover/focus. aria-hidden: the real
            tail already conveys the content. */}
        {active && (
          <Box sx={expandedSx} aria-hidden="true">
            {renderTail(true)}
          </Box>
        )}
      </Box>
    </>
  );

  return (
    <Card
      elevation={0}
      sx={installedCardSx}
      onMouseEnter={activate}
      onMouseLeave={() => setActive(false)}
      onFocus={activate}
      onBlur={() => setActive(false)}
    >
      <TileActionArea link={link} testId={testId} sx={cardActionAreaSx}>
        {content}
      </TileActionArea>
    </Card>
  );
};

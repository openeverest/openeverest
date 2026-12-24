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

import { Typography } from '@mui/material';
import { GroupDescriptionProps } from './group-description.types';

// Caption under a group's label, used by every group wrapper so a static or
// mode-aware description is visible whichever `groupType` the schema chose.
export const GroupDescription = ({ description }: GroupDescriptionProps) => (
  <Typography variant="caption" sx={{ color: 'text.secondary' }}>
    {description}
  </Typography>
);

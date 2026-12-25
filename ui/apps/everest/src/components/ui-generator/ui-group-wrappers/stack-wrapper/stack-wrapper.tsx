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

import { Stack } from '@mui/material';
import { GroupDescription } from '../group-description';
import { StackWrapperProps } from './stack-wrapper.types';

const StackWrapper = ({ children, description }: StackWrapperProps) => {
  const row = (
    <Stack
      direction="row"
      spacing={2}
      sx={{
        alignItems: 'flex-start',
        width: '100%',
        flexWrap: 'nowrap',
        '> *': { flex: '1 1 0', minWidth: 0 },
      }}
    >
      {children}
    </Stack>
  );

  if (!description) {
    return row;
  }

  return (
    <Stack spacing={1} sx={{ width: '100%' }}>
      <GroupDescription description={description} />
      {row}
    </Stack>
  );
};

export default StackWrapper;

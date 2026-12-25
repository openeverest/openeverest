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

import RefreshIcon from '@mui/icons-material/Refresh';
import { Alert, Button, Typography } from '@mui/material';
import { InstanceConflictError } from 'hooks/api/db-instances/instance-conflict-error';
import { Messages } from './instance-conflict-alert.messages';
import type { InstanceConflictAlertProps } from './instance-conflict-alert.types';

export const InstanceConflictAlert = ({
  error,
  getFieldLabels = () => [],
  onLoadLatest,
}: InstanceConflictAlertProps) => {
  if (!(error instanceof InstanceConflictError)) {
    return null;
  }
  return (
    <Alert severity="error" sx={{ mb: 2 }} data-testid="instance-conflict">
      <Typography variant="subtitle2">{Messages.title}</Typography>
      <Typography variant="body2">
        {Messages.changed(getFieldLabels(error.paths))} {Messages.loadHint}
      </Typography>
      <Button
        size="small"
        color="inherit"
        startIcon={<RefreshIcon />}
        onClick={() => onLoadLatest(error.latest)}
        sx={{
          mt: 1,
          ml: -0.5,
          fontWeight: 600,
          textDecoration: 'underline',
          '&:hover': { textDecoration: 'underline' },
        }}
      >
        {Messages.loadLatest}
      </Button>
    </Alert>
  );
};

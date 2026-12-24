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

import { Alert, List, ListItem, Typography } from '@mui/material';
import { Messages } from './authorization-form-error.messages';

interface AuthorizationErrorAlertProps {
  messages: string[];
  title?: string;
}

export const AuthorizationErrorAlert = ({
  messages,
  title = Messages.authorizationErrorTitle,
}: AuthorizationErrorAlertProps) => {
  if (messages.length === 0) {
    return null;
  }
  return (
    <Alert severity="error" sx={{ mb: 2 }}>
      <Typography variant="subtitle2">{title}</Typography>
      <List dense disablePadding>
        {messages.map((message) => (
          <ListItem key={message} sx={{ display: 'list-item', ml: 2 }}>
            {message}
          </ListItem>
        ))}
      </List>
    </Alert>
  );
};

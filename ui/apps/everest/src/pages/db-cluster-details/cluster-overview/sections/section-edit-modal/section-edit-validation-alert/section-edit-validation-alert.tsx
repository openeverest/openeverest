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

import { useEffect, useRef } from 'react';
import { Alert, Box, List, ListItem, Typography } from '@mui/material';
import { useFormContext } from 'react-hook-form';
import { Messages } from './section-edit-validation-alert.messages';
import type { SectionEditValidationAlertProps } from './section-edit-validation-alert.types';

export const SectionEditValidationAlert = ({
  issue,
  onFormChange,
}: SectionEditValidationAlertProps) => {
  const alertRef = useRef<HTMLDivElement>(null);
  const { watch } = useFormContext();

  useEffect(() => {
    if (issue) alertRef.current?.focus();
  }, [issue]);

  useEffect(() => {
    if (!issue) return undefined;
    const subscription = watch(() => onFormChange());
    return () => subscription.unsubscribe();
  }, [issue, watch, onFormChange]);

  if (!issue) return null;

  const { message, blockedToggles } = issue;
  return (
    <Alert
      ref={alertRef}
      tabIndex={-1}
      severity="error"
      sx={{ mb: 2, outline: 'none' }}
    >
      {blockedToggles.length === 0 ? (
        <>
          <Typography variant="subtitle2">{Messages.title}</Typography>
          <Typography variant="body2">
            {message ?? Messages.fallback}
          </Typography>
        </>
      ) : (
        <>
          {blockedToggles.map(({ label, component, remaining }) => (
            <Box key={`${label}-${component}`} sx={{ mb: 1 }}>
              <Typography variant="subtitle2">
                {Messages.toggleTitle(label)}
              </Typography>
              <Typography variant="body2">
                {Messages.toggleDescription(component)}
              </Typography>
              <List dense disablePadding sx={{ listStyle: 'disc', pl: 2 }}>
                {remaining.map((setting) => (
                  <ListItem
                    key={setting.path}
                    disablePadding
                    sx={{ display: 'list-item' }}
                  >
                    {Messages.remainingSetting(setting)}
                  </ListItem>
                ))}
              </List>
              <Typography variant="body2">
                {Messages.toggleHint(component)}
              </Typography>
            </Box>
          ))}
          {message && (
            <Typography variant="caption">
              {Messages.apiMessage(message)}
            </Typography>
          )}
        </>
      )}
    </Alert>
  );
};

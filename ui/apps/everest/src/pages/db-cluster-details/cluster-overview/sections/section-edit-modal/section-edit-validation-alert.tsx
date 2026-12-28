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
import type { SectionEditValidationIssue } from './section-edit-modal.validation';
import { Messages } from './section-edit-modal.messages';

interface SectionEditValidationAlertProps {
  issue: SectionEditValidationIssue | undefined;
  sectionKey: string;
}

export const SectionEditValidationAlert = ({
  issue,
  sectionKey,
}: SectionEditValidationAlertProps) => {
  if (!issue) return null;

  if (issue.kind === 'generic') {
    return (
      <Alert severity="error" sx={{ mb: 2 }}>
        <Typography variant="subtitle2">
          {Messages.validationErrorTitle}
        </Typography>
        <Typography variant="body2">
          {issue.message ?? Messages.validationErrorFallback}
        </Typography>
      </Alert>
    );
  }

  return (
    <Alert severity="error" sx={{ mb: 2 }}>
      {issue.blocked.map(({ component, groupLabel, fields }) => (
        <div key={component}>
          <Typography variant="subtitle2">
            {Messages.toggleBlockedTitle(groupLabel ?? component)}
          </Typography>
          <Typography variant="body2">
            {Messages.toggleBlockedDescription}
          </Typography>
          <List dense disablePadding>
            {fields.map((field) => (
              <ListItem
                key={`${field.path}-${field.sectionKey ?? 'yaml'}`}
                sx={{ display: 'list-item', ml: 2 }}
              >
                {field.sectionKey === sectionKey
                  ? Messages.valueInCurrentSection(field.label)
                  : field.sectionLabel
                    ? Messages.valueInSection(field.label, field.sectionLabel)
                    : Messages.valueInYaml(field.label, field.path)}
              </ListItem>
            ))}
          </List>
        </div>
      ))}
    </Alert>
  );
};

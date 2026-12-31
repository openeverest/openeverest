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

import {
  Alert,
  Box,
  Button,
  DialogActions,
  DialogContent,
  List,
  ListItem,
  ListItemText,
  Stack,
  Typography,
} from '@mui/material';
import { Dialog, DialogTitle } from '@openeverest/ui-lib';
import { PendingMaintenanceAction } from 'shared-types/instance-maintenance.types';
import { canApproveMaintenanceAction } from 'utils/instance-maintenance';
import { Messages } from '../../instance-maintenance.messages';
import { MaintenanceImpactChip } from '../../maintenance-impact-chip/maintenance-impact-chip';

interface MaintenanceListDialogProps {
  closeModal: () => void;
  instanceName: string;
  namespace: string;
  actions: PendingMaintenanceAction[];
  blockedMessage?: string;
  onReview: (action: PendingMaintenanceAction) => void;
}

// Wide enough for the longest impact label, so the descriptions line up.
const IMPACT_COLUMN_WIDTH = 120;

// Kept in the provider's order: a provider may sequence its steps.
export const MaintenanceListDialog = ({
  closeModal,
  instanceName,
  namespace,
  actions,
  blockedMessage,
  onReview,
}: MaintenanceListDialogProps) => (
  <Dialog
    open
    onClose={closeModal}
    maxWidth="sm"
    fullWidth
    data-testid="maintenance-list-dialog"
  >
    <DialogTitle onClose={closeModal}>{Messages.dialog.listTitle}</DialogTitle>
    <DialogContent>
      <Typography variant="body2" color="text.secondary">
        {Messages.dialog.subtitle(instanceName, namespace)}
      </Typography>
      <Typography variant="body2" sx={{ mt: 2 }}>
        {Messages.dialog.listDescription(actions.length)}
      </Typography>
      {blockedMessage && (
        <Alert severity="info" sx={{ mt: 2 }}>
          {blockedMessage}
        </Alert>
      )}
      <List>
        {actions.map((action) => {
          const approvable = canApproveMaintenanceAction(action);

          return (
            <ListItem
              key={`${action.approvalToken}-${action.description}`}
              divider
              disableGutters
            >
              <Stack
                direction="row"
                sx={{ gap: 2, alignItems: 'center', width: '100%' }}
              >
                <Box sx={{ width: IMPACT_COLUMN_WIDTH, flexShrink: 0 }}>
                  <MaintenanceImpactChip severity={action.severity} />
                </Box>
                <ListItemText
                  primary={action.description}
                  secondary={
                    approvable ? action.approvalToken : Messages.dialog.noToken
                  }
                />
                {approvable && (
                  <Button
                    variant="outlined"
                    size="small"
                    disabled={!!blockedMessage}
                    onClick={() => onReview(action)}
                    sx={{ flexShrink: 0 }}
                    data-testid={`maintenance-review-${action.approvalToken}`}
                  >
                    {Messages.dialog.review}
                  </Button>
                )}
              </Stack>
            </ListItem>
          );
        })}
      </List>
    </DialogContent>
    <DialogActions>
      <Button onClick={closeModal}>{Messages.dialog.close}</Button>
    </DialogActions>
  </Dialog>
);

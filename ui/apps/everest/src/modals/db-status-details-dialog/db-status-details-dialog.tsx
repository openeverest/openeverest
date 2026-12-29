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
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  Typography,
} from '@mui/material';
import { DialogTitle } from '@openeverest/ui-lib';
import { DbCluster } from 'shared-types/dbCluster.types';
import { Messages } from './db-status-details-dialog.messages';

interface DbStatusDetailsModalProps {
  isOpen: boolean;
  closeModal: () => void;
  dbClusterDetails: NonNullable<DbCluster['status']>['details'];
}
const DbStatusDetailsDialog = ({
  isOpen,
  closeModal,
  dbClusterDetails,
}: DbStatusDetailsModalProps) => {
  return (
    <Dialog
      open={isOpen}
      onClose={closeModal}
      data-testid="db-status-details-modal"
    >
      <DialogTitle onClose={closeModal}>{Messages.headerMessage}</DialogTitle>
      <DialogContent sx={{ whiteSpace: 'pre-wrap' }}>
        <Typography variant="body1">{dbClusterDetails}</Typography>
      </DialogContent>
      <DialogActions>
        <Button
          variant="contained"
          onClick={closeModal}
          data-testid={`db-status-details-modal`}
        >
          {Messages.cancelMessage}
        </Button>
      </DialogActions>
    </Dialog>
  );
};

export default DbStatusDetailsDialog;

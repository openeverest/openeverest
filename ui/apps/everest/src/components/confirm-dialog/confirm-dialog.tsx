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

import { Button, Dialog, DialogActions, DialogContent } from '@mui/material';
import { DialogTitle } from '@openeverest/ui-lib';
import { ConfirmDialogProps } from './confirm-dialog.types';
import { kebabize } from '@openeverest/utils';

export const ConfirmDialog = ({
  closeModal,
  selectedId,
  selectedNamespace,
  children: content,
  handleConfirm = () => {},
  handleConfirmNamespace = () => {},
  headerMessage,
  cancelMessage,
  submitMessage = 'Delete',
  disabledButtons = false,
  ...dialogProps
}: ConfirmDialogProps) => {
  const onClick = () => {
    if (selectedNamespace) {
      handleConfirmNamespace(selectedId, selectedNamespace);
    } else {
      handleConfirm(selectedId);
    }
  };

  return (
    <Dialog
      onClose={closeModal}
      data-testid={`${selectedId}-confirm-dialog`}
      maxWidth="sm"
      {...dialogProps}
      open={dialogProps.open}
    >
      <DialogTitle onClose={closeModal}>{headerMessage}</DialogTitle>
      <DialogContent>{content}</DialogContent>
      <DialogActions>
        {!!cancelMessage && (
          <Button
            onClick={closeModal}
            disabled={disabledButtons}
            data-testid={`confirm-dialog-${kebabize(cancelMessage)}`}
          >
            {cancelMessage}
          </Button>
        )}
        {!!submitMessage && (
          <Button
            variant="contained"
            onClick={onClick}
            disabled={disabledButtons}
            data-testid={`confirm-dialog-${kebabize(submitMessage)}`}
          >
            {submitMessage}
          </Button>
        )}
      </DialogActions>
    </Dialog>
  );
};

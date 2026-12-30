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

import { Button, Tooltip } from '@mui/material';
import { GenericErrorIcon } from '@openeverest/ui-lib';
import { NoMatch } from 'pages/404/NoMatch';
import { useContext, useState } from 'react';
import { ErrorContext } from 'utils/ErrorBoundaryProvider';
import { Messages } from './genericError.messages';

export const GenericError = () => {
  const [open, setOpen] = useState(false);
  const { updateError, errorObject, hasError } = useContext(ErrorContext);

  const resetErrorState = () => {
    updateError(false);
  };

  const clipboardAvailable = !!navigator.clipboard;

  const handleCopy = () => {
    if (clipboardAvailable && hasError && errorObject) {
      navigator.clipboard.writeText(
        `Error name: ${errorObject.name}, Error message: ${errorObject.message}, Error stack: ${errorObject.stack}`
      );
      setOpen(true);

      setTimeout(() => {
        setOpen(false);
        window
          .open('https://github.com/openeverest/openeverest/issues', '_blank')
          ?.focus();
      }, 0);
    }
  };

  return (
    <NoMatch
      header={Messages.header}
      subHeader={Messages.subHeader}
      CustomIcon={GenericErrorIcon}
      onButtonClick={resetErrorState}
      customButton={
        <Tooltip
          {...(clipboardAvailable && {
            disableHoverListener: true,
            open,
          })}
          disableFocusListener
          disableTouchListener
          title={
            clipboardAvailable ? Messages.copyClipboard : Messages.copyError
          }
          slotProps={{
            popper: {
              disablePortal: true,
            },
          }}
        >
          <Button variant="text" onClick={handleCopy}>
            {Messages.copyAndReport}
          </Button>
        </Tooltip>
      }
    />
  );
};

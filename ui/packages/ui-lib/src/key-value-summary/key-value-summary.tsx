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

import { useState } from 'react';
import {
  DialogActions,
  DialogContent,
  Link,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableRow,
} from '@mui/material';
import ChevronRightIcon from '@mui/icons-material/ChevronRight';
import CopyToClipboardButton from '../buttons/copy-to-clipboard-button';
import Dialog from '../dialog';
import DialogTitle from '../dialog-title';
import { TOGGLE_LINK_SX } from './key-value-summary.constants';
import { Messages } from './key-value-summary.messages';
import type { KeyValueSummaryProps } from './key-value-summary.types';
import { toYamlLines } from './key-value-summary.utils';

// An entry count that opens the full list of entries in a dialog: read-only
// views stay compact however many entries a map or a list holds, or however
// long they are. Entries without a key, a list's, get no key column.
export const KeyValueSummary = ({
  entries,
  label,
  dataTestId = 'key-value-summary',
}: KeyValueSummaryProps) => {
  const [open, setOpen] = useState(false);
  const hasKeys = entries.some(({ key }) => key !== undefined);
  // A copy of a masked row would hand over the mask, not the entry. Without
  // clipboard access (plain HTTP) the button would be dead, so there is none.
  const canCopy =
    Boolean(navigator.clipboard) && entries.every(({ masked }) => !masked);

  return (
    <>
      <Link
        component="button"
        type="button"
        underline="hover"
        onClick={() => setOpen(true)}
        aria-haspopup="dialog"
        aria-expanded={open}
        data-testid={`${dataTestId}-toggle`}
        sx={TOGGLE_LINK_SX}
      >
        {Messages.entryCount(entries.length)}
        <ChevronRightIcon sx={{ fontSize: '1.25em' }} />
      </Link>
      <Dialog
        open={open}
        onClose={() => setOpen(false)}
        fullWidth
        maxWidth="sm"
        scroll="paper"
      >
        <DialogTitle onClose={() => setOpen(false)}>{label}</DialogTitle>
        <DialogContent sx={{ pt: 1 }}>
          <Table
            size="small"
            sx={(theme) => ({
              '& th': { fontWeight: 600 },
              // A long key or value wraps at its separators first, and inside
              // a word only when it has to.
              '& td, & th': {
                borderBottom: `1px solid ${theme.palette.divider}`,
                overflowWrap: 'anywhere',
              },
              // The floors keep one very long key or value from squeezing the
              // other column down to a letter or two per line. On a narrow
              // screen each takes at most half of what the dialog's margins
              // and padding leave.
              '& td:first-of-type, & th:first-of-type': {
                minWidth: 'min(160px, calc(50vw - 64px))',
                pl: 0,
              },
              '& td:last-of-type, & th:last-of-type': {
                minWidth: 'min(120px, calc(50vw - 64px))',
                pr: 0,
              },
              '& tr:last-of-type td': { borderBottom: 0 },
            })}
          >
            <TableHead>
              <TableRow>
                {hasKeys && <TableCell>{Messages.key}</TableCell>}
                <TableCell>{Messages.value}</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {entries.map(({ key, value }, index) => (
                // Masking can collapse keys into one string, and a list may
                // hold a value twice; the index keeps the row key unique. The
                // list is static, so it is safe.
                <TableRow key={`${index}:${key ?? value}`}>
                  {hasKeys && <TableCell>{key}</TableCell>}
                  <TableCell>{value}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </DialogContent>
        {/* At the bottom, away from the close icon, so one isn't hit for the other. */}
        {canCopy && (
          <DialogActions>
            <CopyToClipboardButton
              textToCopy={toYamlLines(entries)}
              showCopyButtonText
              copyCommand={Messages.copyAll}
              // The tooltip would name the button "Copied" otherwise.
              buttonProps={{
                size: 'small',
                variant: 'outlined',
                'aria-label': Messages.copyAll,
              }}
              iconSx={{ fontSize: 16 }}
            />
          </DialogActions>
        )}
      </Dialog>
    </>
  );
};

export default KeyValueSummary;

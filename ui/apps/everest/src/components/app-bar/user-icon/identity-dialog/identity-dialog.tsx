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
  Typography,
} from '@mui/material';
import { Dialog, DialogTitle, LabeledContent } from '@percona/ui-lib';
import { useMyIdentity } from 'hooks/api/identity/useMyIdentity';
import { Messages } from './identity-dialog.messages';

interface IdentityDialogProps {
  onClose: () => void;
}

export const IdentityDialog = ({ onClose }: IdentityDialogProps) => {
  const { query, renew } = useMyIdentity();
  const identity = query.isSuccess ? query.data : undefined;

  return (
    <Dialog
      open
      onClose={onClose}
      fullWidth
      maxWidth="sm"
      aria-labelledby="identity-title"
    >
      <DialogTitle id="identity-title" onClose={onClose}>
        {Messages.title}
      </DialogTitle>
      <DialogContent sx={{ overflowWrap: 'anywhere' }}>
        {query.isError ? (
          <Alert
            severity="error"
            action={
              <Button
                color="inherit"
                disabled={query.isFetching}
                onClick={() => query.refetch()}
              >
                {Messages.retry}
              </Button>
            }
          >
            {Messages.loadFailed}
          </Alert>
        ) : !identity ? (
          <Typography role="status">{Messages.loading}</Typography>
        ) : (
          <>
            <LabeledContent label={Messages.subject}>
              {identity.subject}
            </LabeledContent>
            <LabeledContent label={Messages.signIn}>
              {identity.kind === 'sso' ? Messages.sso : Messages.local}
            </LabeledContent>
            <LabeledContent label={Messages.issuer}>
              {identity.issuer}
            </LabeledContent>
            <LabeledContent
              label={Messages.groups}
              caption={
                identity.kind === 'sso' ? Messages.groupSource : undefined
              }
            >
              {identity.groups.length ? (
                <Box component="ul" sx={{ my: 0, pl: 3 }}>
                  {identity.groups.map((group, index) => (
                    <li key={`${index}:${group}`}>{group}</li>
                  ))}
                </Box>
              ) : (
                Messages.noGroups
              )}
            </LabeledContent>
            <LabeledContent label={Messages.roles}>
              {identity.roles.length ? (
                <Box component="ul" sx={{ my: 0, pl: 3 }}>
                  {identity.roles.map(({ name, via, group }) => (
                    <li key={JSON.stringify([name, via, group])}>
                      {via === 'user'
                        ? Messages.viaUser(name)
                        : Messages.viaGroup(name, group)}
                    </li>
                  ))}
                </Box>
              ) : (
                Messages.noRoles
              )}
            </LabeledContent>
            {identity.effectiveRules === 0 && (
              <Alert severity="info" sx={{ mt: 2 }}>
                {Messages.noAccessRules}
              </Alert>
            )}
            {renew.isError && (
              <Alert severity="error">{Messages.refreshFailed}</Alert>
            )}
          </>
        )}
      </DialogContent>
      {identity?.kind === 'sso' && (
        <DialogActions>
          <Button
            onClick={() => renew.mutate()}
            disabled={renew.isPending || query.isFetching}
          >
            {renew.isPending ? Messages.refreshing : Messages.recheck}
          </Button>
        </DialogActions>
      )}
    </Dialog>
  );
};

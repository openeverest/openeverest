// everest
// Copyright (C) 2023 Percona LLC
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

import { MenuItem } from '@mui/material';
import { Restore } from 'shared-types/restores.types';
import DeleteIcon from '@mui/icons-material/Delete';
import TableActionsMenu from 'components/table-actions-menu';
import { useOperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import { useClusterName } from 'hooks/api/useClusterName';

interface RestoreActionButtonsProps {
  restore: Restore;
  handleDeleteRestore: (restoreName: string) => void;
  namespace: string;
  instanceName: string;
}

export const RestoreActionButtons = ({
  restore,
  handleDeleteRestore,
  namespace,
  instanceName,
}: RestoreActionButtonsProps) => {
  const cluster = useClusterName();
  const { isAllowed: canDelete } = useOperationReview({
    operation: 'deleteRestore',
    params: {
      cluster,
      namespace,
      instance: instanceName,
      restore: restore.name,
    },
  });

  return (
    <TableActionsMenu
      menuItems={[
        ...(canDelete
          ? [
              <MenuItem
                key={2}
                onClick={() => {
                  handleDeleteRestore(restore.name);
                }}
                sx={{ m: 0 }}
              >
                <DeleteIcon />
                Delete
              </MenuItem>,
            ]
          : []),
      ]}
    />
  );
};

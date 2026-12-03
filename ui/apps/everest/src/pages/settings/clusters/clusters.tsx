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

import { useMemo, useState } from 'react';
import { Add, Delete } from '@mui/icons-material';
import { Button, MenuItem } from '@mui/material';
import { Table } from '@percona/ui-lib';
import { type MRT_ColumnDef } from 'material-react-table';
import { ConfirmDialog } from 'components/confirm-dialog/confirm-dialog';
import TableActionsMenu from 'components/table-actions-menu';
import { useDeleteCluster } from 'hooks/api/clusters/useClusterMutations';
import { useClusters } from 'hooks/api/clusters/useClusters';
import { useRBACPermissions } from 'hooks/rbac';
import { Messages } from './clusters.messages';
import { ClusterRow } from './clusters.types';
import { RegisterClusterDialog } from './register-cluster-dialog/register-cluster-dialog';

export const Clusters = () => {
  const { data, isLoading } = useClusters();
  const { mutate: deleteCluster, isPending: isDeleting } = useDeleteCluster();
  const { canCreate: canRegisterCluster } = useRBACPermissions('clusters');
  const [isRegistering, setIsRegistering] = useState(false);
  const [deletion, setDeletion] = useState<ClusterRow>();

  // The API lists the local cluster first; it is built in and can't be unregistered.
  const rows = useMemo<ClusterRow[]>(
    () =>
      (data?.items ?? []).map((cluster, index) => ({
        name: cluster.name,
        server: cluster.server,
        isLocal: index === 0,
      })),
    [data]
  );

  const columns = useMemo<MRT_ColumnDef<ClusterRow>[]>(
    () => [
      {
        accessorKey: 'name',
        header: Messages.columns.name,
        Cell: ({ row }) =>
          row.original.isLocal
            ? `${row.original.name} (${Messages.local})`
            : row.original.name,
      },
      { accessorKey: 'server', header: Messages.columns.server },
    ],
    []
  );

  return (
    <>
      <Table
        getRowId={(row) => row.name}
        tableName="clusters"
        hideExpandAllIcon
        noDataMessage={Messages.noData}
        data={rows}
        columns={columns}
        state={{ isLoading }}
        enableRowActions
        renderTopToolbarCustomActions={() =>
          canRegisterCluster ? (
            <Button
              size="small"
              startIcon={<Add />}
              data-testid="register-cluster-button"
              variant="outlined"
              onClick={() => setIsRegistering(true)}
            >
              {Messages.add}
            </Button>
          ) : undefined
        }
        renderRowActions={({ row }) =>
          row.original.isLocal ? null : (
            <TableActionsMenu
              menuItems={[
                <MenuItem
                  key="unregister"
                  data-testid={`${row.original.name}-unregister`}
                  onClick={() => setDeletion(row.original)}
                >
                  <Delete /> {Messages.unregister}
                </MenuItem>,
              ]}
            />
          )
        }
      />
      {isRegistering && (
        <RegisterClusterDialog onClose={() => setIsRegistering(false)} />
      )}
      {deletion && (
        <ConfirmDialog
          open
          selectedId={deletion.name}
          closeModal={() => setDeletion(undefined)}
          headerMessage={Messages.deleteHeader}
          handleConfirmNamespace={() =>
            deleteCluster(deletion.name, {
              onSuccess: () => setDeletion(undefined),
            })
          }
          disabledButtons={isDeleting}
        >
          {Messages.deleteConfirmation(deletion.name)}
        </ConfirmDialog>
      )}
    </>
  );
};

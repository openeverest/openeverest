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
import { Add } from '@mui/icons-material';
import { Alert, Button } from '@mui/material';
import { Table } from '@percona/ui-lib';
import { type MRT_ColumnDef } from 'material-react-table';
import { DeleteDestinationDialog } from './delete-destination-dialog/delete-destination-dialog';
import { DestinationStatusCell } from './destination-status-cell/destination-status-cell';
import { useDestinationDeletion } from './hooks/use-destination-deletion';
import { useMonitoringDestinationRows } from './hooks/use-monitoring-destination-rows';
import { MonitoringDestinationRowActions } from './monitoring-destination-menu-actions';
import {
  MonitoringDestinationModal,
  MonitoringDestinationTarget,
  useMonitoringDestinationPermissions,
} from 'components/monitoring-destination-modal';
import { Messages } from './monitoring-destinations.messages';
import { MonitoringDestinationRow } from './monitoring-destinations.types';
import { UsedByCell } from './used-by-cell/used-by-cell';

type ModalState = { target?: MonitoringDestinationTarget } | undefined;

export const MonitoringDestinations = () => {
  const { rows, classes, isDenied, isLoading, isError } =
    useMonitoringDestinationRows();
  const permissions = useMonitoringDestinationPermissions();
  const { deletion, isDeleting, request, confirm, cancel } =
    useDestinationDeletion();
  const [modal, setModal] = useState<ModalState>();
  const hasAddress = rows.some((row) => !!row.address);

  const columns = useMemo<MRT_ColumnDef<MonitoringDestinationRow>[]>(
    () => [
      { accessorKey: 'name', header: Messages.columns.name },
      { accessorKey: 'namespace', header: Messages.columns.namespace },
      { accessorKey: 'type', header: Messages.columns.type },
      // Only classes whose destination form has a URL field have an address
      // (e.g. PMM); Prometheus and Coroot destinations have none.
      ...(hasAddress
        ? [
            {
              accessorKey: 'address',
              header: Messages.columns.address,
              Cell: ({
                row,
              }: {
                row: { original: MonitoringDestinationRow };
              }) => row.original.address ?? Messages.none,
            } satisfies MRT_ColumnDef<MonitoringDestinationRow>,
          ]
        : []),
      {
        id: 'status',
        header: Messages.columns.status,
        accessorFn: (row) => row.status.state,
        Cell: ({ row }) => (
          <DestinationStatusCell status={row.original.status} />
        ),
      },
      {
        id: 'usedBy',
        header: Messages.columns.usedBy,
        accessorFn: (row) => row.usedBy.count,
        Cell: ({ row }) => (
          <UsedByCell
            destination={row.original.name}
            usage={row.original.usedBy}
          />
        ),
      },
    ],
    [hasAddress]
  );

  return (
    <>
      {isError && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {Messages.authorizationUnavailable}
        </Alert>
      )}
      <Table
        getRowId={(row) => `${row.namespace}/${row.name}`}
        tableName="monitoringDestinations"
        hideExpandAllIcon
        data={rows}
        columns={columns}
        state={{ isLoading }}
        noDataMessage={isDenied ? Messages.noAccess : Messages.noData}
        enableRowActions
        renderTopToolbarCustomActions={() =>
          permissions.createNamespaces.length > 0 && (
            <Button
              size="small"
              startIcon={<Add />}
              data-testid="add-monitoring-destination"
              variant="outlined"
              disabled={permissions.isCreatePreflighting}
              onClick={() =>
                permissions.preflightCreate((freshNamespaces) => {
                  if (freshNamespaces.length > 0) {
                    setModal({});
                  }
                })
              }
            >
              {Messages.add}
            </Button>
          )
        }
        renderRowActions={({ row }) => (
          <MonitoringDestinationRowActions
            row={row.original}
            permissions={permissions}
            onEdit={({ namespace, name }) =>
              setModal({ target: { namespace, name } })
            }
            onDelete={request}
          />
        )}
      />
      {modal && (
        <MonitoringDestinationModal
          target={modal.target}
          classes={classes}
          namespaces={permissions.createNamespaces}
          onClose={() => setModal(undefined)}
        />
      )}
      {deletion && (
        <DeleteDestinationDialog
          deletion={deletion}
          isDeleting={isDeleting}
          onConfirm={confirm}
          onClose={cancel}
        />
      )}
    </>
  );
};

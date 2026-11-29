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

import {
  Alert,
  Box,
  Card,
  CardContent,
  CardHeader,
  Stack,
  Typography,
} from '@mui/material';
import { Table } from '@percona/ui-lib';
import { InstanceStatus } from 'components/instance-status';
import { type MRT_ColumnDef } from 'material-react-table';
import { useMemo } from 'react';
import { useNavigate } from 'react-router-dom';
import { InstanceTableElement } from './dbClusterView.types';
import { CreateDbButton } from 'components/create-db-button';
import { ImportDbButton } from 'components/import-db-button';
import EmptyStateDatabases from 'components/empty-state-databases/empty-state-databases';
import EmptyStateNamespaces from 'components/empty-state-namespaces/empty-state-namespaces';
import EmptyState from 'components/empty-state';
import { DbActions } from 'components/db-actions/db-actions';
import { InstanceTone } from 'shared-types/instance.types';
import { usePlugins } from 'contexts/plugins';
import type { GlobalDashboardWidgetExtension } from '@openeverest/plugin-sdk';
import PluginErrorBoundary from 'components/plugin-host/PluginErrorBoundary';
import LoadingPageSkeleton from 'components/loading-page-skeleton/LoadingPageSkeleton';
import ActionableAlert from 'components/actionable-alert';
import { useDatabasesView } from './hooks/useDatabasesView';
import { INSTANCE_TONES } from './DbClusterView.constants';
import { Messages } from './dbClusterView.messages';

export const DbClusterView = () => {
  const navigate = useNavigate();
  const {
    state,
    namespaces,
    providersNamesFilter,
    hasCreatePermission,
    canAddCluster,
    hasAuthorizationError,
  } = useDatabasesView();

  const columns = useMemo<MRT_ColumnDef<InstanceTableElement>[]>(
    () => [
      {
        id: 'status',
        // What the cell says, so that searching finds it.
        accessorFn: ({ status }) => status.text,
        header: 'Status',
        filterVariant: 'multi-select',
        filterSelectOptions: INSTANCE_TONES.map((tone) => ({
          label: Messages.statusFilter[tone],
          value: tone,
        })),
        // The tones are a short, closed set; the status words are not.
        filterFn: (row, _, tones?: InstanceTone[]) =>
          !tones?.length || tones.includes(row.original.status.tone),
        size: 220,
        Cell: ({ row }) => (
          <InstanceStatus
            instance={row.original.raw}
            dataTestId={row.original.instanceName}
          />
        ),
      },
      {
        accessorKey: 'instanceName',
        header: 'Name',
      },
      {
        accessorFn: ({ provider }) => provider,
        filterVariant: 'multi-select',
        filterSelectOptions: providersNamesFilter,
        header: 'Provider',
        id: 'provider',
        Cell: ({ row }) => (
          <Stack
            direction="row"
            sx={{
              justifyContent: 'center',
              alignItems: 'center',
              gap: 1,
            }}
          >
            {row.original?.provider} {/* {row.original?.dbVersion} */}
          </Stack>
        ),
      },
      // {
      //   id: 'lastBackup',
      //   header: 'Last backup',
      //   Cell: ({ row }) => (
      //     <LastBackup
      //       dbName={row.original?.databaseName}
      //       namespace={row.original?.namespace}
      //     />
      //   ),
      // },
      // {
      //   accessorKey: 'nodes',
      //   id: 'nodes',
      //   header: 'Nº nodes',
      // },
      {
        accessorKey: 'namespace',
        id: 'namespace',
        header: 'Namespace',
      },
      // {
      //   accessorKey: 'backupsEnabled',
      //   header: 'Backups',
      //   filterVariant: 'checkbox',
      //   accessorFn: (row) => (row.backupsEnabled ? 'true' : 'false'),
      //   Cell: ({ cell }) =>
      //     cell.getValue() === 'true' ? 'Enabled' : 'Disabled',
      // },
      // {
      //   accessorKey: 'kubernetesCluster',
      //   header: 'Kubernetes Cluster',
      // },
    ],
    []
  );

  // Collect plugin globalDashboardWidget extensions.
  const { plugins } = usePlugins();
  const dashboardWidgets = useMemo(
    () =>
      plugins.flatMap((p) =>
        p.extensions
          .filter(
            (ext): ext is GlobalDashboardWidgetExtension =>
              ext.type === 'globalDashboardWidget'
          )
          .map((ext) => ({ pluginName: p.name, ext }))
      ),
    [plugins]
  );

  if (state.status === 'loading') {
    return <LoadingPageSkeleton />;
  }

  const errorState =
    state.status === 'error'
      ? {
          message: Messages.loadError,
          isRetrying: state.isRetrying,
          retry: state.retry,
        }
      : state.status === 'table' && state.error
        ? {
            message:
              state.error.kind === 'partial'
                ? Messages.partialLoadError
                : Messages.refreshError,
            isRetrying: state.error.isRetrying,
            retry: state.error.retry,
          }
        : null;

  const errorAlert = errorState && (
    <ActionableAlert
      severity="error"
      message={errorState.message}
      buttonMessage={Messages.retry}
      buttonProps={{ loading: errorState.isRetrying }}
      onClick={errorState.retry}
    />
  );

  return (
    <Stack
      direction="column"
      sx={{
        alignItems: 'center',
      }}
    >
      {hasAuthorizationError && (
        <Alert severity="warning" sx={{ mb: 2, width: '100%' }}>
          {Messages.authorizationPartiallyUnavailable}
        </Alert>
      )}
      {dashboardWidgets.length > 0 && (
        <Box
          sx={{
            width: '100%',
            display: 'grid',
            gridTemplateColumns: {
              xs: '1fr',
              md: 'repeat(2, 1fr)',
              xl: 'repeat(3, 1fr)',
            },
            gap: 2,
            mb: 2,
          }}
        >
          {dashboardWidgets.map((w) => {
            const WidgetComponent = w.ext.component;
            return (
              <Card
                key={`widget-${w.pluginName}-${w.ext.label}`}
                variant="outlined"
              >
                <CardHeader
                  title={w.ext.label}
                  slotProps={{
                    title: { variant: 'subtitle1' },
                  }}
                />
                <CardContent>
                  <PluginErrorBoundary pluginName={w.pluginName}>
                    <WidgetComponent namespaces={namespaces} />
                  </PluginErrorBoundary>
                </CardContent>
              </Card>
            );
          })}
        </Box>
      )}
      <Box sx={{ width: '100%' }}>
        {state.status === 'error' ? (
          errorAlert
        ) : state.status === 'no-access' ? (
          <EmptyState
            showCreationButton={false}
            contentSlot={<Typography>{Messages.noAccess}</Typography>}
          />
        ) : state.status === 'no-namespaces' ? (
          <EmptyStateNamespaces />
        ) : state.status === 'empty' ? (
          <EmptyStateDatabases hasCreatePermission={hasCreatePermission} />
        ) : (
          <>
            {errorAlert && <Box sx={{ mb: 2 }}>{errorAlert}</Box>}
            <Table
              getRowId={(row) => row.instanceName}
              tableName="dbClusterView"
              state={{ isLoading: false }}
              columns={columns}
              data={state.rows}
              enableRowActions
              renderRowActions={({ row }) => {
                return (
                  <DbActions dbInstance={row.original.raw} showDetailsAction />
                );
              }}
              muiTableBodyRowProps={({ row, isDetailPanel }) => ({
                onClick: (e) => {
                  if (
                    !isDetailPanel &&
                    e.currentTarget.contains(e.target as Node)
                  ) {
                    navigate(
                      `/databases/${row.original.namespace}/${row.original.instanceName}/overview`
                    );
                  }
                },
                sx: {
                  ...(!isDetailPanel && {
                    cursor: 'pointer', // you might want to change the cursor too when adding an onClick
                  }),
                },
              })}
              enableRowHoverAction
              rowHoverAction={(row) =>
                navigate(
                  `/databases/${row.original.namespace}/${row.original.instanceName}/overview`
                )
              }
              renderTopToolbarCustomActions={() =>
                canAddCluster && (
                  <Box display="flex" gap={1} mb={1}>
                    <ImportDbButton />
                    <CreateDbButton />
                  </Box>
                )
              }
              hideExpandAllIcon
            />
          </>
        )}
      </Box>
    </Stack>
  );
};

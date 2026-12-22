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

import { useMemo, useState } from 'react';
import {
  Box,
  Button,
  Dialog,
  DialogContent,
  IconButton,
  Menu,
  MenuItem,
} from '@mui/material';
import {
  Add as AddIcon,
  DeleteOutline as DeleteOutlineIcon,
  KeyboardReturn as KeyboardReturnIcon,
} from '@mui/icons-material';
import ExtensionIcon from '@mui/icons-material/Extension';
import BuildOutlinedIcon from '@mui/icons-material/BuildOutlined';
import MoreHorizIcon from '@mui/icons-material/MoreHoriz';
import { DbActionsProps } from './db-actions.types';
import { Messages } from './db-actions.messages';
import { ArrowDropDownIcon } from '@mui/x-date-pickers/icons';
import DbActionsModals from './db-actions-modals';
import { hasAvailableDbActions } from './db-actions.utils';
import { useOperationReview } from 'hooks/api/self-access-reviews';
import { useDbInstanceActions } from 'hooks/api/db-instance';
import { usePlugins } from 'contexts/plugins';
import type { ClusterActionExtension } from '@openeverest/plugin-sdk';
import PluginErrorBoundary from 'components/plugin-host/PluginErrorBoundary';
import { useBackupsList } from 'hooks/api/backups/useBackups';
import { useCanRestore } from 'hooks/api/restores/useCanRestore';
import { useCanCreateClusterFromBackup } from 'hooks/api/restores/useCanCreateClusterFromBackup';
import { useClusterName } from 'hooks/api/useClusterName';
import { BackupStatus } from 'shared-types/backups.types';
import { isInstanceDeleting } from 'utils/instance-status';
import { hasReviewableMaintenance } from 'utils/instance-maintenance';
import { useCanApproveMaintenance } from 'hooks/api/db-instances';
import { MaintenanceReviewDialog } from 'components/instance-maintenance/maintenance-review-dialog/maintenance-review-dialog';
import { getInstanceMonitoringDestinationNames } from 'utils/monitoring-destinations';

export const DbActions = ({
  // showDetailsAction = false,
  showStatusActions = false,
  dbInstance,
}: DbActionsProps) => {
  const [anchorEl, setAnchorEl] = useState<null | HTMLElement>(null);
  const [isNewClusterMode, setIsNewClusterMode] = useState(false);
  const [isMaintenanceDialogOpen, setIsMaintenanceDialogOpen] = useState(false);
  const [activePluginAction, setActivePluginAction] = useState<{
    pluginName: string;
    ext: ClusterActionExtension;
  } | null>(null);
  const {
    openRestoreDialog,
    handleCloseRestoreDialog,
    // handleDbRestart,
    handleDeleteDbInstance,
    // isPaused,
    openDeleteDialog,
    handleConfirmDelete,
    handleCloseDeleteDialog,
    openDetailsDialog,
    // handleOpenDbDetailsDialog,
    handleCloseDetailsDialog,
    // handleDbSuspendOrResumed,
    handleRestoreDbCluster,
    deleteMutation,
  } = useDbInstanceActions(dbInstance);
  const open = Boolean(anchorEl);
  const dbInstanceName = dbInstance.metadata?.name;
  const namespace = dbInstance.metadata?.namespace ?? '';
  const providerName = dbInstance.spec?.providerRef?.name;
  const clusterName = useClusterName();

  const { data: backups = [], isLoading: areBackupsLoading } = useBackupsList(
    clusterName,
    namespace,
    dbInstanceName ?? ''
  );
  const hasBackups = backups.length > 0;
  const hasReadyBackup = backups.some(
    (b) => b.status?.state === BackupStatus.SUCCEEDED
  );
  // const redirectURL = `/databases/${namespace}/${dbInstanceName}/overview`;

  // const navigate = useNavigate();
  const actionsBlocked = isInstanceDeleting(dbInstance);
  const hasSchedules = !!dbInstance.spec?.backup?.storages?.some(
    (storage) => !!storage.schedules?.length
  );
  const monitoringDestinations =
    getInstanceMonitoringDestinationNames(dbInstance);
  const handleClick = (event: React.MouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    setAnchorEl(event.currentTarget);
  };
  const closeMenu = () => {
    setAnchorEl(null);
  };

  const { isAllowed: canDelete, isLoading: isDeleteReviewLoading } =
    useOperationReview(
      {
        operation: 'deleteInstance',
        params: {
          cluster: clusterName,
          namespace,
          instance: dbInstanceName,
        },
      },
      { enabled: Boolean(dbInstanceName) }
    );

  const hasMaintenanceToReview = hasReviewableMaintenance(dbInstance);
  const canReviewMaintenance =
    useCanApproveMaintenance(
      namespace,
      dbInstanceName ?? '',
      hasMaintenanceToReview
    ) && hasMaintenanceToReview;

  const canRestore = useCanRestore(namespace, dbInstanceName ?? '');
  const canCreateClusterFromBackup = useCanCreateClusterFromBackup(
    namespace,
    dbInstanceName ?? '',
    { hasSchedules, monitoringDestinations }
  );

  // Collect plugin clusterAction extensions.
  const { plugins } = usePlugins();
  const pluginActions = useMemo(
    () =>
      plugins.flatMap((p) =>
        p.extensions
          .filter(
            (ext): ext is ClusterActionExtension =>
              ext.type === 'clusterAction' &&
              (!ext.providers?.length ||
                Boolean(providerName && ext.providers.includes(providerName)))
          )
          .map((ext) => ({ pluginName: p.name, ext }))
      ),
    [plugins, providerName]
  );
  const canCloneFromBackup = hasBackups && canCreateClusterFromBackup;
  const canRestoreFromBackup = hasBackups && canRestore;
  const hasActions = hasAvailableDbActions({
    canCloneFromBackup,
    canRestoreFromBackup,
    canDelete,
    canReviewMaintenance,
    pluginActionCount: pluginActions.length,
  });
  // The trigger holds its place, disabled, until the reviews answer; with
  // nothing allowed it is not rendered at all.
  const isResolvingActions = isDeleteReviewLoading || areBackupsLoading;
  const showTrigger = hasActions || isResolvingActions;

  const sx = {
    display: 'flex',
    gap: 1,
    alignItems: 'center',
    px: 2,
    py: '10px',
  };

  return (
    <>
      {showTrigger && (
        <Box>
          {showStatusActions ? (
            <Button
              id="actions-button"
              data-testid="actions-button"
              aria-controls={open ? 'actions-button-menu' : undefined}
              aria-haspopup="true"
              aria-expanded={open ? 'true' : undefined}
              onClick={handleClick}
              disabled={!hasActions}
              variant="text"
              size="large"
              endIcon={<ArrowDropDownIcon />}
            >
              Actions
            </Button>
          ) : (
            <IconButton
              data-testid="actions-menu-button"
              aria-haspopup="true"
              aria-controls={open ? 'basic-menu' : undefined}
              aria-expanded={open ? 'true' : undefined}
              onClick={handleClick}
              disabled={!hasActions}
            >
              <MoreHorizIcon />
            </IconButton>
          )}

          <Menu
            id="actions-button"
            anchorEl={anchorEl}
            open={open}
            onClose={closeMenu}
            onClick={closeMenu}
            slotProps={{
              list: {
                'aria-labelledby': 'row-actions-button',
              },
            }}
          >
            {/*showDetailsAction && (
            <MenuItem
              data-testid={`${dbInstanceName}-details`}
              key={0}
              onClick={() => {
                navigate(redirectURL);
              }}
              sx={sx}
            >
              <VisibilityOutlinedIcon /> {Messages.menuItems.dbDetails}
            </MenuItem>
          )*/}
            {/*canUpdate && (
            <MenuItem
              disabled={actionsBlocked}
              key={2}
              onClick={() => {
                handleDbRestart(dbInstance);
              }}
              sx={sx}
            >
              <RestartAltIcon /> {Messages.menuItems.restart}
            </MenuItem>
          )*/}
            {canCloneFromBackup && (
              <MenuItem
                data-testid={`${dbInstanceName}-create-new-db-from-backup`}
                disabled={actionsBlocked || !hasReadyBackup}
                key={1}
                onClick={() => {
                  setIsNewClusterMode(true);
                  handleRestoreDbCluster();
                }}
                sx={sx}
              >
                <AddIcon /> {Messages.menuItems.createNewDbFromBackup}
              </MenuItem>
            )}
            {canRestoreFromBackup && (
              <MenuItem
                data-testid={`${dbInstanceName}-restore`}
                disabled={actionsBlocked || !hasReadyBackup}
                key={3}
                onClick={() => {
                  setIsNewClusterMode(false);
                  handleRestoreDbCluster();
                }}
                sx={sx}
              >
                <KeyboardReturnIcon /> {Messages.menuItems.restoreFromBackup}
              </MenuItem>
            )}
            {/*
          {showStatusActions && dbInstance?.status?.details && (
            <MenuItem
              key={6}
              sx={sx}
              onClick={() => {
                handleOpenDbDetailsDialog();
              }}
            >
              <VisibilityOutlinedIcon /> {Messages.menuItems.dbStatusDetails}
            </MenuItem>
          )} */}
            {/* {canUpdate && (
            <MenuItem
              disabled={actionsBlocked}
              key={4}
              onClick={() => {
                handleDbSuspendOrResumed(dbInstance);
              }}
              sx={sx}
            >
              <PauseCircleOutline />{' '}
              {isPaused(dbInstance)
                ? Messages.menuItems.resume
                : Messages.menuItems.suspend}
            </MenuItem>
          )} */}
            {canReviewMaintenance && (
              <MenuItem
                disabled={actionsBlocked}
                data-testid={`${dbInstanceName}-review-maintenance`}
                onClick={() => setIsMaintenanceDialogOpen(true)}
                sx={sx}
              >
                <BuildOutlinedIcon /> {Messages.menuItems.reviewMaintenance}
              </MenuItem>
            )}
            {canDelete && (
              <MenuItem
                disabled={actionsBlocked}
                data-testid={`${dbInstanceName}-delete`}
                key={5}
                onClick={() => {
                  handleDeleteDbInstance();
                }}
                sx={sx}
              >
                <DeleteOutlineIcon /> {Messages.menuItems.delete}
              </MenuItem>
            )}
            {pluginActions.map((pa) => (
              <MenuItem
                key={`plugin-${pa.pluginName}-${pa.ext.label}`}
                data-testid={`${dbInstanceName}-plugin-${pa.pluginName}`}
                onClick={() => setActivePluginAction(pa)}
                sx={sx}
              >
                <ExtensionIcon /> {pa.ext.label}
              </MenuItem>
            ))}
          </Menu>
        </Box>
      )}
      <DbActionsModals
        dbInstance={dbInstance}
        isNewClusterMode={isNewClusterMode}
        openRestoreDialog={openRestoreDialog}
        handleCloseRestoreDialog={handleCloseRestoreDialog}
        openDeleteDialog={openDeleteDialog}
        handleCloseDeleteDialog={handleCloseDeleteDialog}
        handleConfirmDelete={handleConfirmDelete}
        openDetailsDialog={openDetailsDialog}
        handleCloseDetailsDialog={handleCloseDetailsDialog}
        deleteMutation={deleteMutation}
      />
      {isMaintenanceDialogOpen && (
        <MaintenanceReviewDialog
          instance={dbInstance}
          isOpen={isMaintenanceDialogOpen}
          closeModal={() => setIsMaintenanceDialogOpen(false)}
        />
      )}
      {activePluginAction &&
        (() => {
          const ActionComponent = activePluginAction.ext.component;
          return (
            <Dialog
              open
              onClose={() => setActivePluginAction(null)}
              maxWidth="md"
              fullWidth
            >
              <DialogContent>
                <PluginErrorBoundary pluginName={activePluginAction.pluginName}>
                  <ActionComponent
                    cluster={dbInstance}
                    namespace={dbInstance.metadata?.namespace ?? ''}
                    onClose={() => setActivePluginAction(null)}
                  />
                </PluginErrorBoundary>
              </DialogContent>
            </Dialog>
          );
        })()}
    </>
  );
};

export default DbActions;

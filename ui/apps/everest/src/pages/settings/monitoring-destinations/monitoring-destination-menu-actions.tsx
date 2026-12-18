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
import { Delete, Edit } from '@mui/icons-material';
import { MonitoringDestinationPermissions } from 'components/monitoring-destination-modal';
import TableActionsMenu from 'components/table-actions-menu';
import {
  isOperationReviewAvailable,
  useOperationReview,
  useOperationReviews,
} from 'hooks/api/self-access-reviews/useOperationReview';
import { useOperationReviewsPreflight } from 'hooks/api/self-access-reviews/useOperationReviewPreflight';
import { useClusterName } from 'hooks/api/useClusterName';
import { MonitoringDestinationState } from 'shared-types/monitoring-destinations.types';
import { Messages } from './monitoring-destinations.messages';
import { MonitoringDestinationRow } from './monitoring-destinations.types';

interface MonitoringDestinationRowActionsProps {
  row: MonitoringDestinationRow;
  permissions: MonitoringDestinationPermissions;
  onEdit: (row: MonitoringDestinationRow) => void;
  onDelete: (row: MonitoringDestinationRow) => void;
}

export const MonitoringDestinationRowActions = ({
  row,
  permissions,
  onEdit,
  onDelete,
}: MonitoringDestinationRowActionsProps) => {
  const cluster = useClusterName();
  const [updateReview, deleteReview] = useOperationReviews([
    {
      operation: 'updateMonitoringDestination',
      params: {
        cluster,
        namespace: row.namespace,
        name: row.name,
      },
    },
    {
      operation: 'deleteMonitoringDestination',
      params: {
        cluster,
        namespace: row.namespace,
        name: row.name,
      },
    },
  ]);
  const classesReview = useOperationReview({
    operation: 'listMonitoringClasses',
    params: { cluster },
  });
  const { preflight, isPreflighting } = useOperationReviewsPreflight([
    updateReview,
    classesReview,
  ]);
  // Core is already deleting it; nothing left to change.
  if (row.status.state === MonitoringDestinationState.Deleting) {
    return <TableActionsMenu menuItems={[]} />;
  }
  return (
    <TableActionsMenu
      menuItems={[
        ...(permissions.updateNamespaces.includes(row.namespace) &&
        updateReview.canOpenForm
          ? [
              <MenuItem
                key="edit"
                disabled={isPreflighting}
                onClick={() =>
                  preflight(([freshUpdateReview, freshClassesReview]) => {
                    if (
                      freshUpdateReview.canOpenForm &&
                      isOperationReviewAvailable(freshClassesReview)
                    ) {
                      onEdit(row);
                    }
                  })
                }
              >
                <Edit /> {Messages.edit}
              </MenuItem>,
            ]
          : []),
        ...(permissions.deleteNamespaces.includes(row.namespace) &&
        deleteReview.isAllowed
          ? [
              <MenuItem key="delete" onClick={() => onDelete(row)}>
                <Delete /> {Messages.delete}
              </MenuItem>,
            ]
          : []),
      ]}
    />
  );
};

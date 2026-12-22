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

import { AlertColor, Button } from '@mui/material';
import { useState } from 'react';
import { alertActionButtonSx } from 'components/actionable-alert/ActionableAlert.constants';
import { useCanApproveMaintenance } from 'hooks/api/db-instances';
import { Instance } from 'shared-types/api.types';
import { hasReviewableMaintenance } from 'utils/instance-maintenance';
import { MaintenanceReviewDialog } from '../maintenance-review-dialog/maintenance-review-dialog';

interface MaintenanceReviewButtonProps {
  instance: Instance;
  label: string;
  // The Alert the button sits in, whose action buttons it looks like.
  alertSeverity: AlertColor;
}

// The action of an Alert about maintenance. Shown only to someone who may
// approve, and only when there is something to approve or retry.
export const MaintenanceReviewButton = ({
  instance,
  label,
  alertSeverity,
}: MaintenanceReviewButtonProps) => {
  const [isOpen, setIsOpen] = useState(false);
  const reviewable = hasReviewableMaintenance(instance);
  const canApprove = useCanApproveMaintenance(
    instance.metadata?.namespace ?? '',
    instance.metadata?.name ?? '',
    reviewable
  );

  if (!reviewable || !canApprove) {
    return null;
  }

  return (
    <>
      <Button
        size="small"
        sx={alertActionButtonSx(alertSeverity)}
        onClick={() => setIsOpen(true)}
        data-testid="maintenance-review-button"
      >
        {label}
      </Button>
      {isOpen && (
        <MaintenanceReviewDialog
          instance={instance}
          isOpen={isOpen}
          closeModal={() => setIsOpen(false)}
        />
      )}
    </>
  );
};

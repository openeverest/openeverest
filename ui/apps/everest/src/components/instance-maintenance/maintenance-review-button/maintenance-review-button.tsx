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
import { alertActionButtonSx } from 'components/actionable-alert/ActionableAlert.constants';

interface MaintenanceReviewButtonProps {
  label: string;
  // The Alert the button sits in, whose action buttons it looks like.
  alertSeverity: AlertColor;
  onClick: () => void;
}

// Only opens the review. The page owns the dialog, because it outlives the
// alert: a retry, for one, ends the failure its alert reports.
export const MaintenanceReviewButton = ({
  label,
  alertSeverity,
  onClick,
}: MaintenanceReviewButtonProps) => (
  <Button
    size="small"
    sx={alertActionButtonSx(alertSeverity)}
    onClick={onClick}
    data-testid="maintenance-review-button"
  >
    {label}
  </Button>
);

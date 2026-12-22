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

import { PendingMaintenanceAction } from 'shared-types/instance-maintenance.types';

// approve: runs now. approveForLater: the instance is stopped, so it runs
// once it starts. retry: re-runs an action whose retries are exhausted.
export type MaintenanceActionMode = 'approve' | 'approveForLater' | 'retry';

export interface MaintenanceActionDialogProps {
  isOpen: boolean;
  closeModal: () => void;
  instanceName: string;
  namespace: string;
  action: PendingMaintenanceAction;
  mode: MaintenanceActionMode;
  // Why the action can't be confirmed right now, if it can't.
  blockedMessage?: string;
  submitting: boolean;
  onConfirm: () => void;
}

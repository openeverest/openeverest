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

import { useState } from 'react';
import { useCanApproveMaintenance } from 'hooks/api/db-instances';
import { Instance } from 'shared-types/api.types';
import { hasReviewableMaintenance } from 'utils/instance-maintenance';

// Every way into the review dialog opens under the same condition: there is
// something to approve or retry, and the user may do it.
export const useMaintenanceReview = (instance: Instance | undefined) => {
  const [isOpen, setIsOpen] = useState(false);
  const reviewable = hasReviewableMaintenance(instance);
  const canApprove = useCanApproveMaintenance(
    instance?.metadata?.namespace ?? '',
    instance?.metadata?.name ?? '',
    reviewable
  );

  return {
    canReview: reviewable && canApprove,
    isOpen,
    open: () => setIsOpen(true),
    close: () => setIsOpen(false),
  };
};

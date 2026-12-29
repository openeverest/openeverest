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

import { useOperationReview } from 'hooks/api/self-access-reviews';
import { useClusterName } from 'hooks/api/useClusterName';

// Approving maintenance writes spec.maintenance.approved with a merge patch.
// A patch is conditional on rights for backups and the data source, which this
// one never touches, so a conditional answer is a yes.
export const useCanApproveMaintenance = (
  namespace: string,
  instanceName: string,
  enabled = true
) => {
  const cluster = useClusterName();
  const { canOpenForm } = useOperationReview(
    {
      operation: 'patchInstance',
      params: { cluster, namespace, instance: instanceName },
    },
    { enabled: enabled && Boolean(namespace && instanceName) }
  );

  return canOpenForm;
};

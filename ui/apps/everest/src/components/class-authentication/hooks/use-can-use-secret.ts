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

import { useCallback } from 'react';
import { useClusterName } from 'hooks/api/useClusterName';
import { useFreshSelfAccessReview } from 'hooks/api/self-access-reviews/useSelfAccessReview';

// Whether the user may use the Secret: what the server asks of every Secret
// an object names, when the object is created or its spec changes. Checked
// right before a save, so it asks the server again.
export const useCanUseSecret = () => {
  const cluster = useClusterName();
  const fresh = useFreshSelfAccessReview();
  return useCallback(
    async (namespace: string, name: string) => {
      const answer = await fresh({
        operation: 'useSecret',
        params: { cluster, namespace, name },
      });
      return answer.decision === 'allowed';
    },
    [cluster, fresh]
  );
};

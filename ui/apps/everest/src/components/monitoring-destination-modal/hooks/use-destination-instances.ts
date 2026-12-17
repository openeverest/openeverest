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

import { useMonitoringBindingsForNamespaces } from 'hooks/api/monitoring-bindings';
import { useNamespaceOperationReviews } from 'hooks/api/self-access-reviews/useNamespaceOperationReviews';
import { groupInstancesByDestination } from 'utils/monitoring-destinations';

// The Instances the user may read that send to the destination.
export const useDestinationInstances = (
  namespace: string,
  name: string
): string[] => {
  const { authorizedNamespaces } = useNamespaceOperationReviews(
    (cluster, candidateNamespace) => ({
      operation: 'listMonitoringBindings',
      params: { cluster, namespace: candidateNamespace },
    })
  );
  const readable = authorizedNamespaces.includes(namespace);
  const [bindings] = useMonitoringBindingsForNamespaces(
    readable ? [namespace] : []
  );

  if (!readable || !bindings?.data) {
    return [];
  }
  return groupInstancesByDestination(bindings.data).get(name) ?? [];
};

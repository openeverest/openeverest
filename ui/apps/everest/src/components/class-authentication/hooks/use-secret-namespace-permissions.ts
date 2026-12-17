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

import { useMemo } from 'react';
import { useNamespaceOperationReviews } from 'hooks/api/self-access-reviews/useNamespaceOperationReviews';
import { SecretNamespacePermissions } from '../class-authentication.types';

export const useSecretNamespacePermissions = (): {
  permissions: SecretNamespacePermissions;
  isPermissionsLoading: boolean;
} => {
  const createReview = useNamespaceOperationReviews((cluster, namespace) => ({
    operation: 'createSecret',
    params: { cluster, namespace },
  }));
  const readReview = useNamespaceOperationReviews((cluster, namespace) => ({
    operation: 'listSecrets',
    params: { cluster, namespace },
  }));
  const updateReview = useNamespaceOperationReviews((cluster, namespace) => ({
    operation: 'patchSecret',
    params: { cluster, namespace },
  }));
  const permissions = useMemo(
    () => ({
      canCreate: createReview.authorizedNamespaces,
      canRead: readReview.authorizedNamespaces,
      canUpdate: updateReview.authorizedNamespaces,
    }),
    [
      createReview.authorizedNamespaces,
      readReview.authorizedNamespaces,
      updateReview.authorizedNamespaces,
    ]
  );

  return {
    permissions,
    isPermissionsLoading:
      createReview.isLoading || readReview.isLoading || updateReview.isLoading,
  };
};

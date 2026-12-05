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

package rbac

import (
	"context"
	"errors"
	"fmt"

	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

func (h *rbacHandler) ListNamespaces(ctx context.Context, cluster string) ([]string, error) {
	list, err := h.next.ListNamespaces(ctx, cluster)
	if err != nil {
		return hideUnknownCluster(ctx, h, fmt.Errorf("failed to ListNamespaces: %w", err), []string{}, cluster, rbac.ActionRead, rbac.ResourceNamespaces)
	}
	result := make([]string, 0, len(list))
	for _, ns := range list {
		if err := h.enforce(ctx, rbac.ResourceNamespaces, rbac.ActionRead, rbac.ClusterObjectName(cluster, ns)); errors.Is(err, ErrInsufficientPermissions) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("enforce error: %w", err)
		}
		result = append(result, ns)
	}
	return result, nil
}

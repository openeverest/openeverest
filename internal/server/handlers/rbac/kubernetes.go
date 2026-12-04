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

// Package rbac provides the RBAC handler.
package rbac

import (
	"context"
	"fmt"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

func (h *rbacHandler) GetSettings(ctx context.Context) (*api.Settings, error) {
	return h.next.GetSettings(ctx)
}

func (h *rbacHandler) GetUserPermissions(ctx context.Context) (*api.UserPermissions, error) {
	user, err := h.userGetter(ctx)
	if err != nil {
		return nil, err
	}

	grants, err := h.authorizer.Grants(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("failed to get the user's grants: %w", err)
	}
	// Report the grants as the user's own: the groups and roles that hold
	// them are not exposed. Deduplicate what that makes equal.
	permsMap := make(map[[4]string]struct{}, len(grants))
	for _, g := range grants {
		permsMap[[4]string{user.Subject, g.Resource, g.Action, g.Object}] = struct{}{}
	}

	// Convert the map back to a slice
	result := make([][]string, len(permsMap))
	i := 0
	for k := range permsMap {
		result[i] = k[:]
		i++
	}

	nextRes, err := h.next.GetUserPermissions(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to GetUserPermissions: %w", err)
	}

	// The workload ceiling holds whether enforcement is enabled or not, so
	// a plugin workload is always told exactly what it may do.
	enabled := nextRes.Enabled || user.Kind == rbac.PrincipalWorkload
	if !enabled {
		result = nil
	}

	res := &api.UserPermissions{
		Permissions: &result,
		Enabled:     enabled,
	}
	return res, nil
}

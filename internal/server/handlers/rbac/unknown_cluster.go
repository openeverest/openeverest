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
	"fmt"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// A request for a cluster that does not exist is answered 404 by the next
// handler. Most paths enforce before calling it, so only a caller the policy
// lets through learns that the cluster does not exist. Lists, and the reads
// keyed by an object they must fetch first, call it before they can enforce:
// for them, the 404 is passed on only to a caller who holds a grant for the
// action on the resource in that cluster. Anyone else gets what they would
// get for a cluster that exists: an empty list, or 403.

// holdsGrantIn reports whether the caller may hold a grant for action on
// any of resources in cluster: whether the policy can allow it on some
// object of theirs in that cluster.
func (h *rbacHandler) holdsGrantIn(ctx context.Context, cluster, action string, resources ...string) (bool, error) {
	user, err := h.userGetter(ctx)
	if err != nil {
		return false, err
	}
	for _, resource := range resources {
		scope, err := h.authorizer.Scope(ctx, user, rbac.ScopeRequest{
			Resource: resource,
			Action:   action,
			Object:   []string{cluster},
		})
		if err != nil {
			return false, fmt.Errorf("failed to get the scope of %s %s in cluster %s: %w", action, resource, cluster, err)
		}
		if scope != rbac.ScopeNone {
			return true, nil
		}
	}
	return false, nil
}

// hideUnknownCluster answers a list that failed with err. When err says
// cluster does not exist and the caller holds no grant there for action on
// any of resources, it returns empty, as for a cluster with nothing the
// caller can see. Otherwise it returns err.
func hideUnknownCluster[T any](ctx context.Context, h *rbacHandler, err error, empty T, cluster, action string, resources ...string) (T, error) {
	var none T
	if !handlers.IsClusterNotFound(err) {
		return none, err
	}
	held, grantErr := h.holdsGrantIn(ctx, cluster, action, resources...)
	if grantErr != nil {
		return none, grantErr
	}
	if held {
		return none, err
	}
	return empty, nil
}

// fetchError answers a read that failed with err before it could enforce
// action on resource. An object not found is denied, so a name can't be
// probed for, and so is a cluster that does not exist, unless the caller
// holds a grant for action on resource there.
func (h *rbacHandler) fetchError(ctx context.Context, err error, cluster, action, resource string) error {
	if handlers.IsClusterNotFound(err) {
		held, grantErr := h.holdsGrantIn(ctx, cluster, action, resource)
		if grantErr != nil {
			return grantErr
		}
		if held {
			return err
		}
		return ErrInsufficientPermissions
	}
	if k8serrors.IsNotFound(err) {
		return ErrInsufficientPermissions
	}
	return err
}

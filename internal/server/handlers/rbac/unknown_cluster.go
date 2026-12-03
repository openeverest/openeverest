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
	"strings"

	"github.com/casbin/casbin/v2/util"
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

// holdsGrantIn reports whether the caller holds a grant for action on any of
// resources that can match an object in cluster: a policy whose object's
// cluster segment matches it.
func (h *rbacHandler) holdsGrantIn(ctx context.Context, cluster, action string, resources ...string) (bool, error) {
	user, err := h.userGetter(ctx)
	if err != nil {
		return false, err
	}
	for _, sub := range append([]string{user.Subject}, user.Groups...) {
		perms, err := h.enforcer.GetImplicitPermissionsForUser(sub)
		if err != nil {
			return false, fmt.Errorf("failed to GetImplicitPermissionsForUser: %w", err)
		}
		for _, perm := range perms {
			if len(perm) != 4 || !globMatch(action, perm[2]) || !clusterSegmentMatches(perm[3], cluster) {
				continue
			}
			for _, resource := range resources {
				// A delegated token is refused anything its plugin did not declare.
				if user.Kind == rbac.PrincipalDelegated && !rbac.ActorAllows(user.ActorPermissions, resource, action) {
					continue
				}
				if globMatch(resource, perm[1]) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// clusterSegmentMatches reports whether the policy object pattern can match
// an object in cluster. Objects of a cluster have at least two segments, the
// first of them the cluster's name.
func clusterSegmentMatches(pattern, cluster string) bool {
	segment, _, found := strings.Cut(pattern, "/")
	return found && globMatch(cluster, segment)
}

// globMatch matches as the policy model's globMatch does.
func globMatch(value, pattern string) bool {
	ok, err := util.GlobMatch(value, pattern)
	return err == nil && ok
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

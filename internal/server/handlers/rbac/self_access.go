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

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// CreateSelfAccessReview needs no grant: every authenticated caller may ask
// what it may do itself.
//
// TODO(openeverest#3813): answer the items here, from the requirements
// table (openeverest#3812).
func (h *rbacHandler) CreateSelfAccessReview(ctx context.Context, review *api.SelfAccessReviewRequest) (*api.SelfAccessReview, error) {
	return h.next.CreateSelfAccessReview(ctx, review)
}

// GetWhoAmI tells the caller who it is: its identity from the token, the
// roles the policy binds to it and the number of rules that apply. It needs
// no grant, but a plugin acting for the user with a delegated token is
// refused, because a user's groups and roles are never shown to plugins
// (spec 013 §4.8).
func (h *rbacHandler) GetWhoAmI(ctx context.Context) (*api.WhoAmI, error) {
	user, err := h.userGetter(ctx)
	if err != nil {
		return nil, err
	}
	if user.Kind == rbac.PrincipalDelegated {
		h.log.Warnf("Delegated token refused who the user is: [%s via %s]", user.Subject, user.Actor)
		return nil, NewDeniedError(handlers.Cause{
			Reason:  handlers.ReasonPluginTokenDenied,
			Message: "a plugin acting for the user may not read who the user is",
		})
	}

	res, err := h.next.GetWhoAmI(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to GetWhoAmI: %w", err)
	}

	bindings, err := h.authorizer.Bindings(ctx, user)
	if err != nil && !errors.Is(err, rbac.ErrGrantsUnavailable) {
		return nil, fmt.Errorf("failed to get the user's bindings: %w", err)
	}

	res.Subject = user.Subject
	res.Issuer = user.Issuer
	res.Kind = api.WhoAmIKindLocal
	if user.IsSSO() {
		res.Kind = api.WhoAmIKindSso
	}
	res.Groups = make([]string, 0, len(user.Groups))
	res.Groups = append(res.Groups, user.Groups...)
	res.Roles = make([]api.WhoAmIRole, 0, len(bindings.Roles))
	for _, b := range bindings.Roles {
		role := api.WhoAmIRole{Name: b.Role, Via: api.WhoAmIRoleViaUser}
		if b.Group != "" {
			role.Via = api.WhoAmIRoleViaGroup
			role.Group = new(b.Group)
		}
		res.Roles = append(res.Roles, role)
	}
	res.EffectiveRules = bindings.Rules
	return res, nil
}

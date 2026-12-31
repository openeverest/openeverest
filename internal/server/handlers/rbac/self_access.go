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

	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// CreateSelfAccessReview answers, for each item, whether the caller may
// perform an operation, from the requirements table and the policy this
// handler enforces (see review.go). It needs no grant: every authenticated
// caller may ask what it may do itself.
//
// The rest of the chain runs first, so a malformed request is refused
// before any item is answered. The presets items ask to copy are listed
// through the rest of the chain too, once per scope, after read on each
// has been checked.
func (h *rbacHandler) CreateSelfAccessReview(ctx context.Context, review *api.SelfAccessReviewRequest) (*api.SelfAccessReview, error) {
	user, err := h.userGetter(ctx)
	if err != nil {
		return nil, err
	}
	res, err := h.next.CreateSelfAccessReview(ctx, review)
	if err != nil {
		return nil, err
	}
	// An authorization dry run asks only whether the caller may review,
	// which any authenticated caller may: the chain stopped it with no
	// answer to fill in.
	if handlers.IsAuthorizationDryRun(ctx) {
		return res, nil
	}
	r := &reviewer{authorizer: h.authorizer, user: user, presets: h.next}
	results := r.reviewAll(ctx, review.Items)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("the self-access review was cancelled: %w", err)
	}
	res.Items = make([]api.SelfAccessReviewAnswer, 0, len(review.Items))
	for i, result := range results {
		answer := oneVerdict(result.answer)
		if answer.Error != nil && (answer.Error.Reason == reviewInternalError || answer.Error.Reason == reviewUnavailable) {
			h.log.Errorf("Failed to answer review item %q of %s: %s", review.Items[i].Id, user.Subject, answer.Error.Message)
		}
		res.Items = append(res.Items, answer)
	}
	revision, err := h.authorizer.Revision(ctx, user)
	switch {
	case err == nil:
		res.Revision = new(string(revision))
	case !errors.Is(err, rbac.ErrRevisionUnavailable):
		return nil, fmt.Errorf("failed to get the authorization revision: %w", err)
	}
	return res, nil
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
		return nil, refusedToDelegated("call getWhoAmI")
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

// GetAuthorizationRevision answers with the caller's authorization
// revision, from the policy snapshot ctx pins: the one the
// OpenEverest-Authz-Revision header of the response carries. It needs no
// grant, and a plugin acting for the user gets its delegated token's own
// revision. The answer has no revision when the authorizer computes none.
func (h *rbacHandler) GetAuthorizationRevision(ctx context.Context) (*api.AuthorizationRevision, error) {
	user, err := h.userGetter(ctx)
	if err != nil {
		return nil, err
	}
	res, err := h.next.GetAuthorizationRevision(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to GetAuthorizationRevision: %w", err)
	}
	revision, err := h.authorizer.Revision(ctx, user)
	if err != nil && !errors.Is(err, rbac.ErrRevisionUnavailable) {
		return nil, fmt.Errorf("failed to get the authorization revision: %w", err)
	}
	if revision != "" {
		value := string(revision)
		res.Revision = &value
	}
	return res, nil
}

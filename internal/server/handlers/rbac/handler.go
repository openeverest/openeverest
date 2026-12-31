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
	"errors"
	"fmt"

	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// ErrInsufficientPermissions is returned when the user does not have sufficient permissions to perform the operation.
var ErrInsufficientPermissions = errors.New("insufficient permissions for performing the operation")

type rbacHandler struct {
	authorizer rbac.Authorizer
	log        *zap.SugaredLogger
	next       handlers.Handler
	userGetter func(ctx context.Context) (rbac.User, error)
}

// New returns a new RBAC handler that checks every request with
// authorizer.
//
//nolint:ireturn
func New(log *zap.SugaredLogger, authorizer rbac.Authorizer) handlers.Handler {
	return &rbacHandler{
		authorizer: authorizer,
		log:        log.With("handler", "rbac"),
		userGetter: rbac.GetUser,
	}
}

// SetNext sets the next handler to call in the chain.
func (h *rbacHandler) SetNext(next handlers.Handler) {
	h.next = next
}

func (h *rbacHandler) enforce(
	ctx context.Context,
	resource,
	action,
	object string,
) error {
	_, d, err := h.decide(ctx, rbac.Request{Resource: resource, Action: action, Object: object})
	if err != nil {
		return err
	}
	if !d.Allowed {
		return ErrInsufficientPermissions
	}
	return nil
}

// decide asks the authorizer whether the caller may perform req, and logs
// a denial. It returns the caller, for denials that name what was missing.
func (h *rbacHandler) decide(ctx context.Context, req rbac.Request) (rbac.User, rbac.Decision, error) {
	user, err := h.userGetter(ctx)
	if err != nil {
		return rbac.User{}, rbac.Decision{}, err
	}

	d, err := h.authorizer.Decide(ctx, user, req)
	if err != nil {
		return user, rbac.Decision{}, fmt.Errorf("enforce error: %w", err)
	}
	switch {
	case d.Allowed:
	case d.Reason == rbac.ReasonNotDeclaredByActor:
		h.log.Warnf("Delegated token outside the plugin's declared permissions: [%s via %s %s %s %s]", user.Subject, user.Actor, req.Resource, req.Action, req.Object)
	case user.Kind == rbac.PrincipalWorkload:
		h.log.Warnw("Plugin workload denied", "principal", user.Subject, "pluginUID", workloadUID(user), "reason", d.Reason, "resource", req.Resource, "action", req.Action, "object", req.Object)
	default:
		h.log.Warnf("Permission denied: [%s %s %s %s]", user.Subject, req.Resource, req.Action, req.Object)
	}
	return user, d, nil
}

// workloadUID returns the UID of the Plugin a workload principal is bound to.
func workloadUID(user rbac.User) string {
	if user.Workload == nil {
		return ""
	}
	return user.Workload.Plugin.UID
}

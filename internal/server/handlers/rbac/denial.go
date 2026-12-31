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
	"strings"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// A denied request is answered 403 with a cause for everything it lacks
// (spec 013 §4.5). A cause names a grant only for an object the request
// itself names: an object the handler had to fetch first, such as the
// instance a backup belongs to, is never named, and neither is a role or a
// group. Once the check of the request's own object has passed, the checks
// it implies run to the end and their denials are collected, so the caller
// learns every missing grant at once.

// DeniedError is a denial with its causes. It is an
// ErrInsufficientPermissions.
type DeniedError struct {
	causes []handlers.Cause
	// joined are the denials collected into this one.
	joined []error
}

// NewDeniedError returns the denial of a request for causes.
func NewDeniedError(causes ...handlers.Cause) *DeniedError {
	return &DeniedError{causes: causes}
}

func (e *DeniedError) Error() string {
	if len(e.causes) == 0 {
		return ErrInsufficientPermissions.Error()
	}
	reasons := make([]string, 0, len(e.causes))
	for _, cause := range e.causes {
		reason := cause.Message
		if cause.Field != "" {
			reason = cause.Field + ": " + reason
		}
		reasons = append(reasons, reason)
	}
	return ErrInsufficientPermissions.Error() + ": " + strings.Join(reasons, "; ")
}

// Is makes a denial an ErrInsufficientPermissions.
func (e *DeniedError) Is(target error) bool {
	return target == ErrInsufficientPermissions
}

// Unwrap returns the denials collected into this one.
func (e *DeniedError) Unwrap() []error {
	return e.joined
}

// Causes returns what the request lacks.
func (e *DeniedError) Causes() []handlers.Cause {
	return e.causes
}

// causer is a denial that names its causes.
type causer interface {
	error
	Causes() []handlers.Cause
}

// Denial returns the message and the causes of the denial err, a bare
// ErrInsufficientPermissions having none.
func Denial(err error) (string, []handlers.Cause) {
	var c causer
	if !errors.As(err, &c) {
		return ErrInsufficientPermissions.Error(), nil
	}
	return c.Error(), c.Causes()
}

func causesOf(err error) []handlers.Cause {
	_, causes := Denial(err)
	return causes
}

// notFoundOrDenied is the denial of an object that does not exist or that
// the caller may not see. The two are answered alike, so a name can't be
// probed for, and the answer names no grant, since the grant would depend on
// the object.
func notFoundOrDenied() error {
	return NewDeniedError(handlers.Cause{
		Reason:  handlers.ReasonNotFoundOrDenied,
		Message: "not found, or not permitted",
	})
}

// withField returns the denial err with field set on every cause that has
// none, or err if it is not a denial.
func withField(err error, field string) error {
	var denied *DeniedError
	if !errors.As(err, &denied) {
		return err
	}
	causes := make([]handlers.Cause, 0, len(denied.causes))
	for _, cause := range denied.causes {
		if cause.Field == "" {
			cause.Field = field
		}
		causes = append(causes, cause)
	}
	return &DeniedError{causes: causes, joined: denied.joined}
}

// denials collects the denials of the checks a request implies.
type denials struct {
	errs []error
}

// add records err if it is a denial and returns it otherwise, so the caller
// stops on a failure that is not one.
func (d *denials) add(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInsufficientPermissions) {
		d.errs = append(d.errs, err)
		return nil
	}
	return err
}

// err returns nil if nothing was denied, the denial if there is one, and a
// denial with the causes of all of them otherwise.
func (d *denials) err() error {
	switch len(d.errs) {
	case 0:
		return nil
	case 1:
		return d.errs[0]
	}
	joined := &DeniedError{joined: d.errs}
	for _, err := range d.errs {
		joined.causes = append(joined.causes, causesOf(err)...)
	}
	return joined
}

// grant describes, for a denial of a grant, how the denial names it.
type grant struct {
	// reason is the reason of the cause when the user lacks the grant.
	reason string
	// field is the path of the body field the grant is needed for.
	field string
	// unnamed is set when the object was read from a stored object rather
	// than named by the request, so the denial must not name it.
	unnamed bool
}

// require enforces action on resource for object, the object the request
// acts on, and names the grant if it is denied.
func (h *rbacHandler) require(ctx context.Context, resource, action, object string) error {
	return h.check(ctx, grant{reason: handlers.ReasonMissingPermission}, resource, action, object)
}

// requireAt is require for a grant on the request's object that the body
// field at field calls for.
func (h *rbacHandler) requireAt(ctx context.Context, field, resource, action, object string) error {
	return h.check(ctx, grant{reason: handlers.ReasonMissingPermission, field: field}, resource, action, object)
}

// requireRef is require for the object the reference at field names.
func (h *rbacHandler) requireRef(ctx context.Context, field, resource, action, object string) error {
	return h.check(ctx, grant{reason: handlers.ReasonReferenceNotPermitted, field: field}, resource, action, object)
}

// requireFetched enforces action on resource for object, which the handler
// read from an object it fetched, answering a denial as not found.
func (h *rbacHandler) requireFetched(ctx context.Context, resource, action, object string) error {
	err := h.enforce(ctx, resource, action, object)
	if errors.Is(err, ErrInsufficientPermissions) {
		return notFoundOrDenied()
	}
	return err
}

// requireDeclared refuses a plugin calling with a delegated or workload token
// what it did not declare, or what the workload ceiling never allows, before
// the handler fetches anything. Handlers that must fetch
// an object to know which grant it needs answer every later denial as not
// found, so a plugin's missing declaration is told here or not at all. A
// declaration names a resource and an action, not objects, so any object of
// the namespace asks the same question; the policy's answer for it is not
// used.
func (h *rbacHandler) requireDeclared(ctx context.Context, cluster, namespace, resource, action string) error {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, "*")
	user, d, err := h.decide(ctx, rbac.Request{Resource: resource, Action: action, Object: object})
	if err != nil {
		return err
	}
	if !rbac.IsPluginDeclarationDenial(d.Reason) {
		return nil
	}
	return pluginTokenDenied(user, d.Reason, "", handlers.Requirement{
		Resource:  resource,
		Action:    action,
		Cluster:   cluster,
		Namespace: namespace,
	})
}

// check enforces action on resource for object and, if it is denied, returns
// a denial naming the grant as g says.
func (h *rbacHandler) check(ctx context.Context, g grant, resource, action, object string) error {
	user, d, err := h.decide(ctx, rbac.Request{Resource: resource, Action: action, Object: object})
	if err != nil || d.Allowed {
		return err
	}
	return denialOf(user, d, g, handlers.NewRequirement(resource, action, object))
}

// denialOf returns the denial d of required to user, named as g says: the
// plugin's missing declaration if d says so, and else the grant the user
// lacks.
func denialOf(user rbac.User, d rbac.Decision, g grant, required handlers.Requirement) error {
	if g.unnamed {
		required.Namespace, required.Name = "", ""
	}
	if rbac.IsPluginDeclarationDenial(d.Reason) {
		return pluginTokenDenied(user, d.Reason, g.field, required)
	}
	cause := handlers.Cause{Reason: g.reason, Field: g.field}
	if g.unnamed {
		cause.Message = fmt.Sprintf("missing %s:%s on an object it refers to", required.Resource, required.Action)
	} else {
		cause.Message = "missing " + required.String()
		cause.Required = []handlers.Requirement{required}
	}
	return NewDeniedError(cause)
}

// refusedToDelegated is the denial, to a plugin calling with a delegated
// token, of what no plugin may do whatever the user holds
// (rbac.Operation.RefusesDelegated): it names no grant, as none lifts it.
func refusedToDelegated(what string) error {
	return NewDeniedError(handlers.Cause{
		Reason:  handlers.ReasonPluginTokenDenied,
		Message: "a plugin acting for the user may not " + what,
	})
}

// pluginTokenDenied returns the denial of required to a plugin calling with a
// delegated or workload token, for reason: its Plugin did not declare it, or
// the workload ceiling never allows it. A delegated token is told this
// whatever the user's own policy holds: the plugin may only learn what it
// declared.
func pluginTokenDenied(user rbac.User, reason rbac.DecisionReason, field string, required handlers.Requirement) error {
	var message string
	switch reason { //nolint:exhaustive // only plugin declaration denials reach here
	case rbac.ReasonOutsideWorkloadCeiling:
		message = fmt.Sprintf("plugin workloads may never use %s:%s", required.Resource, required.Action)
	case rbac.ReasonNotDeclaredByWorkload:
		message = fmt.Sprintf("%s does not declare %s:%s for its workload in cluster %s", user.Subject, required.Resource, required.Action, required.Cluster)
	default:
		message = fmt.Sprintf("%s does not declare %s:%s for the tokens it calls with", user.Actor, required.Resource, required.Action)
	}
	return NewDeniedError(handlers.Cause{
		Reason:   handlers.ReasonPluginTokenDenied,
		Message:  message,
		Field:    field,
		Required: []handlers.Requirement{required},
	})
}

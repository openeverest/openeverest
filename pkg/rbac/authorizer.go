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
)

// Authorizer answers authorization questions about a user (spec 013
// §4.11). The handler chain, the plugin proxy and the event filters reach
// the policy only through it, and no type of the policy engine crosses it,
// so the engine and the policy store stay replaceable.
//
// Every answer comes from one policy snapshot, which is never changed once
// it is answering: a policy reload builds a new snapshot and swaps it in.
// A context returned by Pin carries the snapshot that was current when it
// was pinned, and every call made with it, or with a context derived from
// it, answers from that snapshot, so the checks of one request never see
// two policies. A context that was never pinned is answered from the
// snapshot current at the time of the call.
//
// An Authorizer is safe for concurrent use.
type Authorizer interface {
	// Pin returns a copy of ctx that answers from the snapshot current
	// now, replacing any snapshot ctx already carries.
	Pin(ctx context.Context) context.Context

	// Decide answers whether user may perform req: whether a rule held
	// by the user's subject, one of its groups, or a role either holds
	// allows it. A delegated user token is also limited to what its
	// acting plugin declared (spec 005 §4.12).
	Decide(ctx context.Context, user User, req Request) (Decision, error)

	// Scope answers, from the policy alone, whether user may perform an
	// action on every, some or none of the objects in a position, such
	// as every instance in a namespace (spec 013 §4.10). It never lists
	// objects.
	//
	// The answer is exact for none: every object in the scope is then
	// denied by Decide. This version answers all only when enforcement is
	// disabled, and some otherwise, which asks per object.
	// TODO(openeverest#3807): answer all for a grant that covers the
	// whole scope, with property tests for none and all.
	Scope(ctx context.Context, user User, req ScopeRequest) (ScopeResult, error)

	// Explain answers like Decide, and lists the rules that allow req,
	// in the order of Grants. It is the "why" behind a decision, for
	// access reviews and denials.
	Explain(ctx context.Context, user User, req Request) (Explanation, error)

	// Grants lists the rules user holds, resolved through its groups and
	// roles, each once, ordered by resource, action, object and holder.
	// For a delegated user token, a rule is narrowed to the resource and
	// action pairs its acting plugin declared that the rule's patterns
	// match. It is what GET /permissions shows, never a decision input:
	// an engine that cannot list its rules may answer
	// ErrGrantsUnavailable.
	Grants(ctx context.Context, user User) ([]Grant, error)

	// Bindings lists the roles the policy binds to user and counts the
	// rules that apply to it, for GET /whoami. It is never a decision
	// input. An engine that cannot list them may answer
	// ErrGrantsUnavailable.
	Bindings(ctx context.Context, user User) (UserBindings, error)

	// Revision returns a value that changes when, and only when, user's
	// effective access changes (the Everest-Authz-Revision header, spec
	// 013 §4.10).
	//
	// The value is opaque. It is derived from the vocabulary version, the
	// evaluator version, the subject kind and the user's resolved rules
	// after any narrowing, and from nothing about other users, so no user
	// observes another's policy edits through it. It is taken from the
	// snapshot ctx pins, and is identical across replicas that loaded the
	// same policy: an HMAC keyed from the session signing key. Rotating
	// that key changes every value once. An Authorizer without a key
	// answers ErrRevisionUnavailable.
	Revision(ctx context.Context, user User) (Revision, error)
}

// Request is one authorization question: may the user perform Action on
// Object, an object of Resource.
type Request struct {
	Resource string
	Action   string
	// Object is the object's RBAC name: name, cluster/name or
	// cluster/namespace/name by the resource's scope tier (spec 013 §4.2).
	// ObjectName, ClusterObjectName and ClusterNamespacedObjectName build
	// it.
	Object string
}

// String returns the request as resource:action:object.
func (r Request) String() string {
	return r.Resource + ":" + r.Action + ":" + r.Object
}

// DecisionReason says why a request was allowed or denied.
type DecisionReason string

const (
	// ReasonGranted is a request a rule the user holds allows.
	ReasonGranted DecisionReason = "Granted"
	// ReasonEnforcementDisabled is a request allowed because RBAC is
	// disabled in the RBAC ConfigMap.
	ReasonEnforcementDisabled DecisionReason = "EnforcementDisabled"
	// ReasonNoGrant is a request no rule the user holds allows.
	ReasonNoGrant DecisionReason = "NoGrant"
	// ReasonNotDeclaredByActor is a request with a delegated user token
	// whose acting plugin did not declare the request's resource and
	// action, whatever the user's own rules allow.
	ReasonNotDeclaredByActor DecisionReason = "NotDeclaredByActor"
)

// Decision is the answer to a Request.
type Decision struct {
	Allowed bool
	Reason  DecisionReason
}

// ScopeResult is the answer to a ScopeRequest.
type ScopeResult string

const (
	// ScopeAll means every object in the scope is allowed.
	ScopeAll ScopeResult = "all"
	// ScopeSome means anything else: ask per object. It does not mean
	// that some object is allowed.
	ScopeSome ScopeResult = "some"
	// ScopeNone means no object in the scope is allowed.
	ScopeNone ScopeResult = "none"
)

// Unbound is an object segment of a ScopeRequest that takes any value.
const Unbound = ""

// ScopeRequest asks whether the user may perform Action on the objects of
// Resource whose RBAC name has the segments of Object: the cluster, then
// the namespace, then the name, as far as the resource's scope tier has
// them. An Unbound segment, and every segment past the end of Object,
// takes any value: {Resource: instances, Object: [prod, dev]} asks about
// every instance in the dev namespace of the prod cluster.
type ScopeRequest struct {
	Resource string
	Action   string
	Object   []string
}

// Grant is a rule a user holds.
type Grant struct {
	// Holder is who the rule is written for: the user's subject, one of
	// its groups, or a role either holds. It is provenance for whoever
	// administers the policy; GET /permissions does not show it.
	Holder string
	// Resource, Action and Object are the rule's patterns.
	Resource string
	Action   string
	Object   string
}

// UserBindings is what the policy binds to a user.
type UserBindings struct {
	// Roles are the roles the user holds, directly or through another
	// role, once for each of its subject and groups that holds them.
	Roles []RoleBinding
	// Rules is the number of rules that apply to the user, as Grants
	// lists them. It is nil when they do not decide what the user may do:
	// while enforcement is disabled, every request is allowed.
	Rules *int
}

// RoleBinding is a role a user holds.
type RoleBinding struct {
	Role string
	// Group is the group that holds the role, or empty when the user's
	// subject does.
	Group string
}

// Explanation is a Decision with the rules behind it.
type Explanation struct {
	Decision

	// MatchedBy lists the rules that allow the request. It is empty unless
	// the request is allowed by a rule (ReasonGranted).
	MatchedBy []Grant
}

// Revision is an opaque value that changes when a user's effective access
// changes.
type Revision string

var (
	// ErrRevisionUnavailable is returned by an Authorizer that has no key
	// to compute revisions with.
	ErrRevisionUnavailable = errors.New("authorization revisions are not available")
	// ErrGrantsUnavailable is returned by an Authorizer that cannot list
	// the rules a user holds.
	ErrGrantsUnavailable = errors.New("listing grants is not available")
)

// subjects returns the user's subject and groups: the subjects whose
// rules apply to the user.
func (u User) subjects() []string {
	return append([]string{u.Subject}, u.Groups...)
}

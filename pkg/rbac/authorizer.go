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
	// objects. It is ScopeOperation for an operation with one
	// requirement, whose object is named by req.Object.
	Scope(ctx context.Context, user User, req ScopeRequest) (ScopeResult, error)

	// ScopeOperation answers, from the policy alone, whether user may
	// perform an operation, that is every one of its requirements, on
	// every, some or none of the objects its unbound parameters range
	// over (spec 013 §4.10). It never lists objects.
	//
	//   - all: for each requirement, one rule the user holds covers the
	//     requirement's object whatever values the unbound parameters
	//     take, so Decide allows every requirement for every value.
	//     Rules that each cover only part of the scope never answer all,
	//     even together.
	//   - none: no values of the unbound parameters let Decide allow
	//     every requirement: one requirement has no rule that can match,
	//     or the rules that can are on values that no single value of a
	//     shared parameter matches together.
	//   - some: anything else. It asks per object; it does not mean that
	//     some object is allowed.
	//
	// Both all and none hold for every value of an unbound parameter that
	// has no '/' and is not empty, DNS-1123 name or not. A question with
	// every parameter bound is answered all or none: allowed or denied.
	// An Authorizer that cannot settle none cheaply answers some, which is
	// never wrong. One backed in part by a decision point that cannot
	// answer for a scope, such as an external one unioned with the policy
	// (spec 013 §7.5), answers as ScopeResult.UnionedWithOpaque says.
	ScopeOperation(ctx context.Context, user User, req OperationRequest) (ScopeResult, error)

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

// ScopeResult is the answer to a ScopeRequest or an OperationRequest.
type ScopeResult string

const (
	// ScopeAll means every object in the scope is allowed: one rule
	// covers each requirement for the whole scope.
	ScopeAll ScopeResult = "all"
	// ScopeSome means anything else: ask per object. It does not mean
	// that some object is allowed.
	ScopeSome ScopeResult = "some"
	// ScopeNone means no object in the scope is allowed: no values of
	// the unbound parameters let every requirement be allowed.
	ScopeNone ScopeResult = "none"
)

// UnionedWithOpaque returns r, the policy's answer for a scope, as it
// stands once the policy is unioned with a decision point that can only
// add allows and cannot answer for a scope, such as an external one
// (spec 013 §7.5): all stays all, because an added allow takes nothing
// away, but none becomes some, because that decision point may allow an
// object the policy does not.
func (r ScopeResult) UnionedWithOpaque() ScopeResult {
	if r == ScopeNone {
		return ScopeSome
	}
	return r
}

// Unbound is an object segment of a ScopeRequest, or a parameter of an
// OperationRequest, that takes any value.
const Unbound = ""

// ScopeRequest asks whether the user may perform Action on the objects of
// Resource whose RBAC name has the segments of Object: the cluster, then
// the namespace, then the name, as far as the resource's scope tier has
// them. An Unbound segment, and every segment past the end of Object,
// takes any value: {Resource: instances, Object: [prod, dev]} asks about
// every instance in the dev namespace of the prod cluster. A bound
// segment is a value, never a pattern: a `*` in it is matched as the
// character `*`, as Decide does, which only a rule granting every value in
// that position matches.
type ScopeRequest struct {
	Resource string
	Action   string
	Object   []string
}

// OperationCheck is one check an operation makes: Action on the object of
// Resource that Object names.
type OperationCheck struct {
	Resource string
	Action   string
	// Object is a template of the object's RBAC name, with the segments
	// of the resource's scope tier (spec 013 §4.2), such as
	// "{cluster}/{namespace}/{name}". Each segment is either a parameter,
	// a name in braces, or a value; a value is never a pattern and holds
	// no `*`.
	Object string
}

// OperationRequest asks whether the user may perform an operation, every
// one of Requirements, on the objects that Params name. Requirements that
// name the same parameter take the same value for it: an operation that
// reads its source and creates its target in one namespace names
// {namespace} in both. A parameter missing from Params, or Unbound, takes
// any value; a bound one is a value, never a pattern, and holds no '/'.
// Every parameter in Params must be named by a requirement.
type OperationRequest struct {
	Requirements []OperationCheck
	Params       map[string]string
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

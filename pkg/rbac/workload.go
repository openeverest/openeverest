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

	"github.com/golang-jwt/jwt/v5"

	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
)

// A plugin workload is an in-cluster daemon calling the API as itself, with
// no user behind it (spec 003 §10.4). Its principal is the subject
// plugin:<cluster>/<name> bound to the Plugin's UID, and what it may do is
// decided by the ceiling in this file, not by the user RBAC policy:
//
//   - read and read-events on a resource that holds no credentials are
//     allowed, cluster-wide within the Plugin's cluster, when the Plugin's
//     current spec.access.workload.permissions names that exact pair;
//   - read on platform-events, which holds personal data, also needs a rule
//     the policy writes directly for the plugin's subject, naming that
//     resource and action exactly;
//   - everything else is denied, whatever is declared or granted: every
//     other action, anything on secrets, and every resource or action the
//     tables below do not classify.
//
// The ceiling holds whether enforcement is enabled in the RBAC ConfigMap or
// not, and default roles, groups and wildcard rules never widen it.

// PrincipalWorkload is an autonomous plugin workload. Its value is the
// principal_type claim of its tokens.
const PrincipalWorkload PrincipalKind = plugintoken.PrincipalTypePlugin

// Workload is the server-verified state of a plugin workload token: the
// Plugin it identifies and that Plugin's current workload declaration, never
// its delegated one.
type Workload struct {
	Plugin      plugintoken.PluginRef
	Permissions []plugintoken.Permission
}

type workloadCtxKey struct{}

// WithWorkload stores the verified state of a plugin workload token in ctx.
func WithWorkload(ctx context.Context, w Workload) context.Context {
	return context.WithValue(ctx, workloadCtxKey{}, w)
}

func workloadFromContext(ctx context.Context) (Workload, bool) {
	w, ok := ctx.Value(workloadCtxKey{}).(Workload)
	return w, ok
}

// NewWorkloadUser returns the principal of a plugin workload.
func NewWorkloadUser(w Workload) User {
	return User{Subject: w.Plugin.Subject(), Kind: PrincipalWorkload, Workload: &w}
}

const (
	// ReasonNotDeclaredByWorkload is a request from a plugin workload whose
	// Plugin does not declare the request's resource and action for its
	// workload, or whose object is in another cluster.
	ReasonNotDeclaredByWorkload DecisionReason = "NotDeclaredByWorkload"
	// ReasonOutsideWorkloadCeiling is a request from a plugin workload that
	// the workload ceiling never allows, whatever is declared or granted.
	ReasonOutsideWorkloadCeiling DecisionReason = "OutsideWorkloadCeiling"
	// ReasonDeclaredByWorkload is a request from a plugin workload allowed
	// because its Plugin declares it, within the ceiling.
	ReasonDeclaredByWorkload DecisionReason = "DeclaredByWorkload"
)

// IsPluginDeclarationDenial reports whether a decision denies a plugin
// token, delegated or workload, what its Plugin did not declare or what the
// workload ceiling never allows, rather than what the policy does not grant.
func IsPluginDeclarationDenial(reason DecisionReason) bool {
	return reason == ReasonNotDeclaredByActor ||
		reason == ReasonNotDeclaredByWorkload ||
		reason == ReasonOutsideWorkloadCeiling
}

// workloadClass is how the workload ceiling treats a resource.
type workloadClass int

const (
	// workloadSensitive is a resource that holds credentials: a workload
	// may do nothing on it.
	workloadSensitive workloadClass = iota + 1
	// workloadReadable is a resource without credentials: a workload may
	// read it and its events if it declares so.
	workloadReadable
	// workloadPersonal is a resource with personal data: a workload may
	// read it if it declares so and the policy grants it directly.
	workloadPersonal
)

// workloadResources classifies every API resource for the workload ceiling.
// A resource missing here is denied to workloads, and
// TestWorkloadCeilingClassifiesEveryResource fails until it is added.
//
//nolint:gochecknoglobals // immutable lookup table
var workloadResources = map[string]workloadClass{
	ResourceBackupClasses:          workloadReadable,
	ResourceBackupImports:          workloadReadable,
	ResourceBackupStorageClasses:   workloadReadable,
	ResourceBackupStorages:         workloadReadable,
	ResourceBackups:                workloadReadable,
	ResourceClusterInstancePresets: workloadReadable,
	ResourceClusters:               workloadReadable,
	ResourceConfigMaps:             workloadReadable,
	ResourceInstalledExtensions:    workloadReadable,
	ResourceInstancePresets:        workloadReadable,
	// Read on instances never shows connection credentials: those need
	// read-connection, which the ceiling never allows.
	ResourceInstances:              workloadReadable,
	ResourceMonitoringBindings:     workloadReadable,
	ResourceMonitoringClasses:      workloadReadable,
	ResourceMonitoringDestinations: workloadReadable,
	ResourceNamespaces:             workloadReadable,
	ResourcePlugins:                workloadReadable,
	ResourceProviders:              workloadReadable,
	ResourceRestores:               workloadReadable,
	ResourceStorageClasses:         workloadReadable,
	ResourceSecrets:                workloadSensitive,
	ResourcePlatformEvents:         workloadPersonal,
}

// workloadActions says, for every RBAC action, whether the ceiling can ever
// allow it to a workload. An action missing here is denied, and
// TestWorkloadCeilingClassifiesEveryAction fails until it is added.
//
//nolint:gochecknoglobals // immutable lookup table
var workloadActions = map[string]bool{
	ActionRead:       true,
	ActionReadEvents: true,
	// Writes, using a plugin or a Secret, and reading credentials.
	ActionCreate:           false,
	ActionCreateFromPreset: false,
	ActionUpdate:           false,
	ActionDelete:           false,
	ActionUse:              false,
	ActionReadConnection:   false,
	// A declaration names exact pairs, never patterns.
	ActionAll: false,
}

// workloadCeiling is what the ceiling allows a workload to do with action
// on resource.
type workloadCeiling int

const (
	ceilingNever workloadCeiling = iota
	// ceilingDeclared allows the pair if the Plugin declares it.
	ceilingDeclared
	// ceilingDirectGrant allows the pair if the Plugin declares it and the
	// policy grants it directly to the plugin's subject.
	ceilingDirectGrant
)

func workloadCeilingFor(resource, action string) workloadCeiling {
	if !workloadActions[action] {
		return ceilingNever
	}
	switch workloadResources[resource] {
	case workloadSensitive:
		return ceilingNever
	case workloadReadable:
		return ceilingDeclared
	case workloadPersonal:
		if action == ActionRead {
			return ceilingDirectGrant
		}
		return ceilingNever
	default:
		return ceilingNever
	}
}

// workloadDeclares reports whether a workload declares exactly action on
// resource. A pattern never matches, as for delegated tokens.
func workloadDeclares(w *Workload, resource, action string) bool {
	return w != nil && ActorAllows(w.Permissions, resource, action)
}

// workloadOwnCluster reports whether object, an RBAC object of resource, is
// in the workload's cluster: its cluster segment, the name of a cluster, is
// the Plugin's cluster. platform-events have no cluster.
func workloadOwnCluster(w *Workload, resource, object string) bool {
	if resource == ResourcePlatformEvents {
		return true
	}
	cluster, _, _ := strings.Cut(object, "/")
	return cluster == w.Plugin.Cluster
}

// decideWorkload decides req for a plugin workload.
func (s *policySnapshot) decideWorkload(user User, req Request) (Decision, error) {
	w := user.Workload
	ceiling := workloadCeilingFor(req.Resource, req.Action)
	switch {
	case w == nil:
		return Decision{Reason: ReasonNotDeclaredByWorkload}, nil
	case ceiling == ceilingNever:
		return Decision{Reason: ReasonOutsideWorkloadCeiling}, nil
	case !workloadDeclares(w, req.Resource, req.Action) || !workloadOwnCluster(w, req.Resource, req.Object):
		return Decision{Reason: ReasonNotDeclaredByWorkload}, nil
	case ceiling == ceilingDeclared:
		return Decision{Allowed: true, Reason: ReasonDeclaredByWorkload}, nil
	}
	rules, err := s.directGrants(user, req.Resource, req.Action)
	if err != nil {
		return Decision{}, err
	}
	for _, r := range rules {
		if globMatch(req.Object, r.Object) {
			return Decision{Allowed: true, Reason: ReasonGranted}, nil
		}
	}
	return Decision{Reason: ReasonNoGrant}, nil
}

// directGrants returns the rules the policy writes for the user's own
// subject on exactly resource and action: not through a role or a group,
// and not with a pattern in place of either.
func (s *policySnapshot) directGrants(user User, resource, action string) ([]Grant, error) {
	perms, err := s.enforcer.GetPermissionsForUser(user.Subject)
	if err != nil {
		return nil, fmt.Errorf("resolve the rules of %s: %w", user.Subject, err)
	}
	var out []Grant
	for _, perm := range perms {
		if len(perm) != policyLineTerms {
			return nil, fmt.Errorf("rule %v has %d values, want %d", perm, len(perm), policyLineTerms)
		}
		if perm[termSubject] != user.Subject || perm[termResource] != resource || perm[termAction] != action {
			continue
		}
		out = append(out, Grant{
			Holder:   perm[termSubject],
			Resource: perm[termResource],
			Action:   perm[termAction],
			Object:   perm[termObject],
		})
	}
	return out, nil
}

// scopeWorkload answers a ScopeRequest for a plugin workload. It is exact
// for none; otherwise it asks per object.
func (s *policySnapshot) scopeWorkload(user User, req ScopeRequest) (ScopeResult, error) {
	d, err := s.decideWorkload(user, Request{Resource: req.Resource, Action: req.Action, Object: workloadScopeObject(user, req)})
	if err != nil {
		return "", err
	}
	if !d.Allowed {
		return ScopeNone, nil
	}
	return ScopeSome, nil
}

// workloadScopeObject returns an object of the scope that stands for all of
// them to the ceiling: one in the scope's cluster, or in the workload's if
// the cluster is unbound. Its other segments do not matter but to a direct
// grant, which matches them as patterns, and a bound segment is kept.
func workloadScopeObject(user User, req ScopeRequest) string {
	arity, _ := objectArity(req.Resource)
	segments := make([]string, arity)
	for i := range segments {
		segments[i] = "*"
		if i < len(req.Object) && req.Object[i] != Unbound {
			segments[i] = req.Object[i]
		}
	}
	if user.Workload != nil && req.Resource != ResourcePlatformEvents && (len(req.Object) == 0 || req.Object[0] == Unbound) {
		segments[0] = user.Workload.Plugin.Cluster
	}
	return ObjectName(segments...)
}

// grantsWorkload lists what a plugin workload may do: each declared pair
// the ceiling allows, on every object of its cluster, and for a pair that
// also needs a direct grant, on the objects that grant names.
func (s *policySnapshot) grantsWorkload(user User) ([]Grant, error) {
	w := user.Workload
	if w == nil {
		return nil, nil
	}
	var out []Grant
	seen := make(map[Grant]struct{})
	add := func(g Grant) {
		if _, ok := seen[g]; !ok {
			seen[g] = struct{}{}
			out = append(out, g)
		}
	}
	for _, p := range w.Permissions {
		switch workloadCeilingFor(p.Resource, p.Verb) {
		case ceilingDeclared:
			add(Grant{Holder: user.Subject, Resource: p.Resource, Action: p.Verb, Object: workloadClusterObjects(w, p.Resource)})
		case ceilingDirectGrant:
			rules, err := s.directGrants(user, p.Resource, p.Verb)
			if err != nil {
				return nil, err
			}
			for _, r := range rules {
				add(r)
			}
		case ceilingNever:
		}
	}
	return out, nil
}

// workloadClusterObjects returns the object pattern of every object of
// resource in the workload's cluster.
func workloadClusterObjects(w *Workload, resource string) string {
	arity, _ := objectArity(resource)
	segments := make([]string, 0, arity)
	segments = append(segments, w.Plugin.Cluster)
	for range arity - 1 {
		segments = append(segments, "*")
	}
	return ObjectName(segments...)
}

// explainWorkload explains a decision for a plugin workload. A request
// allowed by its declaration alone is matched by no rule.
func (s *policySnapshot) explainWorkload(user User, req Request) (Explanation, error) {
	d, err := s.decideWorkload(user, req)
	if err != nil {
		return Explanation{}, err
	}
	exp := Explanation{Decision: d}
	if d.Reason != ReasonGranted {
		return exp, nil
	}
	rules, err := s.directGrants(user, req.Resource, req.Action)
	if err != nil {
		return Explanation{}, err
	}
	for _, r := range rules {
		if globMatch(req.Object, r.Object) {
			exp.MatchedBy = append(exp.MatchedBy, r)
		}
	}
	return exp, nil
}

// workloadUser returns the principal of a plugin workload token, whose
// claims are claims. The token must have been admitted: its Plugin, as it
// is now, stored in ctx by WithWorkload.
func workloadUser(ctx context.Context, claims jwt.MapClaims) (User, error) {
	ref, _, ok := plugintoken.WorkloadPrincipal(claims)
	if !ok {
		return User{}, plugintoken.ErrInvalidPrincipal
	}
	w, ok := workloadFromContext(ctx)
	if !ok || w.Plugin != ref {
		return User{}, errors.New("plugin workload token was not admitted")
	}
	return NewWorkloadUser(w), nil
}

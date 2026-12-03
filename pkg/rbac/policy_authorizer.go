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
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/util"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes/informer"
	readeradapter "github.com/openeverest/openeverest/v2/pkg/rbac/io-reader-adapter"
)

// PolicyAuthorizer is the Authorizer for the policy in the RBAC ConfigMap.
type PolicyAuthorizer struct {
	current atomic.Pointer[policySnapshot]
	log     *zap.SugaredLogger
}

var _ Authorizer = (*PolicyAuthorizer)(nil)

// policySnapshot is one loaded policy: its rules, the admin rules, and
// whether enforcement is enabled. It is complete before it is published
// and never changed after, so it can answer concurrently without locks.
type policySnapshot struct {
	enforcer *casbin.Enforcer
	enabled  bool
}

// NewAuthorizer returns an Authorizer for the policy the RBAC ConfigMap
// holds now. It does not follow changes to the ConfigMap;
// NewAuthorizerWithRefresh does.
func NewAuthorizer(ctx context.Context, kubeConnector kubernetes.KubernetesConnector, l *zap.SugaredLogger) (*PolicyAuthorizer, error) {
	cm, err := kubeConnector.GetConfigMap(ctx, types.NamespacedName{
		Namespace: kubeConnector.Namespace(),
		Name:      common.EverestRBACConfigMapName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get RBAC ConfigMap: %w", err)
	}
	snapshot, dropped, err := newSnapshot(cm)
	if err != nil {
		return nil, err
	}
	logDroppedRules(l, dropped)
	a := &PolicyAuthorizer{log: l}
	a.current.Store(snapshot)
	return a, nil
}

// NewAuthorizerWithRefresh returns an Authorizer for the policy in the
// RBAC ConfigMap that reloads the policy whenever the ConfigMap changes,
// until ctx is done.
func NewAuthorizerWithRefresh(ctx context.Context, kubeConnector kubernetes.KubernetesConnector, l *zap.SugaredLogger) (*PolicyAuthorizer, error) {
	a, err := NewAuthorizer(ctx, kubeConnector, l)
	if err != nil {
		return nil, err
	}
	inf, err := informer.New(
		informer.WithConfig(kubeConnector.Config()),
		informer.WithLogger(l),
		informer.Watches(&corev1.ConfigMap{}, kubeConnector.Namespace()),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create RBAC ConfigMap informer: %w", err)
	}
	reload := func(obj any) {
		cm, ok := obj.(*corev1.ConfigMap)
		if !ok || cm.GetName() != common.EverestRBACConfigMapName {
			return
		}
		a.reload(cm)
	}
	// The informer adds the ConfigMap when it starts: reloading then picks
	// up a change made since NewAuthorizer read it.
	inf.OnAdd(reload)
	inf.OnUpdate(func(_, newObj any) { reload(newObj) })
	if err := inf.Start(ctx, &corev1.ConfigMap{}); err != nil {
		return nil, fmt.Errorf("failed to watch RBAC ConfigMap: %w", err)
	}
	return a, nil
}

// newSnapshot builds a snapshot of the policy in cm: exactly the content
// it validates, never a copy fetched again. It rejects an invalid policy,
// and drops the lines that can never match, returning them.
func newSnapshot(cm *corev1.ConfigMap) (*policySnapshot, []DroppedRule, error) {
	policy, ok := cm.Data["policy.csv"]
	if !ok {
		return nil, nil, errors.New("policy.csv not found in ConfigMap")
	}
	adapter := &readeradapter.Adapter{}
	adapter.SetContent(policy)
	enforcer, dropped, err := newEnforcer(adapter)
	if err != nil {
		return nil, nil, err
	}
	return &policySnapshot{enforcer: enforcer, enabled: IsEnabled(cm)}, dropped, nil
}

type pinKey struct{}

// pin is a snapshot pinned in a context, with the Authorizer it belongs
// to: another Authorizer's snapshot is never used.
type pin struct {
	owner    *PolicyAuthorizer
	snapshot *policySnapshot
}

// Pin implements Authorizer.
func (a *PolicyAuthorizer) Pin(ctx context.Context) context.Context {
	return context.WithValue(ctx, pinKey{}, pin{owner: a, snapshot: a.current.Load()})
}

// Decide implements Authorizer.
func (a *PolicyAuthorizer) Decide(ctx context.Context, user User, req Request) (Decision, error) {
	return a.snapshot(ctx).decide(user, req)
}

// Scope implements Authorizer.
func (a *PolicyAuthorizer) Scope(ctx context.Context, user User, req ScopeRequest) (ScopeResult, error) {
	return a.snapshot(ctx).scope(user, req)
}

// Explain implements Authorizer.
func (a *PolicyAuthorizer) Explain(ctx context.Context, user User, req Request) (Explanation, error) {
	return a.snapshot(ctx).explain(user, req)
}

// Grants implements Authorizer.
func (a *PolicyAuthorizer) Grants(ctx context.Context, user User) ([]Grant, error) {
	return a.snapshot(ctx).grants(user)
}

// Bindings implements Authorizer.
func (a *PolicyAuthorizer) Bindings(ctx context.Context, user User) (UserBindings, error) {
	return a.snapshot(ctx).bindings(user)
}

// Revision implements Authorizer. It always answers ErrRevisionUnavailable
// for now (openeverest#3808).
func (a *PolicyAuthorizer) Revision(_ context.Context, _ User) (Revision, error) {
	return "", ErrRevisionUnavailable
}

// reload swaps in a snapshot of the policy in cm. If the policy is
// invalid, it keeps the current one. The current snapshot is never
// changed, so a check never sees a policy half loaded, such as one
// without the admin rules.
func (a *PolicyAuthorizer) reload(cm *corev1.ConfigMap) {
	snapshot, dropped, err := newSnapshot(cm)
	if err != nil {
		a.log.Errorf("Invalid RBAC policy detected, keeping the previous policy: %s", err)
		return
	}
	logDroppedRules(a.log, dropped)
	a.current.Store(snapshot)
}

// snapshot returns the snapshot ctx pins, or else the current one.
func (a *PolicyAuthorizer) snapshot(ctx context.Context) *policySnapshot {
	if p, ok := ctx.Value(pinKey{}).(pin); ok && p.owner == a {
		return p.snapshot
	}
	return a.current.Load()
}

func (s *policySnapshot) decide(user User, req Request) (Decision, error) {
	// A plugin acting for the user with a delegated token may do only
	// what it declared, on top of what the user's own policy allows.
	if user.Kind == PrincipalDelegated && !ActorAllows(user.ActorPermissions, req.Resource, req.Action) {
		return Decision{Reason: ReasonNotDeclaredByActor}, nil
	}
	if !s.enabled {
		return Decision{Allowed: true, Reason: ReasonEnforcementDisabled}, nil
	}
	for _, sub := range user.subjects() {
		ok, err := s.enforcer.Enforce(sub, req.Resource, req.Action, req.Object)
		if err != nil {
			return Decision{}, fmt.Errorf("enforce %s: %w", req, err)
		}
		if ok {
			return Decision{Allowed: true, Reason: ReasonGranted}, nil
		}
	}
	return Decision{Reason: ReasonNoGrant}, nil
}

// rules returns the rules the user's subject and groups hold, directly or
// through roles, each once, without narrowing them for a delegated token.
func (s *policySnapshot) rules(user User) ([]Grant, error) {
	var out []Grant
	seen := make(map[Grant]struct{})
	for _, sub := range user.subjects() {
		perms, err := s.enforcer.GetImplicitPermissionsForUser(sub)
		if err != nil {
			return nil, fmt.Errorf("resolve the rules of %s: %w", sub, err)
		}
		for _, perm := range perms {
			if len(perm) != policyLineTerms {
				return nil, fmt.Errorf("rule %v has %d values, want %d", perm, len(perm), policyLineTerms)
			}
			g := Grant{
				Holder:   perm[termSubject],
				Resource: perm[termResource],
				Action:   perm[termAction],
				Object:   perm[termObject],
			}
			if _, ok := seen[g]; ok {
				continue
			}
			seen[g] = struct{}{}
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *policySnapshot) grants(user User) ([]Grant, error) {
	rules, err := s.rules(user)
	if err != nil || user.Kind != PrincipalDelegated {
		return rules, err
	}
	// A delegated token is refused anything its plugin did not declare,
	// so report only what both allow.
	var out []Grant
	seen := make(map[Grant]struct{})
	for _, r := range rules {
		for _, ra := range ActorNarrow(user.ActorPermissions, r.Resource, r.Action) {
			g := Grant{Holder: r.Holder, Resource: ra[0], Action: ra[1], Object: r.Object}
			if _, ok := seen[g]; ok {
				continue
			}
			seen[g] = struct{}{}
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *policySnapshot) bindings(user User) (UserBindings, error) {
	var b UserBindings
	seen := make(map[RoleBinding]struct{})
	for i, sub := range user.subjects() {
		roles, err := s.enforcer.GetImplicitRolesForUser(sub)
		if err != nil {
			return UserBindings{}, fmt.Errorf("resolve the roles of %s: %w", sub, err)
		}
		group := ""
		if i > 0 {
			group = sub
		}
		for _, role := range roles {
			rb := RoleBinding{Role: role, Group: group}
			if _, ok := seen[rb]; ok {
				continue
			}
			seen[rb] = struct{}{}
			b.Roles = append(b.Roles, rb)
		}
	}
	slices.SortFunc(b.Roles, func(x, y RoleBinding) int {
		return cmp.Or(cmp.Compare(x.Group, y.Group), cmp.Compare(x.Role, y.Role))
	})
	if !s.enabled {
		return b, nil
	}
	grants, err := s.grants(user)
	if err != nil {
		return UserBindings{}, err
	}
	b.Rules = new(len(grants))
	return b, nil
}

func (s *policySnapshot) explain(user User, req Request) (Explanation, error) {
	d, err := s.decide(user, req)
	if err != nil {
		return Explanation{}, err
	}
	exp := Explanation{Decision: d}
	if d.Reason != ReasonGranted {
		return exp, nil
	}
	rules, err := s.rules(user)
	if err != nil {
		return Explanation{}, err
	}
	for _, r := range rules {
		if globMatch(req.Resource, r.Resource) && globMatch(req.Action, r.Action) && globMatch(req.Object, r.Object) {
			exp.MatchedBy = append(exp.MatchedBy, r)
		}
	}
	return exp, nil
}

func (s *policySnapshot) scope(user User, req ScopeRequest) (ScopeResult, error) {
	arity, ok := objectArity(req.Resource)
	if !ok {
		return "", fmt.Errorf("resource '%s' has no scope tier", req.Resource)
	}
	if len(req.Object) > arity {
		return "", fmt.Errorf("scope %v has %d segments, but '%s' objects have %d", req.Object, len(req.Object), req.Resource, arity)
	}
	if user.Kind == PrincipalDelegated && !ActorAllows(user.ActorPermissions, req.Resource, req.Action) {
		return ScopeNone, nil
	}
	if !s.enabled {
		return ScopeAll, nil
	}
	rules, err := s.rules(user)
	if err != nil {
		return "", err
	}
	for _, r := range rules {
		if globMatch(req.Resource, r.Resource) && globMatch(req.Action, r.Action) && objectCanMatch(r.Object, req.Object, arity) {
			return ScopeSome, nil
		}
	}
	return ScopeNone, nil
}

// objectCanMatch reports whether the object pattern can match an object in
// the scope: one with arity segments, whose bound segments are those of
// scope. It may answer true for a pattern that matches nothing in the
// scope, never false for one that matches something: a bound segment must
// match the pattern's segment, and an unbound one is taken to, since the
// policy keeps no segment that no name matches. A pattern with another
// number of segments matches nothing, because `*` never crosses `/`.
func objectCanMatch(pattern string, scope []string, arity int) bool {
	segments := strings.Split(pattern, "/")
	if len(segments) != arity {
		return false
	}
	for i, value := range scope {
		if value != Unbound && !globMatch(value, segments[i]) {
			return false
		}
	}
	return true
}

// globMatch matches value against pattern as the policy model's globMatch
// does.
func globMatch(value, pattern string) bool {
	ok, err := util.GlobMatch(value, pattern)
	return err == nil && ok
}

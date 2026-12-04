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
	"sync/atomic"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes/informer"
)

// PolicyAuthorizer is the Authorizer for the policy in the RBAC ConfigMap.
type PolicyAuthorizer struct {
	current atomic.Pointer[policySnapshot]
	log     *zap.SugaredLogger
}

var _ Authorizer = (*PolicyAuthorizer)(nil)

// policySnapshot is one loaded policy: its rules, the admin rules, and
// whether enforcement is enabled. It is complete before it is published
// and never changed after, so it can answer concurrently without locks;
// only its cache of resolved rule sets fills as users are seen. A new
// snapshot starts with an empty cache, so no rule set outlives the policy
// it was resolved from.
type policySnapshot struct {
	policy  *policy
	enabled bool
	cache   *ruleSetCache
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
	return newSnapshotFromText(policy, IsEnabled(cm))
}

// newSnapshotFromText builds a snapshot of a policy's text.
func newSnapshotFromText(text string, enabled bool) (*policySnapshot, []DroppedRule, error) {
	p, dropped, err := loadPolicy(text)
	if err != nil {
		return nil, nil, err
	}
	return &policySnapshot{policy: p, enabled: enabled, cache: newRuleSetCache(ruleSetCacheGeneration)}, dropped, nil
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

// ScopeOperation implements Authorizer.
func (a *PolicyAuthorizer) ScopeOperation(ctx context.Context, user User, req OperationRequest) (ScopeResult, error) {
	return a.snapshot(ctx).scopeOperation(user, req)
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
	if s.ruleSet(user).allows(req.Resource, req.Action, req.Object) {
		return Decision{Allowed: true, Reason: ReasonGranted}, nil
	}
	return Decision{Reason: ReasonNoGrant}, nil
}

// ruleSet returns the rules the user's subject and groups hold, directly
// or through roles, each once, without narrowing them for a delegated
// token. It resolves them once per snapshot and set of subjects that the
// policy names: the order of the groups, repeated groups and names the
// policy does not have do not matter, and neither does whether a name is
// the subject or a group, as the policy does not tell them apart. Users
// whose access comes only from the same groups share one rule set.
func (s *policySnapshot) ruleSet(user User) *ruleSet {
	// Every check comes here, so a hit must not allocate: the subjects and
	// the key are built on the stack unless they are unusually large.
	var subjectsBuf [16]string
	subjects := subjectsBuf[:0]
	if s.policy.names(user.Subject) {
		subjects = append(subjects, user.Subject)
	}
	for _, g := range user.Groups {
		if s.policy.names(g) {
			subjects = append(subjects, g)
		}
	}
	slices.Sort(subjects)
	subjects = slices.Compact(subjects)
	var keyBuf [256]byte
	key := appendSubjectsKey(keyBuf[:0], subjects)
	if rs, ok := s.cache.get(key); ok {
		return rs
	}
	rs := s.policy.resolve(subjects)
	s.cache.put(string(key), rs)
	return rs
}

func (s *policySnapshot) grants(user User) ([]Grant, error) {
	rules := s.ruleSet(user).Rules()
	if user.Kind != PrincipalDelegated {
		return slices.Clone(rules), nil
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
	slices.SortFunc(out, compareGrants)
	return out, nil
}

func (s *policySnapshot) bindings(user User) (UserBindings, error) {
	var b UserBindings
	seen := make(map[RoleBinding]struct{})
	for i, sub := range user.subjects() {
		roles := s.policy.rolesOf(sub)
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
	exp.MatchedBy = s.ruleSet(user).matching(req.Resource, req.Action, req.Object)
	return exp, nil
}

func (s *policySnapshot) scope(user User, req ScopeRequest) (ScopeResult, error) {
	op, err := operationOf(req)
	if err != nil {
		return "", err
	}
	return s.scopeOperation(user, op)
}

// scopeOperation answers like decide does for each requirement of req,
// for every value of its unbound parameters at once.
func (s *policySnapshot) scopeOperation(user User, req OperationRequest) (ScopeResult, error) {
	reqs, err := bindOperation(req)
	if err != nil {
		return "", err
	}
	if user.Kind == PrincipalDelegated {
		for _, r := range reqs {
			if !ActorAllows(user.ActorPermissions, r.resource, r.action) {
				return ScopeNone, nil
			}
		}
	}
	if !s.enabled {
		return ScopeAll, nil
	}
	return answerScope(s.ruleSet(user), reqs), nil
}

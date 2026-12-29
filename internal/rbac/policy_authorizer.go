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
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/kubernetes/informer"
)

// PolicyAuthorizer is the Authorizer for the policy in the RBAC ConfigMap.
type PolicyAuthorizer struct {
	current atomic.Pointer[policySnapshot]
	log     *zap.SugaredLogger
	// revisionKey keys the HMAC of revisions. It is set when the
	// Authorizer is created and never changed.
	revisionKey []byte
}

var _ Authorizer = (*PolicyAuthorizer)(nil)

// AuthorizerOption configures a PolicyAuthorizer.
type AuthorizerOption func(*PolicyAuthorizer)

// WithRevisionKey sets the key the Authorizer computes revisions with, of
// at least 32 bytes. Without one, Revision answers ErrRevisionUnavailable.
//
// The API server derives it from the session signing key with HKDF and
// RevisionKeyInfo, so replicas that share the signing key compute the
// same revisions, and a user cannot compute one. The key is fixed for the
// Authorizer's life: the signing key is read when the server starts, so a
// rotated signing key is used once the server restarts, and then every
// revision changes once. Rotating it signs every user out anyway.
func WithRevisionKey(key []byte) AuthorizerOption {
	return func(a *PolicyAuthorizer) {
		a.revisionKey = bytes.Clone(key)
	}
}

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
func NewAuthorizer(
	ctx context.Context,
	kubeConnector kubernetes.KubernetesConnector,
	l *zap.SugaredLogger,
	opts ...AuthorizerOption,
) (*PolicyAuthorizer, error) {
	a := &PolicyAuthorizer{log: l}
	for _, opt := range opts {
		opt(a)
	}
	if a.revisionKey != nil && len(a.revisionKey) < minRevisionKeyLength {
		return nil, fmt.Errorf("the revision key has %d bytes, fewer than %d", len(a.revisionKey), minRevisionKeyLength)
	}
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
	a.current.Store(snapshot)
	return a, nil
}

// NewAuthorizerWithRefresh returns an Authorizer for the policy in the
// RBAC ConfigMap that reloads the policy whenever the ConfigMap changes,
// until ctx is done.
func NewAuthorizerWithRefresh(
	ctx context.Context,
	kubeConnector kubernetes.KubernetesConnector,
	l *zap.SugaredLogger,
	opts ...AuthorizerOption,
) (*PolicyAuthorizer, error) {
	a, err := NewAuthorizer(ctx, kubeConnector, l, opts...)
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

// Bindings implements Authorizer.
func (a *PolicyAuthorizer) Bindings(ctx context.Context, user User) (UserBindings, error) {
	return a.snapshot(ctx).bindings(user)
}

// Revision implements Authorizer. It answers ErrRevisionUnavailable
// unless the Authorizer was created WithRevisionKey. A revision is
// computed once per snapshot and set of subjects the policy names, and
// per principal kind and acting plugin's permissions; revision.go says
// what goes into it.
func (a *PolicyAuthorizer) Revision(ctx context.Context, user User) (Revision, error) {
	if a.revisionKey == nil {
		return "", ErrRevisionUnavailable
	}
	return a.snapshot(ctx).revision(a.revisionKey, user), nil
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
	if user.Kind == PrincipalWorkload {
		return s.decideWorkload(user, req), nil
	}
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

// grants lists the rules user holds, resolved through its groups and
// roles, each once, ordered by resource, action, object and holder. For
// a delegated user token, a rule is narrowed to the resource and action
// pairs its acting plugin declared that the rule's patterns match.
func (s *policySnapshot) grants(user User) ([]Grant, error) {
	if user.Kind == PrincipalWorkload {
		return s.grantsWorkload(user), nil
	}
	rules := s.ruleSet(user).Rules()
	if user.Kind != PrincipalDelegated {
		return slices.Clone(rules), nil
	}
	// A delegated token is refused anything its plugin did not declare,
	// so report only what both allow.
	return narrowRules(rules, user.ActorPermissions), nil
}

func (s *policySnapshot) bindings(user User) (UserBindings, error) {
	var b UserBindings
	if user.Kind == PrincipalWorkload {
		// The ceiling ignores roles, and applies with enforcement
		// disabled too.
		b.Rules = new(len(s.grantsWorkload(user)))
		return b, nil
	}
	seen := make(map[RoleBinding]struct{})
	for i, sub := range user.subjects() {
		roles := s.policy.heldRoles(sub)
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
	rules := len(grants)
	b.Rules = &rules
	return b, nil
}

// heldRoles returns the roles member holds through g lines, directly and
// transitively, at most maxRoleDepth steps away.
func (p *policy) heldRoles(member string) []string {
	seen := make(map[string]struct{})
	frontier := slices.Clone(p.roles[member])
	var out []string
	for depth := 0; depth < maxRoleDepth && len(frontier) > 0; depth++ {
		var next []string
		for _, role := range frontier {
			if _, ok := seen[role]; ok {
				continue
			}
			seen[role] = struct{}{}
			out = append(out, role)
			next = append(next, p.roles[role]...)
		}
		frontier = next
	}
	slices.Sort(out)
	return out
}

func (s *policySnapshot) explain(user User, req Request) (Explanation, error) {
	if user.Kind == PrincipalWorkload {
		return s.explainWorkload(user, req), nil
	}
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
	if user.Kind == PrincipalWorkload {
		return s.scopeWorkloadOperation(user, reqs), nil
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

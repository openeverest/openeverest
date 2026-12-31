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
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
)

// newTestAuthorizer returns an Authorizer for policy, with enforcement
// enabled, read from a fake RBAC ConfigMap.
func newTestAuthorizer(t *testing.T, policy string, opts ...AuthorizerOption) *PolicyAuthorizer {
	t.Helper()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "test-ns",
			Name:      common.EverestRBACConfigMapName,
		},
		Data: map[string]string{
			"enabled":    "true",
			"policy.csv": policy,
		},
	}
	client := fakeclient.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(cm).
		Build()
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(client)
	a, err := NewAuthorizer(t.Context(), k, zap.NewNop().Sugar(), opts...)
	require.NoError(t, err)
	return a
}

func TestNewAuthorizerRejectsAnInvalidPolicy(t *testing.T) {
	t.Parallel()
	client := fakeclient.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
			Data:       map[string]string{"enabled": "true", "policy.csv": "p, alice, instances, read, **"},
		}).
		Build()
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(client)

	_, err := NewAuthorizer(t.Context(), k, zap.NewNop().Sugar())
	require.ErrorIs(t, err, errPolicySyntax)
}

func delegated(subject string, declared ...plugintoken.Permission) User {
	return User{Subject: subject, Kind: PrincipalDelegated, Actor: "plugin:main/sql-explorer", ActorPermissions: declared}
}

func TestPolicyAuthorizerDecide(t *testing.T) {
	t.Parallel()

	policy := strings.Join([]string{
		"p, role:dev, instances, read, prod/dev/*",
		"p, role:dev, instances, update, prod/dev/*",
		"g, alice, role:dev",
		"g, dba, role:dev",
		"p, carol, instances, *, prod/*/*",
	}, "\n",
	)
	a := newTestAuthorizer(t, policy)
	readDB := Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/db"}

	testCases := []struct {
		desc string
		user User
		req  Request
		want Decision
	}{
		{
			desc: "through a role",
			user: User{Subject: "alice"},
			req:  readDB,
			want: Decision{Allowed: true, Reason: ReasonGranted},
		},
		{
			desc: "through a group",
			user: User{Subject: "bob", Groups: []string{"dba"}},
			req:  readDB,
			want: Decision{Allowed: true, Reason: ReasonGranted},
		},
		{
			desc: "a rule written for the subject",
			user: User{Subject: "carol"},
			req:  Request{Resource: ResourceInstances, Action: ActionDelete, Object: "prod/ops/db"},
			want: Decision{Allowed: true, Reason: ReasonGranted},
		},
		{
			desc: "another namespace",
			user: User{Subject: "alice"},
			req:  Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/ops/db"},
			want: Decision{Reason: ReasonNoGrant},
		},
		{
			desc: "another action",
			user: User{Subject: "alice"},
			req:  Request{Resource: ResourceInstances, Action: ActionDelete, Object: "prod/dev/db"},
			want: Decision{Reason: ReasonNoGrant},
		},
		{
			desc: "no rule at all",
			user: User{Subject: "mallory"},
			req:  readDB,
			want: Decision{Reason: ReasonNoGrant},
		},
		{
			desc: "a delegated token whose plugin declared the action",
			user: delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead}),
			req:  readDB,
			want: Decision{Allowed: true, Reason: ReasonGranted},
		},
		{
			desc: "a delegated token whose plugin did not declare the action",
			user: delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionUpdate}),
			req:  readDB,
			want: Decision{Reason: ReasonNotDeclaredByActor},
		},
		{
			desc: "a delegated token is not widened by its plugin",
			user: delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionDelete}),
			req:  Request{Resource: ResourceInstances, Action: ActionDelete, Object: "prod/dev/db"},
			want: Decision{Reason: ReasonNoGrant},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			got, err := a.Decide(t.Context(), tc.user, tc.req)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPolicyAuthorizerDecideWithEnforcementDisabled(t *testing.T) {
	t.Parallel()
	a := newTestAuthorizer(t, "")
	cm := cmWithPolicy("")
	cm.Data["enabled"] = "false"
	a.reload(cm)
	readDB := Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/db"}

	got, err := a.Decide(t.Context(), User{Subject: "mallory"}, readDB)
	require.NoError(t, err)
	assert.Equal(t, Decision{Allowed: true, Reason: ReasonEnforcementDisabled}, got)

	// A delegated token is limited to what its plugin declared whether or
	// not enforcement is enabled.
	got, err = a.Decide(t.Context(), delegated("mallory"), readDB)
	require.NoError(t, err)
	assert.Equal(t, Decision{Reason: ReasonNotDeclaredByActor}, got)
}

func TestPolicyAuthorizerPin(t *testing.T) {
	t.Parallel()
	alice := User{Subject: "alice"}
	readDB := Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/db"}
	allowed := func(t *testing.T, ctx context.Context, a Authorizer) bool {
		t.Helper()
		d, err := a.Decide(ctx, alice, readDB)
		require.NoError(t, err)
		return d.Allowed
	}

	a := newTestAuthorizer(t, "")
	pinned := a.Pin(t.Context())
	type derivedKey struct{}
	derived := context.WithValue(pinned, derivedKey{}, true)

	a.reload(cmWithPolicy("p, alice, instances, read, prod/dev/*"))

	assert.False(t, allowed(t, pinned, a), "a pinned context answers from the snapshot it pinned")
	assert.False(t, allowed(t, derived, a), "so does a context derived from it")
	assert.True(t, allowed(t, t.Context(), a), "an unpinned context answers from the current snapshot")
	assert.True(t, allowed(t, a.Pin(pinned), a), "pinning again replaces the pinned snapshot")

	other := newTestAuthorizer(t, "p, alice, instances, read, prod/dev/*")
	assert.False(t, allowed(t, other.Pin(t.Context()), newTestAuthorizer(t, "")),
		"an Authorizer never answers from another Authorizer's snapshot",
	)
}

func TestPolicyAuthorizerScope(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc   string
		policy string
		user   User
		req    ScopeRequest
		want   ScopeResult
	}{
		{
			desc:   "a grant on one object of the namespace",
			policy: "p, alice, instances, read, prod/dev/db",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev"}},
			want:   ScopeSome,
		},
		{
			desc:   "a grant on the whole namespace",
			policy: "p, alice, instances, read, prod/dev/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev"}},
			want:   ScopeAll,
		},
		{
			desc:   "a grant on the names with a prefix",
			policy: "p, alice, instances, read, prod/dev/db-*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev"}},
			want:   ScopeSome,
		},
		{
			desc: "a grant on the whole namespace among narrower ones",
			policy: strings.Join([]string{
				"p, alice, instances, read, prod/dev/db-*",
				"p, alice, instances, read, prod/dev/*",
			}, "\n",
			),
			req:  ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev"}},
			want: ScopeAll,
		},
		{
			// Every name starts with a lowercase letter or a digit.
			desc:   "a union of grants that covers every name is not one grant",
			policy: everyNameByItsFirstCharacter("p, alice, instances, read, prod/dev/"),
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev"}},
			want:   ScopeSome,
		},
		{
			desc:   "a grant on the whole namespace, in one cluster",
			policy: "p, alice, instances, read, prod/dev/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{Unbound, "dev"}},
			want:   ScopeSome,
		},
		{
			desc:   "a bound name is a value, not a pattern",
			policy: "p, alice, instances, read, prod/dev/db-*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev", "*"}},
			want:   ScopeNone,
		},
		{
			desc:   "a bound name that a rule allows",
			policy: "p, alice, instances, read, prod/dev/db-*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev", "db-1"}},
			want:   ScopeAll,
		},
		{
			desc:   "a grant in another namespace",
			policy: "p, alice, instances, read, prod/ops/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "dev"}},
			want:   ScopeNone,
		},
		{
			desc:   "an unbound namespace",
			policy: "p, alice, instances, read, prod/ops/db",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", Unbound, "db"}},
			want:   ScopeSome,
		},
		{
			desc:   "an unbound namespace, another name",
			policy: "p, alice, instances, read, prod/ops/db",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", Unbound, "web"}},
			want:   ScopeNone,
		},
		{
			desc:   "every object of the resource",
			policy: "p, alice, instances, read, staging/*/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead},
			want:   ScopeSome,
		},
		{
			desc:   "every object of the resource, granted",
			policy: "p, alice, *, read, */*/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead},
			want:   ScopeAll,
		},
		{
			desc:   "another action",
			policy: "p, alice, instances, read, prod/*/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionDelete, Object: []string{"prod"}},
			want:   ScopeNone,
		},
		{
			desc:   "another resource",
			policy: "p, alice, backups, read, prod/*/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod"}},
			want:   ScopeNone,
		},
		{
			desc:   "a any-resource rule of another scope tier",
			policy: "p, alice, *, read, prod/*",
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod"}},
			want:   ScopeNone,
		},
		{
			desc:   "a any-resource rule of the resource's scope tier",
			policy: "p, alice, *, read, prod/*",
			req:    ScopeRequest{Resource: ResourceProviders, Action: ActionRead, Object: []string{"prod"}},
			want:   ScopeAll,
		},
		{
			desc:   "through a role and a group",
			policy: "p, role:dev, instances, *, prod/dev/*\ng, dba, role:dev",
			user:   User{Subject: "alice", Groups: []string{"dba"}},
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionCreate, Object: []string{"prod", "dev"}},
			want:   ScopeAll,
		},
		{
			desc:   "a delegated token whose plugin did not declare the action",
			policy: "p, alice, instances, read, prod/*/*",
			user:   delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionUpdate}),
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod"}},
			want:   ScopeNone,
		},
		{
			desc:   "a delegated token whose plugin declared the action",
			policy: "p, alice, instances, read, prod/*/*",
			user:   delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead}),
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod"}},
			want:   ScopeAll,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			a := newTestAuthorizer(t, tc.policy)
			user := tc.user
			if user.Subject == "" {
				user = User{Subject: "alice"}
			}
			got, err := a.Scope(t.Context(), user, tc.req)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("enforcement disabled", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "")
		cm := cmWithPolicy("")
		cm.Data["enabled"] = "false"
		a.reload(cm)
		got, err := a.Scope(t.Context(), User{Subject: "alice"}, ScopeRequest{Resource: ResourceInstances, Action: ActionRead})
		require.NoError(t, err)
		assert.Equal(t, ScopeAll, got)
	})

	t.Run("invalid requests", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "")
		_, err := a.Scope(t.Context(), User{Subject: "alice"}, ScopeRequest{Resource: "database-clusters", Action: ActionRead})
		require.ErrorContains(t, err, "no scope tier")
		_, err = a.Scope(t.Context(), User{Subject: "alice"}, ScopeRequest{Resource: ResourceProviders, Action: ActionRead, Object: []string{"a", "b", "c"}})
		require.ErrorContains(t, err, "has 3 segments")
	})
}

// TestPolicyAuthorizerScopeNoneIsDenied checks Scope against Decide over
// every small scope: every object in a scope answered none is denied, and
// every object in a scope answered all is allowed.
func TestPolicyAuthorizerScopeNoneIsDenied(t *testing.T) {
	t.Parallel()
	policy := strings.Join([]string{
		"p, role:dev, instances, read, prod/dev/*",
		"p, role:dev, instances, *, staging/*/db",
		"p, role:dev, backups, read, prod/*/*",
		"p, role:dev, *, read, */*",
		"g, alice, role:dev",
	}, "\n",
	)
	a := newTestAuthorizer(t, policy)
	alice := User{Subject: "alice"}
	values := []string{"prod", "staging", "dev", "db", "web"}

	for _, resource := range []string{ResourceInstances, ResourceBackups, ResourceProviders} {
		arity, ok := objectArity(resource)
		require.True(t, ok)
		for _, action := range []string{ActionRead, ActionDelete} {
			for _, object := range objects(values, arity) {
				for _, scope := range scopesOf(object) {
					got, err := a.Scope(t.Context(), alice, ScopeRequest{Resource: resource, Action: action, Object: scope})
					require.NoError(t, err)
					if got == ScopeSome {
						continue
					}
					d, err := a.Decide(t.Context(), alice, Request{Resource: resource, Action: action, Object: strings.Join(object, "/")})
					require.NoError(t, err)
					assert.Equal(t, got == ScopeAll, d.Allowed, "%s %s %v is %s, but %v is allowed: %t", resource, action, scope, got, object, d.Allowed)
				}
			}
		}
	}
}

// everyNameByItsFirstCharacter returns one line per character a name can
// start with: prefix, then that character and `*`.
func everyNameByItsFirstCharacter(prefix string) string {
	const first = "abcdefghijklmnopqrstuvwxyz0123456789"
	lines := make([]string, 0, len(first))
	for _, c := range first {
		lines = append(lines, prefix+string(c)+"*")
	}
	return strings.Join(lines, "\n")
}

// objects returns every object of arity segments taken from values.
func objects(values []string, arity int) [][]string {
	if arity == 0 {
		return [][]string{{}}
	}
	var out [][]string
	for _, rest := range objects(values, arity-1) {
		for _, v := range values {
			out = append(out, append([]string{v}, rest...))
		}
	}
	return out
}

// scopesOf returns every scope that contains object: each of its segments
// bound or unbound.
func scopesOf(object []string) [][]string {
	if len(object) == 0 {
		return [][]string{{}}
	}
	var out [][]string
	for _, rest := range scopesOf(object[1:]) {
		out = append(out,
			append([]string{object[0]}, rest...),
			append([]string{Unbound}, rest...),
		)
	}
	return out
}

func TestPolicyAuthorizerExplain(t *testing.T) {
	t.Parallel()
	policy := strings.Join([]string{
		"p, role:dev, instances, read, prod/dev/*",
		"p, role:dev, instances, update, prod/dev/*",
		"p, dba, instances, *, prod/*/*",
		"g, alice, role:dev",
	}, "\n",
	)
	a := newTestAuthorizer(t, policy)
	alice := User{Subject: "alice", Groups: []string{"dba"}}

	got, err := a.Explain(t.Context(), alice, Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/db"})
	require.NoError(t, err)
	assert.Equal(t, Explanation{
		Decision: Decision{Allowed: true, Reason: ReasonGranted},
		MatchedBy: []Grant{
			{Holder: "dba", Resource: ResourceInstances, Action: "*", Object: "prod/*/*"},
			{Holder: "role:dev", Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/*"},
		},
	}, got,
	)

	got, err = a.Explain(t.Context(), alice, Request{Resource: ResourceInstances, Action: ActionRead, Object: "staging/dev/db"})
	require.NoError(t, err)
	assert.Equal(t, Explanation{Decision: Decision{Reason: ReasonNoGrant}}, got)

	got, err = a.Explain(t.Context(), delegated("alice"), Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/db"})
	require.NoError(t, err)
	assert.Equal(t, Explanation{Decision: Decision{Reason: ReasonNotDeclaredByActor}}, got)
}

func TestPolicyAuthorizerGrants(t *testing.T) {
	t.Parallel()
	policy := strings.Join([]string{
		"p, role:dev, instances, read, prod/dev/*",
		"p, role:dev, backups, *, prod/dev/*",
		"g, alice, role:dev",
		"g, dba, role:dev",
	}, "\n",
	)
	a := newTestAuthorizer(t, policy)

	got, err := a.snapshot(t.Context()).grants(User{Subject: "alice", Groups: []string{"dba"}})
	require.NoError(t, err)
	assert.Equal(t, []Grant{
		{Holder: "role:dev", Resource: ResourceBackups, Action: "*", Object: "prod/dev/*"},
		{Holder: "role:dev", Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/*"},
	}, got, "a rule held through the subject and a group is listed once, in canonical order",
	)

	got, err = a.snapshot(t.Context()).grants(delegated("alice",
		plugintoken.Permission{Resource: ResourceBackups, Verb: ActionCreate},
		plugintoken.Permission{Resource: ResourceInstances, Verb: ActionDelete},
	))
	require.NoError(t, err)
	assert.Equal(t, []Grant{
		{Holder: "role:dev", Resource: ResourceBackups, Action: ActionCreate, Object: "prod/dev/*"},
	}, got, "a delegated token holds only what its plugin declared",
	)
}

func TestPolicyAuthorizerBindings(t *testing.T) {
	t.Parallel()
	policy := strings.Join([]string{
		"p, role:dev, instances, read, prod/dev/*",
		"p, role:dev, backups, *, prod/dev/*",
		"p, role:ops, instances, *, prod/*/*",
		"p, role:empty-ops, instances, read, staging/*/*",
		"p, alice, namespaces, read, prod/dev",
		"g, alice, role:dev",
		"g, dba, role:dev",
		"g, dba, role:ops",
		"g, role:ops, role:empty-ops",
		"g, role:unused, role:dev",
		"g, nobody, role:dev",
		"g, carol, role:no-rules",
	}, "\n",
	)
	a := newTestAuthorizer(t, policy)

	tests := []struct {
		name      string
		user      User
		wantRoles []RoleBinding
		wantRules int
	}{
		{
			name: "roles through the subject and groups, nested roles included",
			user: User{Subject: "alice", Groups: []string{"dba", "readers"}},
			wantRoles: []RoleBinding{
				{Role: "role:dev"},
				{Role: "role:dev", Group: "dba"},
				{Role: "role:empty-ops", Group: "dba"},
				{Role: "role:ops", Group: "dba"},
			},
			// alice's own rule, role:dev's two, role:ops's and role:empty-ops's.
			wantRules: 5,
		},
		{
			name:      "a role without rules is still held",
			user:      User{Subject: "carol"},
			wantRoles: []RoleBinding{{Role: "role:no-rules"}},
		},
		{
			name: "no roles and no rules",
			user: User{Subject: "mallory", Groups: []string{"readers"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := a.Bindings(t.Context(), tt.user)
			require.NoError(t, err)
			assert.Equal(t, tt.wantRoles, got.Roles)
			require.NotNil(t, got.Rules)
			assert.Equal(t, tt.wantRules, *got.Rules)

			grants, err := a.snapshot(t.Context()).grants(tt.user)
			require.NoError(t, err)
			assert.Len(t, grants, *got.Rules, "the rules counted are those Grants lists")
		})
	}
}

func TestPolicyAuthorizerBindingsWithEnforcementDisabled(t *testing.T) {
	t.Parallel()
	a := newTestAuthorizer(t, "")
	cm := cmWithPolicy("g, alice, role:dev")
	cm.Data["enabled"] = "false"
	a.reload(cm)

	got, err := a.Bindings(t.Context(), User{Subject: "alice"})
	require.NoError(t, err)
	assert.Equal(t, []RoleBinding{{Role: "role:dev"}}, got.Roles)
	assert.Nil(t, got.Rules, "rules do not decide anything while enforcement is disabled")
}

func TestPolicyAuthorizerRevisionIsUnavailableWithoutAKey(t *testing.T) {
	t.Parallel()
	a := newTestAuthorizer(t, "")
	_, err := a.Revision(t.Context(), User{Subject: "alice"})
	require.ErrorIs(t, err, ErrRevisionUnavailable)
}

// TestPolicyAuthorizerReloadKeepsAdminRules checks that a reload never
// leaves the admin rules missing: an admin checked while the policy is
// reloaded over and over is never denied.
func TestPolicyAuthorizerReloadKeepsAdminRules(t *testing.T) {
	t.Parallel()
	const (
		checkers = 8
		reloads  = 200
	)
	a := newTestAuthorizer(t, "g, alice, role:admin")
	alice := User{Subject: "alice"}
	requests := []Request{
		{Resource: ResourceInstances, Action: ActionDelete, Object: "prod/dev/db"},
		{Resource: ResourceClusters, Action: ActionCreate, Object: "prod"},
		{Resource: ResourceProviders, Action: ActionRead, Object: "prod/psmdb"},
	}

	var (
		done   atomic.Bool
		denied atomic.Int64
		checks atomic.Int64
		wg     sync.WaitGroup
	)
	for range checkers {
		wg.Go(func() {
			for i := 0; !done.Load(); i++ {
				req := requests[i%len(requests)]
				d, err := a.Decide(context.Background(), alice, req)
				if err != nil || !d.Allowed {
					denied.Add(1)
				}
				checks.Add(1)
			}
		})
	}
	for i := range reloads {
		a.reload(cmWithPolicy(fmt.Sprintf("g, alice, role:admin\np, user-%d, instances, read, prod/dev/*", i)))
	}
	done.Store(true)
	wg.Wait()

	require.Positive(t, checks.Load())
	assert.Zero(t, denied.Load(), "the admin was denied during a reload")
}

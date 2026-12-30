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
	"slices"
	"strconv"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const testWorkloadSubject = "plugin:main/audit"

// workload returns the principal of the audit plugin's workload in the main
// cluster, declaring permissions.
func workload(permissions ...plugintoken.Permission) User {
	return NewWorkloadUser(Workload{
		Plugin:      plugintoken.PluginRef{Cluster: "main", Name: "audit", UID: "audit-uid"},
		Permissions: permissions,
	})
}

func perm(action, resource string) plugintoken.Permission {
	return plugintoken.Permission{Verb: action, Resource: resource}
}

// newWorkloadTestAuthorizer returns an Authorizer for policy, with
// enforcement enabled or not.
func newWorkloadTestAuthorizer(t *testing.T, policy string, enabled bool) *PolicyAuthorizer {
	t.Helper()
	a := newTestAuthorizer(t, policy)
	cm := cmWithPolicy(policy)
	cm.Data["enabled"] = strconv.FormatBool(enabled)
	a.reload(cm)
	return a
}

// objectIn returns an object of resource in cluster.
func objectIn(t *testing.T, resource, cluster string) string {
	t.Helper()
	switch {
	case resource == ResourcePlatformEvents:
		return "*"
	case resource == ResourceClusters:
		return cluster
	case IsClusterScopedResource(resource):
		return ClusterObjectName(cluster, "obj")
	case IsClusterNamespacedResource(resource):
		return ClusterNamespacedObjectName(cluster, "ns", "obj")
	}
	require.Failf(t, "resource has no scope tier", "%s", resource)
	return ""
}

// everyPair declares every action on every resource.
func everyPair() []plugintoken.Permission {
	out := make([]plugintoken.Permission, 0, len(AllResources)*len(SupportedActions))
	for _, resource := range AllResources {
		for _, action := range SupportedActions {
			out = append(out, perm(action, resource))
		}
	}
	return out
}

// adminLikePolicy holds every rule that might be mistaken for a grant to
// the workload: the admin role, wildcard rules for its own subject, and
// rules for a group it is not a member of.
const adminLikePolicy = `g, plugin:main/audit, role:admin
p, plugin:main/audit, *, *, *
p, plugin:main/audit, *, *, */*
p, plugin:main/audit, *, *, */*/*
p, everest:authenticated, platform-events, read, *
p, role:audit, platform-events, read, *
g, plugin:main/audit, role:audit`

func TestWorkloadCeilingClassifiesEveryResource(t *testing.T) {
	t.Parallel()

	resources := slices.Concat(AllResources, GlobalResources, ClusterScopedResources, ClusterNamespacedResources)
	for _, resource := range resources {
		if !slices.Contains(AllResources, resource) {
			continue // a v1 resource the API no longer serves: denied
		}
		_, ok := workloadResources[resource]
		assert.Truef(t, ok, "classify %q in workloadResources: until then plugin workloads are denied it", resource)
	}
	for resource := range workloadResources {
		assert.Containsf(t, AllResources, resource, "workloadResources classifies %q, which the API does not serve", resource)
	}
}

func TestWorkloadCeilingClassifiesEveryAction(t *testing.T) {
	t.Parallel()

	for _, action := range SupportedActions {
		_, ok := workloadActions[action]
		assert.Truef(t, ok, "classify %q in workloadActions: until then plugin workloads are denied it", action)
	}
	for action := range workloadActions {
		assert.Containsf(t, SupportedActions, action, "workloadActions classifies %q, which is not an action", action)
	}
}

// TestWorkloadCeilingEveryResourceAndAction declares every pair and holds
// every rule that could be mistaken for a grant, so the ceiling alone
// decides, with enforcement enabled and disabled.
func TestWorkloadCeilingEveryResourceAndAction(t *testing.T) {
	t.Parallel()

	for _, enabled := range []bool{true, false} {
		a := newWorkloadTestAuthorizer(t, adminLikePolicy, enabled)
		user := workload(everyPair()...)
		user.Groups = []string{"everest:authenticated"}
		for _, resource := range append(slices.Clone(AllResources), "unknown-resource") {
			for _, action := range append(slices.Clone(SupportedActions), "unknown-action") {
				object := "main/ns/obj"
				if resource != "unknown-resource" {
					object = objectIn(t, resource, "main")
				}
				want := (action == ActionRead || action == ActionReadEvents) &&
					resource != ResourceSecrets && resource != ResourcePlatformEvents &&
					resource != "unknown-resource"
				d, err := a.Decide(t.Context(), user, Request{Resource: resource, Action: action, Object: object})
				require.NoError(t, err)
				assert.Equalf(t, want, d.Allowed, "enforcement %t: %s %s: %s", enabled, action, resource, d.Reason)
			}
		}
	}
}

func TestWorkloadCeilingDecide(t *testing.T) {
	t.Parallel()

	const platformEventsGrant = "p, plugin:main/audit, platform-events, read, *"
	readInstances := Request{Resource: ResourceInstances, Action: ActionRead, Object: "main/ns/db"}
	readPlatformEvents := Request{Resource: ResourcePlatformEvents, Action: ActionRead, Object: "*"}

	testCases := []struct {
		desc   string
		policy string
		user   User
		req    Request
		want   Decision
	}{
		{
			desc: "declared read",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  readInstances,
			want: Decision{Allowed: true, Reason: ReasonDeclaredByWorkload},
		},
		{
			desc: "declared read on every namespace",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  Request{Resource: ResourceInstances, Action: ActionRead, Object: "main/*/*"},
			want: Decision{Allowed: true, Reason: ReasonDeclaredByWorkload},
		},
		{
			desc: "declared read-events",
			user: workload(perm(ActionReadEvents, ResourceInstances)),
			req:  Request{Resource: ResourceInstances, Action: ActionReadEvents, Object: "main/ns/db"},
			want: Decision{Allowed: true, Reason: ReasonDeclaredByWorkload},
		},
		{
			desc: "read does not imply read-events",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  Request{Resource: ResourceInstances, Action: ActionReadEvents, Object: "main/ns/db"},
			want: Decision{Reason: ReasonNotDeclaredByWorkload},
		},
		{
			desc:   "undeclared read, even for an admin",
			policy: adminLikePolicy,
			user:   workload(),
			req:    readInstances,
			want:   Decision{Reason: ReasonNotDeclaredByWorkload},
		},
		{
			desc: "another cluster's object",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/ns/db"},
			want: Decision{Reason: ReasonNotDeclaredByWorkload},
		},
		{
			desc: "every cluster's objects",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  Request{Resource: ResourceInstances, Action: ActionRead, Object: "*/ns/db"},
			want: Decision{Reason: ReasonNotDeclaredByWorkload},
		},
		{
			desc: "its own cluster",
			user: workload(perm(ActionRead, ResourceClusters)),
			req:  Request{Resource: ResourceClusters, Action: ActionRead, Object: "main"},
			want: Decision{Allowed: true, Reason: ReasonDeclaredByWorkload},
		},
		{
			desc: "another cluster",
			user: workload(perm(ActionRead, ResourceClusters)),
			req:  Request{Resource: ResourceClusters, Action: ActionRead, Object: "prod"},
			want: Decision{Reason: ReasonNotDeclaredByWorkload},
		},
		{
			desc:   "declared instance create",
			policy: adminLikePolicy,
			user:   workload(perm(ActionCreate, ResourceInstances)),
			req:    Request{Resource: ResourceInstances, Action: ActionCreate, Object: "main/ns/db"},
			want:   Decision{Reason: ReasonOutsideWorkloadCeiling},
		},
		{
			desc:   "declared create-from-preset",
			policy: adminLikePolicy,
			user:   workload(perm(ActionCreateFromPreset, ResourceInstances)),
			req:    Request{Resource: ResourceInstances, Action: ActionCreateFromPreset, Object: "main/ns/db"},
			want:   Decision{Reason: ReasonOutsideWorkloadCeiling},
		},
		{
			desc:   "declared read-connection",
			policy: adminLikePolicy,
			user:   workload(perm(ActionReadConnection, ResourceInstances)),
			req:    Request{Resource: ResourceInstances, Action: ActionReadConnection, Object: "main/ns/db"},
			want:   Decision{Reason: ReasonOutsideWorkloadCeiling},
		},
		{
			desc:   "declared read on secrets",
			policy: adminLikePolicy,
			user:   workload(perm(ActionRead, ResourceSecrets)),
			req:    Request{Resource: ResourceSecrets, Action: ActionRead, Object: "main/ns/creds"},
			want:   Decision{Reason: ReasonOutsideWorkloadCeiling},
		},
		{
			desc:   "declared use of a plugin",
			policy: adminLikePolicy,
			user:   workload(perm(ActionUse, ResourcePlugins)),
			req:    Request{Resource: ResourcePlugins, Action: ActionUse, Object: "main/other"},
			want:   Decision{Reason: ReasonOutsideWorkloadCeiling},
		},
		{
			desc:   "declared platform events with a direct grant",
			policy: platformEventsGrant,
			user:   workload(perm(ActionRead, ResourcePlatformEvents)),
			req:    readPlatformEvents,
			want:   Decision{Allowed: true, Reason: ReasonGranted},
		},
		{
			desc: "declared platform events without a grant",
			user: workload(perm(ActionRead, ResourcePlatformEvents)),
			req:  readPlatformEvents,
			want: Decision{Reason: ReasonNoGrant},
		},
		{
			desc:   "platform events granted but not declared",
			policy: platformEventsGrant,
			user:   workload(),
			req:    readPlatformEvents,
			want:   Decision{Reason: ReasonNotDeclaredByWorkload},
		},
		{
			desc:   "platform events through roles, groups and wildcard rules",
			policy: adminLikePolicy,
			user: func() User {
				u := workload(perm(ActionRead, ResourcePlatformEvents))
				u.Groups = []string{"everest:authenticated"}
				return u
			}(),
			req:  readPlatformEvents,
			want: Decision{Reason: ReasonNoGrant},
		},
		{
			desc:   "platform events with a wildcard action",
			policy: "p, plugin:main/audit, platform-events, *, *",
			user:   workload(perm(ActionRead, ResourcePlatformEvents)),
			req:    readPlatformEvents,
			want:   Decision{Reason: ReasonNoGrant},
		},
		{
			desc:   "platform events granted to another plugin",
			policy: "p, plugin:main/other, platform-events, read, *",
			user:   workload(perm(ActionRead, ResourcePlatformEvents)),
			req:    readPlatformEvents,
			want:   Decision{Reason: ReasonNoGrant},
		},
		{
			desc: "platform-events read-events",
			user: workload(perm(ActionReadEvents, ResourcePlatformEvents)),
			req:  Request{Resource: ResourcePlatformEvents, Action: ActionReadEvents, Object: "*"},
			want: Decision{Reason: ReasonOutsideWorkloadCeiling},
		},
		{
			desc:   "a delegated declaration does not grant workload access",
			policy: adminLikePolicy,
			user: func() User {
				u := workload()
				u.ActorPermissions = []plugintoken.Permission{perm(ActionRead, ResourceInstances)}
				return u
			}(),
			req:  readInstances,
			want: Decision{Reason: ReasonNotDeclaredByWorkload},
		},
		{
			desc:   "a workload declaration does not grant delegated access",
			policy: "p, alice, instances, read, */*/*",
			user: func() User {
				u := delegated("alice")
				u.Workload = &Workload{Permissions: []plugintoken.Permission{perm(ActionRead, ResourceInstances)}}
				return u
			}(),
			req:  readInstances,
			want: Decision{Reason: ReasonNotDeclaredByActor},
		},
		{
			desc:   "a workload principal without its workload",
			policy: adminLikePolicy,
			user:   User{Subject: testWorkloadSubject, Kind: PrincipalWorkload},
			req:    readInstances,
			want:   Decision{Reason: ReasonNotDeclaredByWorkload},
		},
	}
	for _, tc := range testCases {
		for _, enabled := range []bool{true, false} {
			t.Run(tc.desc+"/enforcement "+strconv.FormatBool(enabled), func(t *testing.T) {
				t.Parallel()
				a := newWorkloadTestAuthorizer(t, tc.policy, enabled)
				got, err := a.Decide(t.Context(), tc.user, tc.req)
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	}
}

func TestWorkloadCeilingFollowsPolicyReloads(t *testing.T) {
	t.Parallel()

	a := newTestAuthorizer(t, "p, plugin:main/audit, platform-events, read, *")
	user := workload(perm(ActionRead, ResourcePlatformEvents))
	req := Request{Resource: ResourcePlatformEvents, Action: ActionRead, Object: "*"}
	pinned := a.Pin(t.Context())

	d, err := a.Decide(t.Context(), user, req)
	require.NoError(t, err)
	assert.True(t, d.Allowed, "the direct grant allows it")

	a.reload(cmWithPolicy(""))
	d, err = a.Decide(t.Context(), user, req)
	require.NoError(t, err)
	assert.False(t, d.Allowed, "removing the grant denies later requests")

	d, err = a.Decide(pinned, user, req)
	require.NoError(t, err)
	assert.True(t, d.Allowed, "a pinned request keeps the policy it started with")
}

func TestWorkloadCeilingScope(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc   string
		policy string
		user   User
		req    ScopeRequest
		want   ScopeResult
	}{
		{
			desc: "declared, own cluster",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"main"}},
			want: ScopeSome,
		},
		{
			desc: "declared, any cluster",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  ScopeRequest{Resource: ResourceInstances, Action: ActionRead},
			want: ScopeSome,
		},
		{
			desc: "declared, another cluster",
			user: workload(perm(ActionRead, ResourceInstances)),
			req:  ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod", "ns"}},
			want: ScopeNone,
		},
		{
			desc:   "undeclared",
			policy: adminLikePolicy,
			user:   workload(),
			req:    ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"main"}},
			want:   ScopeNone,
		},
		{
			desc:   "outside the ceiling",
			policy: adminLikePolicy,
			user:   workload(perm(ActionRead, ResourceSecrets)),
			req:    ScopeRequest{Resource: ResourceSecrets, Action: ActionRead, Object: []string{"main"}},
			want:   ScopeNone,
		},
		{
			desc:   "platform events with a direct grant",
			policy: "p, plugin:main/audit, platform-events, read, *",
			user:   workload(perm(ActionRead, ResourcePlatformEvents)),
			req:    ScopeRequest{Resource: ResourcePlatformEvents, Action: ActionRead},
			want:   ScopeSome,
		},
		{
			desc:   "platform events without a direct grant",
			policy: adminLikePolicy,
			user:   workload(perm(ActionRead, ResourcePlatformEvents)),
			req:    ScopeRequest{Resource: ResourcePlatformEvents, Action: ActionRead},
			want:   ScopeNone,
		},
	}
	for _, tc := range testCases {
		for _, enabled := range []bool{true, false} {
			t.Run(tc.desc+"/enforcement "+strconv.FormatBool(enabled), func(t *testing.T) {
				t.Parallel()
				a := newWorkloadTestAuthorizer(t, tc.policy, enabled)
				got, err := a.Scope(t.Context(), tc.user, tc.req)
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	}
}

func TestWorkloadCeilingGrants(t *testing.T) {
	t.Parallel()

	policy := adminLikePolicy + "\np, plugin:main/audit, platform-events, read, *"
	a := newWorkloadTestAuthorizer(t, policy, false)
	user := workload(
		perm(ActionRead, ResourceInstances),
		perm(ActionReadEvents, ResourceInstances),
		perm(ActionRead, ResourceNamespaces),
		perm(ActionRead, ResourceClusters),
		perm(ActionRead, ResourcePlatformEvents),
		perm(ActionCreate, ResourceInstances),
		perm(ActionReadConnection, ResourceInstances),
		perm(ActionRead, ResourceSecrets),
	)

	got, err := a.snapshot(t.Context()).grants(user)
	require.NoError(t, err)
	assert.ElementsMatch(t, []Grant{
		{Holder: testWorkloadSubject, Resource: ResourceInstances, Action: ActionRead, Object: "main/*/*"},
		{Holder: testWorkloadSubject, Resource: ResourceInstances, Action: ActionReadEvents, Object: "main/*/*"},
		{Holder: testWorkloadSubject, Resource: ResourceNamespaces, Action: ActionRead, Object: "main/*"},
		{Holder: testWorkloadSubject, Resource: ResourceClusters, Action: ActionRead, Object: "main"},
		{Holder: testWorkloadSubject, Resource: ResourcePlatformEvents, Action: ActionRead, Object: "*"},
	},
		got,
	)

	got, err = a.snapshot(t.Context()).grants(User{Subject: testWorkloadSubject, Kind: PrincipalWorkload})
	require.NoError(t, err)
	assert.Empty(t, got, "a workload principal without its workload holds nothing")
}

func TestWorkloadCeilingExplain(t *testing.T) {
	t.Parallel()

	a := newTestAuthorizer(t, "p, plugin:main/audit, platform-events, read, *")
	user := workload(perm(ActionRead, ResourcePlatformEvents), perm(ActionRead, ResourceInstances))

	got, err := a.Explain(t.Context(), user, Request{Resource: ResourcePlatformEvents, Action: ActionRead, Object: "*"})
	require.NoError(t, err)
	assert.Equal(t, Explanation{
		Decision:  Decision{Allowed: true, Reason: ReasonGranted},
		MatchedBy: []Grant{{Holder: testWorkloadSubject, Resource: ResourcePlatformEvents, Action: ActionRead, Object: "*"}},
	},
		got,
	)

	got, err = a.Explain(t.Context(), user, Request{Resource: ResourceInstances, Action: ActionRead, Object: "main/ns/db"})
	require.NoError(t, err)
	assert.Equal(t, Explanation{Decision: Decision{Allowed: true, Reason: ReasonDeclaredByWorkload}}, got)
}

// TestRevisionFollowsWorkloadAccess checks that a workload's revision
// changes with what the ceiling allows it, and with nothing else.
func TestRevisionFollowsWorkloadAccess(t *testing.T) {
	t.Parallel()

	const eventsGrant = "p, plugin:main/audit, platform-events, read, *"
	readInstances := perm(ActionRead, ResourceInstances)
	readBackups := perm(ActionRead, ResourceBackups)
	readEvents := perm(ActionRead, ResourcePlatformEvents)
	a := revisionAuthorizer(t, "", testRevisionKey)

	base := revisionOf(t, a, workload(readInstances))
	assert.NotEqual(t, base, revisionOf(t, a, workload(readInstances, readBackups)), "declaring another permission")
	assert.NotEqual(t, base, revisionOf(t, a, workload()), "declaring nothing")
	assert.Equal(t, base, revisionOf(t, a, workload(readInstances, perm(ActionRead, ResourceSecrets))),
		"declaring what the ceiling never allows",
	)
	assert.Equal(t, base, revisionOf(t, a, workload(readInstances, readEvents)),
		"declaring what the policy does not grant",
	)
	assert.Equal(t, revisionOf(t, a, workload(readInstances, readBackups)),
		revisionOf(t, a, workload(readBackups, readInstances, readBackups)), "the order of the permissions",
	)

	elsewhere := workload(readInstances)
	elsewhere.Workload.Plugin.Cluster = "other"
	assert.NotEqual(t, base, revisionOf(t, a, elsewhere), "another cluster")

	a.reload(cmWithPolicy("p, plugin:main/audit, instances, *, */*/*\ng, plugin:main/audit, role:admin"))
	assert.Equal(t, base, revisionOf(t, a, workload(readInstances)), "rules the ceiling ignores")

	a.reload(cmWithPolicy(eventsGrant))
	assert.Equal(t, base, revisionOf(t, a, workload(readInstances)), "a grant that is not declared")
	granted := revisionOf(t, a, workload(readInstances, readEvents))
	assert.NotEqual(t, base, granted, "a declared grant")

	a.reload(disabled(eventsGrant))
	assert.Equal(t, granted, revisionOf(t, a, workload(readInstances, readEvents)), "disabling enforcement")
}

// TestWorkloadBindings checks that a workload's bindings are what the
// ceiling allows, whether enforcement is enabled or not.
func TestWorkloadBindings(t *testing.T) {
	t.Parallel()

	policy := "p, plugin:main/audit, backups, read, */*/*\ng, plugin:main/audit, role:admin"
	for _, enabled := range []bool{true, false} {
		a := newWorkloadTestAuthorizer(t, policy, enabled)
		got, err := a.Bindings(t.Context(), workload(perm(ActionRead, ResourceInstances), perm(ActionRead, ResourceSecrets)))
		require.NoError(t, err)
		assert.Equal(t, UserBindings{Rules: new(1)}, got, "enforcement enabled: %t", enabled)
	}
}

func TestIsPluginDeclarationDenial(t *testing.T) {
	t.Parallel()

	for _, reason := range []DecisionReason{ReasonNotDeclaredByActor, ReasonNotDeclaredByWorkload, ReasonOutsideWorkloadCeiling} {
		assert.True(t, IsPluginDeclarationDenial(reason), reason)
	}
	for _, reason := range []DecisionReason{ReasonGranted, ReasonNoGrant, ReasonEnforcementDisabled, ReasonDeclaredByWorkload} {
		assert.False(t, IsPluginDeclarationDenial(reason), reason)
	}
}

func workloadTokenContext(claims jwt.MapClaims) context.Context {
	return context.WithValue(context.Background(), common.UserCtxKey, typedToken(session.KindWorkload, claims)) //nolint:staticcheck // the JWT middleware stores the token under this key
}

func workloadClaims(sub, uid string) jwt.MapClaims {
	return jwt.MapClaims{
		"iss":                          session.SessionManagerClaimsIssuer,
		"sub":                          sub,
		plugintoken.PrincipalTypeClaim: plugintoken.PrincipalTypePlugin,
		plugintoken.PluginUIDClaim:     uid,
		plugintoken.WorkloadClaim: map[string]any{
			"namespace":           "everest-plugins",
			"service_account":     "audit",
			"service_account_uid": "sa-uid",
			"pod":                 "audit-7d9c",
			"pod_uid":             "pod-uid",
		},
	}
}

func TestGetUser_WorkloadToken(t *testing.T) {
	t.Parallel()

	declared := []plugintoken.Permission{perm(ActionRead, ResourceInstances)}
	admitted := Workload{Plugin: plugintoken.PluginRef{Cluster: "main", Name: "audit", UID: "audit-uid"}, Permissions: declared}

	user, err := GetUser(WithWorkload(workloadTokenContext(workloadClaims(testWorkloadSubject, "audit-uid")), admitted))
	require.NoError(t, err)
	assert.Equal(t, testWorkloadSubject, user.Subject)
	assert.Equal(t, PrincipalWorkload, user.Kind)
	assert.Empty(t, user.Groups)
	assert.Empty(t, user.Actor)
	assert.Empty(t, user.ActorPermissions, "a workload declaration is never a delegated one")
	require.NotNil(t, user.Workload)
	assert.Equal(t, admitted, *user.Workload)

	testCases := []struct {
		desc   string
		claims jwt.MapClaims
		ctx    func(context.Context) context.Context
	}{
		{
			desc:   "not admitted",
			claims: workloadClaims(testWorkloadSubject, "audit-uid"),
			ctx:    func(ctx context.Context) context.Context { return ctx },
		},
		{
			desc:   "admitted for another plugin",
			claims: workloadClaims("plugin:main/other", "audit-uid"),
			ctx:    func(ctx context.Context) context.Context { return WithWorkload(ctx, admitted) },
		},
		{
			desc:   "admitted for another Plugin UID",
			claims: workloadClaims(testWorkloadSubject, "old-uid"),
			ctx:    func(ctx context.Context) context.Context { return WithWorkload(ctx, admitted) },
		},
		{
			desc:   "admitted as a delegation",
			claims: workloadClaims(testWorkloadSubject, "audit-uid"),
			ctx: func(ctx context.Context) context.Context {
				return WithDelegation(ctx, Delegation{Permissions: declared})
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			_, err := GetUser(tc.ctx(workloadTokenContext(tc.claims)))
			require.Error(t, err)
		})
	}
}

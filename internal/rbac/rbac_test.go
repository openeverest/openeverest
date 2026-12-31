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
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// TestSSOGroupPolicy pins that a policy granted only to an IdP group still applies to an SSO
// user, whose Everest-issued token carries the IdP groups in its "groups" claim.
func TestSSOGroupPolicy(t *testing.T) {
	t.Parallel()

	a := newTestAuthorizer(t, "p, role:dev, instances, read, */*/*\n"+
		"g, everest-devs, role:dev\n",
	)

	// Claims as produced by session.Manager.CreateSSO and decoded by the JWT middleware.
	token := typedToken(session.KindSSO, jwt.MapClaims{
		"iss":         session.SessionManagerClaimsIssuer,
		"sub":         "oidc-subject",
		"oidc_issuer": "https://idp.example.com",
		"groups":      []any{"everest-devs"},
	})
	ctx := context.WithValue(context.Background(), common.UserCtxKey, token) //nolint:staticcheck // mirrors how the JWT middleware stores the token

	user, err := GetUser(ctx)
	require.NoError(t, err)
	assert.Equal(t, "oidc-subject", user.Subject)
	assert.Equal(t, []string{"everest-devs"}, user.Groups)

	readDB := Request{Resource: "instances", Action: "read", Object: "prod/ns/db"}
	d, err := a.Decide(t.Context(), User{Subject: user.Subject}, readDB)
	require.NoError(t, err)
	assert.False(t, d.Allowed, "the subject itself has no policy")

	d, err = a.Decide(t.Context(), user, readDB)
	require.NoError(t, err)
	assert.True(t, d.Allowed, "the group policy must apply")
}

// typedToken returns a verified token of kind with claims, as the JWT
// middleware stores it.
func typedToken(kind session.TokenKind, claims jwt.MapClaims) *jwt.Token {
	return &jwt.Token{Header: map[string]any{"alg": "RS256", "typ": string(kind)}, Claims: claims}
}

// TestGetUserSubject pins that only built-in tokens have their "<user>:<capability>" subject
// trimmed: an SSO subject containing colons (e.g. Keycloak federated "f:<id>:alice", or a
// user-chosen "admin:x") must not collapse into a different identity such as "admin". The
// token's kind decides which it is, not its claims.
func TestGetUserSubject(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name       string
		token      *jwt.Token
		expected   string
		wantIssuer string
		wantSSO    bool
		wantErr    error
	}{
		{
			name:       "built-in user",
			token:      typedToken(session.KindSession, jwt.MapClaims{"iss": session.SessionManagerClaimsIssuer, "sub": "admin:login"}),
			expected:   "admin",
			wantIssuer: session.SessionManagerClaimsIssuer,
		},
		{
			name: "SSO user with colons in subject",
			token: typedToken(session.KindSSO, jwt.MapClaims{
				"iss":                   session.SessionManagerClaimsIssuer,
				"sub":                   "admin:x",
				session.OIDCIssuerClaim: "https://idp.example.com",
			}),
			expected:   "admin:x",
			wantIssuer: "https://idp.example.com",
			wantSSO:    true,
		},
		{
			name: "delegated token of an SSO user",
			token: typedToken(session.KindDelegated, jwt.MapClaims{
				"iss":                          session.SessionManagerClaimsIssuer,
				"sub":                          "admin:x",
				session.OIDCIssuerClaim:        "https://idp.example.com",
				plugintoken.PrincipalTypeClaim: plugintoken.PrincipalTypeDelegated,
				plugintoken.ActClaim:           map[string]any{"sub": "plugin:main/sql-explorer", plugintoken.PluginUIDClaim: "uid"},
			}),
			expected:   "admin:x",
			wantIssuer: "https://idp.example.com",
			wantSSO:    true,
		},
		{
			name:    "IdP-issued token",
			token:   &jwt.Token{Header: map[string]any{"typ": "JWT"}, Claims: jwt.MapClaims{"iss": "https://idp.example.com", "sub": "f:1:alice"}},
			wantErr: session.ErrUnexpectedKind,
		},
		{
			name:    "untyped token",
			token:   &jwt.Token{Claims: jwt.MapClaims{"iss": session.SessionManagerClaimsIssuer, "sub": "admin:login"}},
			wantErr: session.ErrUnexpectedKind,
		},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.WithValue(context.Background(), common.UserCtxKey, tc.token) //nolint:staticcheck // mirrors how the JWT middleware stores the token
			// Only a delegated token reads its admitted delegation.
			ctx = WithDelegation(ctx, Delegation{})
			user, err := GetUser(ctx)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, user.Subject)
			assert.Equal(t, tc.wantIssuer, user.Issuer)
			assert.Equal(t, tc.wantSSO, user.IsSSO())
		})
	}
}

func TestGetScopeValues(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		desc   string
		claims jwt.MapClaims
		scopes []string
		out    []string
	}{
		{
			desc:   "empty claims",
			claims: jwt.MapClaims{},
			scopes: []string{"groups"},
			out:    []string{},
		},
		{
			desc:   "empty scopes",
			claims: jwt.MapClaims{"groups": []string{"my-org:my-team"}},
			scopes: nil,
			out:    []string{},
		},
		{
			desc:   "empty groups",
			claims: jwt.MapClaims{"groups": []string{}},
			scopes: []string{"groups"},
			out:    []string{},
		},
		{
			desc:   "single group",
			claims: jwt.MapClaims{"groups": []string{"my-org:my-team"}},
			scopes: []string{"groups"},
			out:    []string{"my-org:my-team"},
		},
		{
			desc:   "multiple groups",
			claims: jwt.MapClaims{"groups": []string{"my-org:my-team1", "my-org:my-team2"}},
			scopes: []string{"groups"},
			out:    []string{"my-org:my-team1", "my-org:my-team2"},
		},
		{
			desc:   "multiple groups and other",
			claims: jwt.MapClaims{"groups": []string{"my-org:my-team1", "my-org:my-team2"}, "other": []string{"other1", "other2"}},
			scopes: []string{"groups"},
			out:    []string{"my-org:my-team1", "my-org:my-team2"},
		},
		{
			desc:   "multiple groups and other with all scopes",
			claims: jwt.MapClaims{"groups": []string{"my-org:my-team1", "my-org:my-team2"}, "other": []string{"other1", "other2"}},
			scopes: []string{"groups", "other"},
			out:    []string{"my-org:my-team1", "my-org:my-team2", "other1", "other2"},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.out, getScopeValues(tc.claims, tc.scopes))
		})
	}
}

func newTestEnforcer(t *testing.T, policy string) *rbacTestEnforcer {
	t.Helper()
	return &rbacTestEnforcer{authorizer: newTestAuthorizer(t, policy), t: t}
}

type rbacTestEnforcer struct {
	authorizer *PolicyAuthorizer
	t          *testing.T
}

func (e *rbacTestEnforcer) assertAllowed(sub, resource, action, object string) {
	e.t.Helper()
	d, err := e.authorizer.Decide(context.Background(), User{Subject: sub}, Request{Resource: resource, Action: action, Object: object})
	require.NoError(e.t, err)
	assert.True(e.t, d.Allowed, "expected ALLOWED: sub=%s res=%s act=%s obj=%s", sub, resource, action, object)
}

func (e *rbacTestEnforcer) assertDenied(sub, resource, action, object string) {
	e.t.Helper()
	d, err := e.authorizer.Decide(context.Background(), User{Subject: sub}, Request{Resource: resource, Action: action, Object: object})
	require.NoError(e.t, err)
	assert.False(e.t, d.Allowed, "expected DENIED: sub=%s res=%s act=%s obj=%s", sub, resource, action, object)
}

func TestLoadAdminPolicy(t *testing.T) {
	t.Parallel()

	policy := strings.Join([]string{
		"g, admin-user, role:admin",
	}, "\n")

	enf := newTestEnforcer(t, policy)

	t.Run("admin can access global resources", func(t *testing.T) {
		t.Parallel()
		enf.assertAllowed("admin-user", ResourceClusters, ActionRead, "any-cluster")
		enf.assertAllowed("admin-user", ResourceClusters, ActionCreate, "new-cluster")
	})

	t.Run("admin can access cluster-scoped resources", func(t *testing.T) {
		t.Parallel()
		enf.assertAllowed("admin-user", ResourceNamespaces, ActionRead, "any-cluster/any-ns")
		enf.assertAllowed("admin-user", ResourceProviders, ActionRead, "prod/psmdb")
		enf.assertAllowed("admin-user", ResourceBackupClasses, ActionRead, "staging/my-class")
	})

	t.Run("admin can access cluster-namespaced resources", func(t *testing.T) {
		t.Parallel()
		enf.assertAllowed("admin-user", ResourceInstances, ActionRead, "prod/ns1/my-db")
		enf.assertAllowed("admin-user", ResourceInstances, ActionCreate, "prod/ns1/new-db")
		enf.assertAllowed("admin-user", ResourceBackups, ActionRead, "prod/default/backup-1")
		enf.assertAllowed("admin-user", ResourceRestores, ActionCreate, "staging/ns2/restore-1")
		enf.assertAllowed("admin-user", ResourceBackupStorages, ActionUpdate, "prod/default/my-storage")
	})

	t.Run("admin cannot access cluster-namespaced resources via v1 format", func(t *testing.T) {
		t.Parallel()
		// backup-storages is v2-only (cluster/namespace/name), so v1 namespace/name must fail.
		enf.assertDenied("admin-user", ResourceBackupStorages, ActionRead, "default/bs1")
	})

	t.Run("admin manages monitoring destinations", func(t *testing.T) {
		t.Parallel()
		for _, action := range []string{ActionCreate, ActionRead, ActionUpdate, ActionDelete} {
			enf.assertAllowed("admin-user", ResourceMonitoringDestinations, action, "prod/ns1/pmm-prod")
		}
	})

	t.Run("admin uses Secrets", func(t *testing.T) {
		t.Parallel()
		enf.assertAllowed("admin-user", ResourceSecrets, ActionUse, "prod/ns1/pmm-prod-credentials")
	})

	t.Run("admin only reads monitoring classes and bindings", func(t *testing.T) {
		t.Parallel()
		enf.assertAllowed("admin-user", ResourceMonitoringClasses, ActionRead, "prod/pmm")
		enf.assertAllowed("admin-user", ResourceMonitoringBindings, ActionRead, "prod/ns1/db1")
		for _, action := range []string{ActionCreate, ActionUpdate, ActionDelete} {
			enf.assertDenied("admin-user", ResourceMonitoringClasses, action, "prod/pmm")
			enf.assertDenied("admin-user", ResourceMonitoringBindings, action, "prod/ns1/db1")
		}
	})

	t.Run("admin only reads storage classes", func(t *testing.T) {
		t.Parallel()
		enf.assertAllowed("admin-user", ResourceStorageClasses, ActionRead, "prod/standard")
		for _, action := range []string{ActionCreate, ActionUpdate, ActionDelete} {
			enf.assertDenied("admin-user", ResourceStorageClasses, action, "prod/standard")
		}
	})

	t.Run("non-admin without policy is denied", func(t *testing.T) {
		t.Parallel()
		enf.assertDenied("random-user", ResourceClusters, ActionRead, "any-cluster")
		enf.assertDenied("random-user", ResourceInstances, ActionRead, "prod/ns1/db1")
		enf.assertDenied("random-user", ResourceProviders, ActionRead, "prod/psmdb")
	})
}

func TestEnforceWithSpecificPolicies(t *testing.T) {
	t.Parallel()

	t.Run("cluster-scoped with specific cluster", func(t *testing.T) {
		t.Parallel()
		policy := strings.Join([]string{
			"p, role:dev, providers, read, prod/*",
			"g, bob, role:dev",
		}, "\n")
		enf := newTestEnforcer(t, policy)
		enf.assertAllowed("bob", ResourceProviders, ActionRead, "prod/psmdb")
		enf.assertAllowed("bob", ResourceProviders, ActionRead, "prod/pxc")
		enf.assertDenied("bob", ResourceProviders, ActionRead, "staging/psmdb")
	})

	t.Run("cluster-namespaced with specific cluster and namespace", func(t *testing.T) {
		t.Parallel()
		policy := strings.Join([]string{
			"p, role:dev, instances, read, prod/ns1/*",
			"g, bob, role:dev",
		}, "\n")
		enf := newTestEnforcer(t, policy)
		enf.assertAllowed("bob", ResourceInstances, ActionRead, "prod/ns1/my-db")
		enf.assertDenied("bob", ResourceInstances, ActionRead, "prod/ns2/my-db")
		enf.assertDenied("bob", ResourceInstances, ActionRead, "staging/ns1/my-db")
	})

	t.Run("global resource with specific name", func(t *testing.T) {
		t.Parallel()
		policy := strings.Join([]string{
			"p, role:dev, clusters, read, prod",
			"g, bob, role:dev",
		}, "\n")
		enf := newTestEnforcer(t, policy)
		enf.assertAllowed("bob", ResourceClusters, ActionRead, "prod")
		enf.assertDenied("bob", ResourceClusters, ActionRead, "staging")
	})

	t.Run("read on a Secret does not grant use", func(t *testing.T) {
		t.Parallel()
		lines := []string{
			"p, role:dev, secrets, read, prod/ns1/*",
			"p, role:dev, secrets, use, prod/ns1/pmm-prod-credentials",
			"g, bob, role:dev",
		}
		enf := newTestEnforcer(t, strings.Join(lines, "\n"))
		enf.assertAllowed("bob", ResourceSecrets, ActionUse, "prod/ns1/pmm-prod-credentials")
		enf.assertAllowed("bob", ResourceSecrets, ActionRead, "prod/ns1/db1-root")
		enf.assertDenied("bob", ResourceSecrets, ActionUse, "prod/ns1/db1-root")
	})

	t.Run("action-specific permissions", func(t *testing.T) {
		t.Parallel()
		policy := strings.Join([]string{
			"p, role:reader, instances, read, prod/*/*",
			"g, bob, role:reader",
		}, "\n")
		enf := newTestEnforcer(t, policy)
		enf.assertAllowed("bob", ResourceInstances, ActionRead, "prod/ns1/db1")
		enf.assertDenied("bob", ResourceInstances, ActionCreate, "prod/ns1/db1")
		enf.assertDenied("bob", ResourceInstances, ActionDelete, "prod/ns1/db1")
	})
}

// cmWithPolicy returns the RBAC ConfigMap object handed to the informer's
// callbacks for the given policy.
func cmWithPolicy(policy string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: common.EverestRBACConfigMapName,
		},
		Data: map[string]string{
			"enabled":    "true",
			"policy.csv": policy,
		},
	}
}

// TestPolicyAuthorizerReload exercises reload, the body of the RBAC
// ConfigMap informer's callbacks.
func TestPolicyAuthorizerReload(t *testing.T) {
	t.Parallel()

	alice := User{Subject: "alice"}
	bob := User{Subject: "bob"}
	readInst := Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/ns/my-inst"}
	allowed := func(t *testing.T, a *PolicyAuthorizer, user User) bool {
		t.Helper()
		d, err := a.Decide(t.Context(), user, readInst)
		require.NoError(t, err)
		return d.Allowed
	}

	t.Run("reloads the policy on update", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "")
		require.False(t, allowed(t, a, alice))

		a.reload(cmWithPolicy("p, alice, instances, read, prod/ns/my-inst"))

		assert.True(t, allowed(t, a, alice))
	})

	t.Run("invalid policy is rejected", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "p, alice, instances, read, prod/ns/my-inst")
		require.True(t, allowed(t, a, alice))

		a.reload(cmWithPolicy("p, alice, not-a-real-resource, read, prod/ns/my-inst"))

		assert.True(t, allowed(t, a, alice), "the previous policy must be kept")
	})

	// Each invalid form of spec 013 §4.6 is rejected, keeping the previous
	// policy.
	for _, invalid := range []string{
		"p, alice, instances, read, **",
		"p, alice, instances, read, prod/ns/**",
		"p, alice, instances, read, prod/ns/a*b*",
		"p, alice, instances, read, prod/ns/my-?",
		"p, alice, instances, read, prod/ns/[ab]",
		"p, alice, instances, read, prod/ns/{a-b}",
		"p, alice, instances, read, prod//my-inst",
		"p, alice, instances, read, prod/my-inst",
		"p, alice, instances, read, prod/ns/my-inst/x",
		"p, alice, clusters, read, prod/ns",
	} {
		t.Run("rejects "+invalid, func(t *testing.T) {
			t.Parallel()
			a := newTestAuthorizer(t, "p, alice, instances, read, prod/ns/my-inst")

			// The new policy keeps alice's grant and adds the invalid line.
			a.reload(cmWithPolicy("p, bob, instances, read, prod/ns/my-inst\n" + invalid))

			assert.True(t, allowed(t, a, alice), "the previous policy must be kept")
			assert.False(t, allowed(t, a, bob), "no line of the invalid policy may load")
		})
	}

	t.Run("drops lines that never match", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "")

		a.reload(cmWithPolicy("p, alice, instances, read, prod/ns/my-inst\np, alice, instances, read, prod/-*/*"))

		grants, err := a.snapshot(t.Context()).grants(alice)
		require.NoError(t, err)
		assert.Equal(t, []Grant{{Holder: "alice", Resource: "instances", Action: "read", Object: "prod/ns/my-inst"}}, grants)
		assert.True(t, allowed(t, a, alice))
	})

	t.Run("loads the policy it is given", func(t *testing.T) {
		t.Parallel()
		// The ConfigMap the cluster holds grants bob. The reload must load
		// the ConfigMap the informer delivered, never fetch it again.
		a := newTestAuthorizer(t, "p, bob, instances, read, prod/ns/my-inst")

		a.reload(cmWithPolicy("p, alice, instances, read, prod/ns/my-inst"))

		assert.True(t, allowed(t, a, alice))
		assert.False(t, allowed(t, a, bob))
	})

	t.Run("keeps the policy when policy.csv is missing", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "p, alice, instances, read, prod/ns/my-inst")

		cm := cmWithPolicy("")
		delete(cm.Data, "policy.csv")
		a.reload(cm)

		assert.True(t, allowed(t, a, alice))
	})

	t.Run("follows the enabled flag", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "")
		require.False(t, allowed(t, a, alice))

		cm := cmWithPolicy("")
		cm.Data["enabled"] = "false"
		a.reload(cm)
		assert.True(t, allowed(t, a, alice))

		a.reload(cmWithPolicy(""))
		assert.False(t, allowed(t, a, alice))
	})

	t.Run("keeps the admin rules", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "g, alice, role:admin")
		require.True(t, allowed(t, a, alice))

		a.reload(cmWithPolicy("g, alice, role:admin\np, bob, instances, read, prod/ns/my-inst"))

		assert.True(t, allowed(t, a, alice))
		assert.True(t, allowed(t, a, bob))
	})
}

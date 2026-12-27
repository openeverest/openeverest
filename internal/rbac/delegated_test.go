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
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/session"
)

func TestActorAllows(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc     string
		declared []plugintoken.Permission
		resource string
		action   string
		want     bool
	}{
		{desc: "nothing declared", resource: ResourceInstances, action: ActionRead, want: false},
		{desc: "exact match", declared: []plugintoken.Permission{{Verb: ActionRead, Resource: ResourceInstances}}, resource: ResourceInstances, action: ActionRead, want: true},
		{desc: "read does not imply read-connection", declared: []plugintoken.Permission{{Verb: ActionRead, Resource: ResourceInstances}}, resource: ResourceInstances, action: ActionReadConnection, want: false},
		{desc: "other resource", declared: []plugintoken.Permission{{Verb: ActionRead, Resource: ResourceInstances}}, resource: ResourceSecrets, action: ActionRead, want: false},
		{desc: "wildcard verb is not declared access", declared: []plugintoken.Permission{{Verb: ActionAll, Resource: ResourceInstances}}, resource: ResourceInstances, action: ActionDelete, want: false},
		{desc: "wildcard resource is not declared access", declared: []plugintoken.Permission{{Verb: ActionRead, Resource: ActionAll}}, resource: ResourceSecrets, action: ActionRead, want: false},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ActorAllows(tc.declared, tc.resource, tc.action))
		})
	}
}

func TestGetUser_DelegatedToken(t *testing.T) {
	t.Parallel()

	token := typedToken(session.KindDelegated, jwt.MapClaims{
		"iss":                          session.SessionManagerClaimsIssuer,
		"sub":                          "alice:login",
		"groups":                       []any{"forged"},
		plugintoken.PrincipalTypeClaim: plugintoken.PrincipalTypeDelegated,
		plugintoken.ActClaim: map[string]any{
			"sub":                      "plugin:main/sql-explorer",
			plugintoken.PluginUIDClaim: "plugin-uid",
		},
	})
	permissions := []plugintoken.Permission{{Verb: "read", Resource: "instances"}}
	ctx := context.WithValue(context.Background(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key
	ctx = WithDelegation(ctx, Delegation{Groups: []string{"dba"}, Permissions: permissions})

	user, err := GetUser(ctx)
	require.NoError(t, err)

	assert.Equal(t, "alice", user.Subject, "a delegated token identifies the user exactly as their session does")
	assert.Equal(t, PrincipalDelegated, user.Kind)
	assert.Equal(t, []string{"dba"}, user.Groups, "groups come only from the admitted delegation")
	assert.Equal(t, "plugin:main/sql-explorer", user.Actor)
	assert.Equal(t, "plugin-uid", user.ActorUID)
	assert.Equal(t, permissions, user.ActorPermissions)
}

func TestGetUser_DelegatedTokenRequiresAdmission(t *testing.T) {
	t.Parallel()

	token := typedToken(session.KindDelegated, jwt.MapClaims{
		"iss":                          session.SessionManagerClaimsIssuer,
		"sub":                          "alice:login",
		plugintoken.PrincipalTypeClaim: plugintoken.PrincipalTypeDelegated,
		plugintoken.ActClaim:           map[string]any{"sub": "plugin:main/sql-explorer", plugintoken.PluginUIDClaim: "uid"},
	})
	ctx := context.WithValue(context.Background(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key

	_, err := GetUser(ctx)
	require.Error(t, err)
}

func TestGetUser_RejectsInvalidPrincipals(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc    string
		kind    session.TokenKind
		claims  jwt.MapClaims
		wantErr error
	}{
		{
			desc:    "legacy daemon permissions",
			kind:    session.KindSession,
			claims:  jwt.MapClaims{"iss": session.SessionManagerClaimsIssuer, "sub": "plugin:audit", "permissions": []any{}},
			wantErr: plugintoken.ErrInvalidPrincipal,
		},
		{
			desc:    "workload token without its plugin and workload bindings",
			kind:    session.KindWorkload,
			claims:  jwt.MapClaims{"iss": session.SessionManagerClaimsIssuer, "sub": "plugin:main/audit", plugintoken.PrincipalTypeClaim: plugintoken.PrincipalTypePlugin},
			wantErr: plugintoken.ErrInvalidPrincipal,
		},
		{
			desc:    "reserved SSO subject",
			kind:    session.KindSSO,
			claims:  jwt.MapClaims{"iss": session.SessionManagerClaimsIssuer, "sub": "plugin:main/audit", session.OIDCIssuerClaim: "https://idp.example.com"},
			wantErr: ErrReservedSubject,
		},
		{
			desc:    "delegated claims in a session token",
			kind:    session.KindSession,
			claims:  jwt.MapClaims{"iss": session.SessionManagerClaimsIssuer, "sub": "alice:login", plugintoken.PrincipalTypeClaim: plugintoken.PrincipalTypeDelegated, plugintoken.ActClaim: map[string]any{"sub": "plugin:main/sql-explorer", plugintoken.PluginUIDClaim: "uid"}},
			wantErr: plugintoken.ErrInvalidPrincipal,
		},
		{
			desc:    "workload claims in a delegated token",
			kind:    session.KindDelegated,
			claims:  workloadClaims(testWorkloadSubject, "audit-uid"),
			wantErr: plugintoken.ErrInvalidPrincipal,
		},
		{
			desc:    "reserved group",
			kind:    session.KindSession,
			claims:  jwt.MapClaims{"iss": session.SessionManagerClaimsIssuer, "sub": "alice:login", "groups": []any{"svc:ci"}},
			wantErr: ErrReservedSubject,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			ctx := context.WithValue(context.Background(), common.UserCtxKey, typedToken(tc.kind, tc.claims)) //nolint:staticcheck // the JWT middleware stores the token under this key
			_, err := GetUser(ctx)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestActorNarrow(t *testing.T) {
	t.Parallel()

	declared := []plugintoken.Permission{
		{Verb: ActionRead, Resource: ResourceInstances},
		{Verb: ActionRead, Resource: ResourceBackups},
		{Verb: ActionAll, Resource: ResourceSecrets},
	}
	testCases := []struct {
		desc             string
		resource, action string
		want             [][2]string
	}{
		{desc: "exact row", resource: ResourceInstances, action: ActionRead, want: [][2]string{{ResourceInstances, ActionRead}}},
		{desc: "undeclared verb", resource: ResourceInstances, action: ActionDelete},
		{desc: "wildcard action narrowed", resource: ResourceInstances, action: ActionAll, want: [][2]string{{ResourceInstances, ActionRead}}},
		{desc: "wildcard resource narrowed", resource: ActionAll, action: ActionRead, want: [][2]string{{ResourceInstances, ActionRead}, {ResourceBackups, ActionRead}}},
		{desc: "wildcard declaration ignored", resource: ResourceSecrets, action: ActionRead},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ActorNarrow(declared, tc.resource, tc.action))
		})
	}
}

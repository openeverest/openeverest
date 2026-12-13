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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// A plugin acting for a user with a delegated token gets only what both the
// user's policy and the plugin's declaration allow (spec 005 §4.12).
func TestEnforce_DelegatedToken(t *testing.T) {
	t.Parallel()

	readInstances := []plugintoken.Permission{{Verb: rbac.ActionRead, Resource: rbac.ResourceInstances}}
	const object = "prod/ns1/db1"

	testCases := []struct {
		desc     string
		policy   string
		user     rbac.User
		resource string
		action   string
		wantErr  error
	}{
		{
			desc:     "user allowed, plugin declared it",
			policy:   newPolicy("g, bob, role:admin"),
			user:     rbac.User{Subject: "bob", Kind: rbac.PrincipalDelegated, Actor: "plugin:main/sql-explorer", ActorPermissions: readInstances},
			resource: rbac.ResourceInstances,
			action:   rbac.ActionRead,
		},
		{
			desc:     "user allowed, plugin did not declare it",
			policy:   newPolicy("g, bob, role:admin"),
			user:     rbac.User{Subject: "bob", Kind: rbac.PrincipalDelegated, Actor: "plugin:main/sql-explorer", ActorPermissions: readInstances},
			resource: rbac.ResourceInstances,
			action:   rbac.ActionDelete,
			wantErr:  ErrInsufficientPermissions,
		},
		{
			desc:     "plugin declared nothing",
			policy:   newPolicy("g, bob, role:admin"),
			user:     rbac.User{Subject: "bob", Kind: rbac.PrincipalDelegated, Actor: "plugin:main/sql-explorer"},
			resource: rbac.ResourceInstances,
			action:   rbac.ActionRead,
			wantErr:  ErrInsufficientPermissions,
		},
		{
			desc:     "plugin declared it, user not allowed",
			policy:   newPolicy("p, role:other, instances, read, staging/*/*", "g, bob, role:other"),
			user:     rbac.User{Subject: "bob", Kind: rbac.PrincipalDelegated, Actor: "plugin:main/sql-explorer", ActorPermissions: readInstances},
			resource: rbac.ResourceInstances,
			action:   rbac.ActionRead,
			wantErr:  ErrInsufficientPermissions,
		},
		{
			desc:     "wildcard declaration does not match",
			policy:   newPolicy("g, bob, role:admin"),
			user:     rbac.User{Subject: "bob", Kind: rbac.PrincipalDelegated, Actor: "plugin:main/sql-explorer", ActorPermissions: []plugintoken.Permission{{Verb: rbac.ActionAll, Resource: rbac.ActionAll}}},
			resource: rbac.ResourceInstances,
			action:   rbac.ActionRead,
			wantErr:  ErrInsufficientPermissions,
		},
		{
			desc:     "group grant still applies",
			policy:   newPolicy("p, role:dba, instances, read, prod/*/*", "g, dba, role:dba"),
			user:     rbac.User{Subject: "bob", Groups: []string{"dba"}, Kind: rbac.PrincipalDelegated, Actor: "plugin:main/sql-explorer", ActorPermissions: readInstances},
			resource: rbac.ResourceInstances,
			action:   rbac.ActionRead,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			ctx := testUserContext(tc.user)
			enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(tc.policy), zap.NewNop().Sugar())
			require.NoError(t, err)
			h := &rbacHandler{log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter}

			err = h.enforce(ctx, tc.resource, tc.action, object)

			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestGetUserPermissions_DelegatedTokenReportsDeclaredOnly(t *testing.T) {
	t.Parallel()

	user := rbac.User{
		Subject:          "bob",
		Kind:             rbac.PrincipalDelegated,
		Actor:            "plugin:main/sql-explorer",
		ActorPermissions: []plugintoken.Permission{{Verb: rbac.ActionRead, Resource: rbac.ResourceInstances}},
	}
	ctx := testUserContext(user)
	policy := newPolicy(
		"p, role:dev, instances, read, prod/*/*",
		"p, role:dev, instances, delete, prod/*/*",
		"g, bob, role:dev",
	)
	enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(policy), zap.NewNop().Sugar())
	require.NoError(t, err)
	next := &handlers.MockHandler{}
	next.On("GetUserPermissions", mock.Anything).Return(&api.UserPermissions{Enabled: true}, nil)
	h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

	perms, err := h.GetUserPermissions(ctx)
	require.NoError(t, err)

	require.NotNil(t, perms.Permissions)
	assert.Equal(t, [][]string{{"bob", "instances", "read", "prod/*/*"}}, *perms.Permissions)
}

// An admin's rows grant "*" actions; the report narrows them to what the
// plugin declared instead of dropping them.
func TestGetUserPermissions_DelegatedTokenNarrowsWildcards(t *testing.T) {
	t.Parallel()

	user := rbac.User{
		Subject: "bob",
		Kind:    rbac.PrincipalDelegated,
		Actor:   "plugin:main/sql-explorer",
		ActorPermissions: []plugintoken.Permission{
			{Verb: rbac.ActionRead, Resource: rbac.ResourceInstances},
			{Verb: rbac.ActionReadConnection, Resource: rbac.ResourceInstances},
		},
	}
	ctx := testUserContext(user)
	policy := newPolicy("p, role:ops, instances, *, prod/*/*", "p, role:ops, *, read, staging/*/*", "g, bob, role:ops")
	enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(policy), zap.NewNop().Sugar())
	require.NoError(t, err)
	next := &handlers.MockHandler{}
	next.On("GetUserPermissions", mock.Anything).Return(&api.UserPermissions{Enabled: true}, nil)
	h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

	perms, err := h.GetUserPermissions(ctx)
	require.NoError(t, err)

	require.NotNil(t, perms.Permissions)
	assert.ElementsMatch(t, [][]string{
		{"bob", "instances", "read", "prod/*/*"},
		{"bob", "instances", "read-connection", "prod/*/*"},
		{"bob", "instances", "read", "staging/*/*"},
	},
		*perms.Permissions,
	)
}

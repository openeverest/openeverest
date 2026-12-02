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

	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
	"github.com/openeverest/openeverest/v2/pkg/session"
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
		{desc: "any verb", declared: []plugintoken.Permission{{Verb: ActionAll, Resource: ResourceInstances}}, resource: ResourceInstances, action: ActionDelete, want: true},
		{desc: "any resource", declared: []plugintoken.Permission{{Verb: ActionRead, Resource: ActionAll}}, resource: ResourceSecrets, action: ActionRead, want: true},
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

	token := &jwt.Token{Claims: jwt.MapClaims{
		"iss":    session.SessionManagerClaimsIssuer,
		"sub":    "alice:login",
		"groups": []any{"dba"},
		"act":    map[string]any{"sub": "plugin:sql-explorer"},
		"permissions": []any{
			map[string]any{"verb": "read", "resource": "instances"},
		},
	}}
	ctx := context.WithValue(context.Background(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key

	user, err := GetUser(ctx)
	require.NoError(t, err)

	assert.Equal(t, "alice", user.Subject, "a delegated token identifies the user exactly as their session does")
	assert.Equal(t, []string{"dba"}, user.Groups)
	assert.Equal(t, "plugin:sql-explorer", user.Actor)
	assert.Equal(t, []plugintoken.Permission{{Verb: "read", Resource: "instances"}}, user.ActorPermissions)
}

func TestGetUser_SessionTokenHasNoActor(t *testing.T) {
	t.Parallel()

	// A daemon token carries permissions but acts for no one.
	token := &jwt.Token{Claims: jwt.MapClaims{
		"iss":         session.SessionManagerClaimsIssuer,
		"sub":         "plugin:audit",
		"permissions": []any{map[string]any{"verb": "read", "resource": "instances"}},
	}}
	ctx := context.WithValue(context.Background(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key

	user, err := GetUser(ctx)
	require.NoError(t, err)
	assert.Empty(t, user.Actor)
	assert.Empty(t, user.ActorPermissions)
}

func TestActorNarrow(t *testing.T) {
	t.Parallel()

	declared := []plugintoken.Permission{
		{Verb: ActionRead, Resource: ResourceInstances},
		{Verb: ActionAll, Resource: ResourceBackups},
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
		{desc: "declared wildcard verb keeps the row's", resource: ResourceBackups, action: ActionDelete, want: [][2]string{{ResourceBackups, ActionDelete}}},
		{desc: "undeclared resource", resource: ResourceSecrets, action: ActionAll},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ActorNarrow(declared, tc.resource, tc.action))
		})
	}
}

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
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// unlistedBindings is an Authorizer that cannot list what it binds to a
// user, like an external decision point.
type unlistedBindings struct {
	rbac.Authorizer
}

func (unlistedBindings) Bindings(context.Context, rbac.User) (rbac.UserBindings, error) {
	return rbac.UserBindings{}, rbac.ErrGrantsUnavailable
}

func TestRBAC_GetWhoAmI(t *testing.T) {
	t.Parallel()

	policy := newPolicy(
		"p, role:dev, instances, read, prod/dev/*",
		"p, role:dev, backups, *, prod/dev/*",
		"p, alice, namespaces, read, prod/dev",
		"g, alice, role:dev",
		"g, dba, role:dev",
	)

	tests := []struct {
		name     string
		user     rbac.User
		unlisted bool
		want     *api.WhoAmI
	}{
		{
			name: "local account",
			user: rbac.User{Subject: "alice", Kind: rbac.PrincipalUser, Issuer: session.SessionManagerClaimsIssuer},
			want: &api.WhoAmI{
				Subject:        "alice",
				Kind:           api.WhoAmIKindLocal,
				Issuer:         session.SessionManagerClaimsIssuer,
				Groups:         []string{},
				Roles:          []api.WhoAmIRole{{Name: "role:dev", Via: api.WhoAmIRoleViaUser}},
				EffectiveRules: new(3),
			},
		},
		{
			name: "SSO user with groups",
			user: rbac.User{Subject: "f:1:alice", Kind: rbac.PrincipalUser, Issuer: "https://idp.example.com", Groups: []string{"dba", "readers"}},
			want: &api.WhoAmI{
				Subject:        "f:1:alice",
				Kind:           api.WhoAmIKindSso,
				Issuer:         "https://idp.example.com",
				Groups:         []string{"dba", "readers"},
				Roles:          []api.WhoAmIRole{{Name: "role:dev", Via: api.WhoAmIRoleViaGroup, Group: new("dba")}},
				EffectiveRules: new(2),
			},
		},
		{
			name: "no grants at all",
			user: rbac.User{Subject: "mallory", Kind: rbac.PrincipalUser, Issuer: session.SessionManagerClaimsIssuer},
			want: &api.WhoAmI{
				Subject:        "mallory",
				Kind:           api.WhoAmIKindLocal,
				Issuer:         session.SessionManagerClaimsIssuer,
				Groups:         []string{},
				Roles:          []api.WhoAmIRole{},
				EffectiveRules: new(0),
			},
		},
		{
			name:     "an authorizer that cannot list its grants",
			user:     rbac.User{Subject: "alice", Kind: rbac.PrincipalUser, Issuer: session.SessionManagerClaimsIssuer},
			unlisted: true,
			want: &api.WhoAmI{
				Subject: "alice",
				Kind:    api.WhoAmIKindLocal,
				Issuer:  session.SessionManagerClaimsIssuer,
				Groups:  []string{},
				Roles:   []api.WhoAmIRole{},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			next := &handlers.MockHandler{}
			next.On("GetWhoAmI", mock.Anything).Return(&api.WhoAmI{}, nil)
			h, ctx := newDenialHandler(t, policy, next, tt.user)
			if tt.unlisted {
				h.h.authorizer = unlistedBindings{Authorizer: h.h.authorizer}
			}

			got, err := h.GetWhoAmI(ctx)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestRBAC_GetWhoAmIRefusesDelegatedTokens checks that a plugin acting for
// the user never learns the user's groups and roles.
func TestRBAC_GetWhoAmIRefusesDelegatedTokens(t *testing.T) {
	t.Parallel()

	next := &handlers.MockHandler{}
	h, ctx := newDenialHandler(t, newPolicy("g, alice, role:admin"), next, rbac.User{
		Subject:          "alice",
		Groups:           []string{"dba"},
		Kind:             rbac.PrincipalDelegated,
		Actor:            "plugin:main/audit",
		ActorPermissions: []plugintoken.Permission{{Resource: "*", Verb: "*"}},
	})

	got, err := h.GetWhoAmI(ctx)
	assert.Nil(t, got)
	causes := denialCauses(t, err)
	require.Len(t, causes, 1)
	assert.Equal(t, handlers.ReasonPluginTokenDenied, causes[0].Reason)
	assert.Empty(t, causes[0].Required)
	next.AssertNotCalled(t, "GetWhoAmI", mock.Anything)
}

// TestRBAC_CreateSelfAccessReviewNeedsNoGrant checks that a caller without
// any grant reaches the rest of the chain with its review.
func TestRBAC_CreateSelfAccessReviewNeedsNoGrant(t *testing.T) {
	t.Parallel()

	review := &api.SelfAccessReviewRequest{Items: []api.SelfAccessReviewItem{{Id: "a", Operation: "getSettings"}}}
	next := &handlers.MockHandler{}
	next.On("CreateSelfAccessReview", mock.Anything, review).Return(&api.SelfAccessReview{}, nil)
	authorizer, err := rbac.NewAuthorizer(t.Context(), newConfigMapMock(newPolicy()), zap.NewNop().Sugar())
	require.NoError(t, err)
	h := &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: authorizer, userGetter: testUserGetter}

	got, err := h.CreateSelfAccessReview(testUserContext(rbac.User{Subject: "mallory"}), review)
	require.NoError(t, err)
	want := &api.SelfAccessReview{Items: []api.SelfAccessReviewAnswer{
		{Id: "a", Decision: decision(api.SelfAccessReviewAnswerDecisionAllowed)},
	}}
	assert.Equal(t, want, got)
}

// failingRevisions is an Authorizer whose revisions fail.
type failingRevisions struct {
	rbac.Authorizer
}

func (failingRevisions) Revision(context.Context, rbac.User) (rbac.Revision, error) {
	return "", errors.New("boom")
}

// TestRBAC_GetAuthorizationRevision checks that any caller, a plugin acting
// for the user included, gets its own revision without any grant.
func TestRBAC_GetAuthorizationRevision(t *testing.T) {
	t.Parallel()

	policy := newPolicy(
		"p, role:dev, instances, read, prod/dev/*",
		"g, alice, role:dev",
	)
	alice := rbac.User{Subject: "alice", Kind: rbac.PrincipalUser, Issuer: session.SessionManagerClaimsIssuer}
	delegated := alice
	delegated.Kind = rbac.PrincipalDelegated
	delegated.Actor = "plugin:main/audit"
	delegated.ActorPermissions = []plugintoken.Permission{{Resource: "instances", Verb: "read"}}
	mallory := rbac.User{Subject: "mallory", Kind: rbac.PrincipalUser, Issuer: session.SessionManagerClaimsIssuer}

	newHandler := func(t *testing.T, user rbac.User, opts ...rbac.AuthorizerOption) (*replayHandler, context.Context, *handlers.MockHandler) {
		t.Helper()
		ctx := testUserContext(user)
		authorizer, err := rbac.NewAuthorizer(ctx, newConfigMapMock(policy), zap.NewNop().Sugar(), opts...)
		require.NoError(t, err)
		next := &handlers.MockHandler{}
		next.On("GetAuthorizationRevision", mock.Anything).Return(&api.AuthorizationRevision{}, nil)
		return replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: authorizer, userGetter: testUserGetter}), ctx, next
	}
	revisionOf := func(t *testing.T, user rbac.User) string {
		t.Helper()
		h, ctx, next := newHandler(t, user, rbac.WithRevisionKey(testRevisionKey()))
		got, err := h.GetAuthorizationRevision(ctx)
		require.NoError(t, err)
		require.NotNil(t, got.Revision)
		next.AssertCalled(t, "GetAuthorizationRevision", mock.Anything)

		want, err := h.h.authorizer.Revision(ctx, user)
		require.NoError(t, err)
		assert.Equal(t, string(want), *got.Revision)
		return *got.Revision
	}

	t.Run("a caller with no grants", func(t *testing.T) {
		t.Parallel()
		assert.NotEmpty(t, revisionOf(t, mallory))
	})

	t.Run("a delegated token has its own revision", func(t *testing.T) {
		t.Parallel()
		assert.NotEqual(t, revisionOf(t, alice), revisionOf(t, delegated))
	})

	t.Run("none when the authorizer computes no revision", func(t *testing.T) {
		t.Parallel()
		h, ctx, _ := newHandler(t, alice)
		got, err := h.GetAuthorizationRevision(ctx)
		require.NoError(t, err)
		assert.Equal(t, &api.AuthorizationRevision{}, got)
	})

	t.Run("a failing revision fails", func(t *testing.T) {
		t.Parallel()
		h, ctx, _ := newHandler(t, alice, rbac.WithRevisionKey(testRevisionKey()))
		h.h.authorizer = failingRevisions{Authorizer: h.h.authorizer}
		got, err := h.GetAuthorizationRevision(ctx)
		require.Error(t, err)
		assert.Nil(t, got)
	})
}

// testRevisionKey returns a revision key of the shortest length accepted.
func testRevisionKey() []byte {
	return bytes.Repeat([]byte{0x5a}, 32) //nolint:mnd // the shortest key accepted
}

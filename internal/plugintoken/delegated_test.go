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

package plugintoken

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/session"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return NewServiceWithKey(key)
}

func testPluginRef() PluginRef {
	return PluginRef{Cluster: "main", Name: "sql-explorer", UID: "plugin-uid"}
}

func sessionClaims(extra jwt.MapClaims) jwt.MapClaims {
	claims := jwt.MapClaims{
		"sub": "alice",
		"jti": "session-jti",
		"exp": float64(time.Now().Add(time.Hour).Unix()),
	}
	maps.Copy(claims, extra)
	return claims
}

// userToken returns a verified session token with claims: an SSO session
// when they name an OIDC issuer, and a password session otherwise.
func userToken(claims jwt.MapClaims) *jwt.Token {
	kind := session.KindSession
	if _, ok := claims[session.OIDCIssuerClaim]; ok {
		kind = session.KindSSO
	}
	return typedToken(kind, claims)
}

func typedToken(kind session.TokenKind, claims jwt.MapClaims) *jwt.Token {
	return &jwt.Token{Header: map[string]any{"alg": "RS256", "typ": string(kind)}, Claims: claims}
}

// parse verifies raw as an API token and returns its claims.
func parse(t *testing.T, s *Service, raw string) jwt.MapClaims {
	t.Helper()
	token, err := session.ParseAccessToken(raw, func(*jwt.Token) (any, error) {
		return s.signingKey.Public(), nil
	})
	require.NoError(t, err)
	claims, ok := token.Claims.(jwt.MapClaims)
	require.True(t, ok)
	return claims
}

// parseKind verifies raw as a token of kind only, and returns its claims.
func parseKind(t *testing.T, s *Service, raw string, kind session.TokenKind) jwt.MapClaims {
	t.Helper()
	token, err := session.Parse(raw, func(*jwt.Token) (any, error) {
		return s.signingKey.Public(), nil
	}, kind)
	require.NoError(t, err)
	claims, ok := token.Claims.(jwt.MapClaims)
	require.True(t, ok)
	return claims
}

func TestMintDelegated_Claims(t *testing.T) {
	t.Parallel()
	s := newTestService(t)
	user := sessionClaims(jwt.MapClaims{
		"sub":                "alice@example.com",
		"oidc_issuer":        "https://idp.example.com",
		"email":              "alice@example.com",
		"groups":             []any{"dba", "ops"},
		"refresh_token_hash": "must-not-be-copied",
	})

	raw, err := s.MintDelegated(userToken(user), testPluginRef())
	require.NoError(t, err)
	claims := parseKind(t, s, raw, session.KindDelegated)

	assert.Equal(t, session.SessionManagerClaimsIssuer, claims["iss"])
	aud, err := claims.GetAudience()
	require.NoError(t, err)
	assert.Equal(t, jwt.ClaimStrings{session.APIAudience}, aud)
	assert.Equal(t, "alice@example.com", claims["sub"])
	assert.Equal(t, "https://idp.example.com", claims["oidc_issuer"])
	assert.Equal(t, "alice@example.com", claims["email"])
	assert.Equal(t, PrincipalTypeDelegated, claims[PrincipalTypeClaim])
	assert.Equal(t, "session-jti", claims[ParentJTIClaim])
	assert.InDelta(t, user["exp"], claims[ParentExpClaim], 0)
	assert.NotEqual(t, "session-jti", claims["jti"], "a delegated token gets its own ID")
	assert.NotContains(t, claims, "permissions")
	assert.NotContains(t, claims, "refresh_token_hash")
	assert.NotContains(t, claims, "nbf", "another replica's clock may run behind")

	actor, ok := DelegatedActor(claims)
	assert.True(t, ok)
	assert.Equal(t, testPluginRef(), actor)
}

func TestMintDelegated_GroupsAreSealed(t *testing.T) {
	t.Parallel()
	s := newTestService(t)
	user := sessionClaims(jwt.MapClaims{"groups": []any{"dba-secret-team"}})

	raw, err := s.MintDelegated(userToken(user), testPluginRef())
	require.NoError(t, err)
	claims := parse(t, s, raw)

	assert.NotContains(t, claims, GroupsClaim)
	payload, err := base64.RawURLEncoding.DecodeString(strings.Split(raw, ".")[1])
	require.NoError(t, err)
	assert.NotContains(t, string(payload), "dba-secret-team", "the plugin must not be able to read the groups")

	groups, err := s.UnsealGroups(claims)
	require.NoError(t, err)
	assert.Equal(t, []string{"dba-secret-team"}, groups)

	_, err = newTestService(t).UnsealGroups(claims)
	require.Error(t, err, "groups sealed under another key must not open")
}

func TestMintDelegated_NoGroups(t *testing.T) {
	t.Parallel()
	s := newTestService(t)

	raw, err := s.MintDelegated(userToken(sessionClaims(jwt.MapClaims{"sub": "admin:login"})), testPluginRef())
	require.NoError(t, err)
	claims := parse(t, s, raw)

	assert.NotContains(t, claims, SealedGroupsClaim)
	groups, err := s.UnsealGroups(claims)
	require.NoError(t, err)
	assert.Empty(t, groups)
}

func TestMintDelegated_Expiry(t *testing.T) {
	t.Parallel()
	s := newTestService(t)

	testCases := []struct {
		desc       string
		userExp    time.Duration
		wantAtMost time.Duration
	}{
		{desc: "capped at the delegated TTL", userExp: time.Hour, wantAtMost: DelegatedTTL},
		{desc: "never outlives the session", userExp: time.Minute, wantAtMost: time.Minute},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			user := sessionClaims(jwt.MapClaims{"exp": float64(time.Now().Add(tc.userExp).Unix())})

			raw, err := s.MintDelegated(userToken(user), testPluginRef())
			require.NoError(t, err)
			exp, err := parse(t, s, raw).GetExpirationTime()
			require.NoError(t, err)

			assert.WithinDuration(t, exp.Time, time.Now().Add(tc.wantAtMost), 2*time.Second)
		})
	}
}

func TestMintDelegated_RejectsInvalidInput(t *testing.T) {
	t.Parallel()
	s := newTestService(t)
	testCases := []struct {
		desc   string
		token  *jwt.Token
		plugin PluginRef
	}{
		{desc: "no subject", token: userToken(sessionClaims(jwt.MapClaims{"sub": ""})), plugin: testPluginRef()},
		{desc: "no parent ID", token: userToken(sessionClaims(jwt.MapClaims{"jti": ""})), plugin: testPluginRef()},
		{desc: "no parent expiry", token: userToken(jwt.MapClaims{"sub": "alice", "jti": "session-jti"}), plugin: testPluginRef()},
		{desc: "no plugin UID", token: userToken(sessionClaims(nil)), plugin: PluginRef{Cluster: "main", Name: "sql-explorer"}},
		{desc: "a plugin name that is not canonical", token: userToken(sessionClaims(nil)), plugin: PluginRef{Cluster: "main", Name: "sql.explorer", UID: "uid"}},
		{desc: "already delegated", token: userToken(sessionClaims(jwt.MapClaims{PrincipalTypeClaim: PrincipalTypeDelegated})), plugin: testPluginRef()},
		{desc: "a delegated token", token: typedToken(session.KindDelegated, sessionClaims(nil)), plugin: testPluginRef()},
		{desc: "a workload token", token: typedToken(session.KindWorkload, sessionClaims(nil)), plugin: testPluginRef()},
		{desc: "an untyped token", token: &jwt.Token{Header: map[string]any{"typ": "JWT"}, Claims: sessionClaims(nil)}, plugin: testPluginRef()},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			_, err := s.MintDelegated(tc.token, tc.plugin)
			require.Error(t, err)
		})
	}
}

func TestPrincipalType(t *testing.T) {
	t.Parallel()
	delegated := jwt.MapClaims{
		PrincipalTypeClaim: PrincipalTypeDelegated,
		ActClaim:           map[string]any{"sub": "plugin:main/audit", PluginUIDClaim: "uid"},
	}
	testCases := []struct {
		desc    string
		claims  jwt.MapClaims
		want    string
		wantErr bool
	}{
		{desc: "legacy user token", claims: jwt.MapClaims{"sub": "alice"}},
		{desc: "delegated token", claims: delegated, want: PrincipalTypeDelegated},
		{desc: "workload token", claims: testWorkloadClaims(nil), want: PrincipalTypePlugin},
		{desc: "workload token without its workload", claims: jwt.MapClaims{PrincipalTypeClaim: PrincipalTypePlugin}, wantErr: true},
		{desc: "workload token with an actor", claims: testWorkloadClaims(jwt.MapClaims{ActClaim: map[string]any{"sub": "plugin:main/audit", PluginUIDClaim: "uid"}}), wantErr: true},
		{desc: "workload token with groups", claims: testWorkloadClaims(jwt.MapClaims{GroupsClaim: []any{"role:admin"}}), wantErr: true},
		{desc: "workload token with a parent session", claims: testWorkloadClaims(jwt.MapClaims{ParentJTIClaim: "jti"}), wantErr: true},
		{desc: "untyped workload claims", claims: jwt.MapClaims{"sub": "alice", WorkloadClaim: make(map[string]any)}, wantErr: true},
		{desc: "delegated token with workload claims", claims: func() jwt.MapClaims {
			c := maps.Clone(delegated)
			c[WorkloadClaim] = make(map[string]any)
			return c
		}(), wantErr: true},
		{desc: "untyped actor", claims: jwt.MapClaims{ActClaim: map[string]any{"sub": "plugin:main/audit"}}, wantErr: true},
		{desc: "untyped legacy permissions", claims: jwt.MapClaims{"permissions": []any{}}, wantErr: true},
		{desc: "unknown type", claims: jwt.MapClaims{PrincipalTypeClaim: "service"}, wantErr: true},
		{desc: "delegated without actor", claims: jwt.MapClaims{PrincipalTypeClaim: PrincipalTypeDelegated}, wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			got, err := PrincipalType(tc.claims)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrInvalidPrincipal)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPrincipalTypeOf(t *testing.T) {
	t.Parallel()
	delegated := jwt.MapClaims{
		"sub":              "alice",
		PrincipalTypeClaim: PrincipalTypeDelegated,
		ActClaim:           map[string]any{"sub": "plugin:main/audit", PluginUIDClaim: "uid"},
	}
	testCases := []struct {
		desc    string
		token   *jwt.Token
		want    string
		wantErr bool
	}{
		{desc: "password session", token: typedToken(session.KindSession, jwt.MapClaims{"sub": "alice"})},
		{desc: "sso session", token: typedToken(session.KindSSO, jwt.MapClaims{"sub": "alice", session.OIDCIssuerClaim: "https://idp.example.com"})},
		{desc: "delegated token", token: typedToken(session.KindDelegated, delegated), want: PrincipalTypeDelegated},
		{desc: "workload token", token: typedToken(session.KindWorkload, testWorkloadClaims(nil)), want: PrincipalTypePlugin},
		{desc: "delegated claims in a session token", token: typedToken(session.KindSession, delegated), wantErr: true},
		{desc: "workload claims in a delegated token", token: typedToken(session.KindDelegated, testWorkloadClaims(nil)), wantErr: true},
		{desc: "user claims in a workload token", token: typedToken(session.KindWorkload, jwt.MapClaims{"sub": "alice"}), wantErr: true},
		{desc: "untyped delegated claims", token: &jwt.Token{Header: map[string]any{}, Claims: delegated}, wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			got, err := PrincipalTypeOf(tc.token)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrInvalidPrincipal)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDelegatedActor(t *testing.T) {
	t.Parallel()
	actor := func(sub, uid string) jwt.MapClaims {
		return jwt.MapClaims{
			PrincipalTypeClaim: PrincipalTypeDelegated,
			ActClaim:           map[string]any{"sub": sub, PluginUIDClaim: uid},
		}
	}
	testCases := []struct {
		desc   string
		claims jwt.MapClaims
		want   PluginRef
		wantOK bool
	}{
		{desc: "session token", claims: jwt.MapClaims{"sub": "alice"}},
		{desc: "plugin actor", claims: actor("plugin:main/audit", "uid"), want: PluginRef{Cluster: "main", Name: "audit", UID: "uid"}, wantOK: true},
		{desc: "legacy plugin actor", claims: actor("plugin:audit", "uid")},
		{desc: "non-plugin actor", claims: actor("alice", "uid")},
		{desc: "missing UID", claims: actor("plugin:main/audit", "")},
		{desc: "plugin name that is not canonical", claims: actor("plugin:main/Audit", "uid")},
		{desc: "malformed act", claims: jwt.MapClaims{PrincipalTypeClaim: PrincipalTypeDelegated, ActClaim: "plugin:main/audit"}},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			got, ok := DelegatedActor(tc.claims)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

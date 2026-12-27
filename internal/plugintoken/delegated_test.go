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

func parse(t *testing.T, s *Service, raw string) jwt.MapClaims {
	t.Helper()
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return s.signingKey.Public(), nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
	)
	require.NoError(t, err)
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

	raw, err := s.MintDelegated(user, testPluginRef())
	require.NoError(t, err)
	claims := parse(t, s, raw)

	assert.Equal(t, session.SessionManagerClaimsIssuer, claims["iss"])
	aud, err := claims.GetAudience()
	require.NoError(t, err)
	assert.Equal(t, jwt.ClaimStrings{DelegatedAudience}, aud)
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

	raw, err := s.MintDelegated(user, testPluginRef())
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

	raw, err := s.MintDelegated(sessionClaims(jwt.MapClaims{"sub": "admin:login"}), testPluginRef())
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

			raw, err := s.MintDelegated(user, testPluginRef())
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
		claims jwt.MapClaims
		plugin PluginRef
	}{
		{desc: "no subject", claims: sessionClaims(jwt.MapClaims{"sub": ""}), plugin: testPluginRef()},
		{desc: "no parent ID", claims: sessionClaims(jwt.MapClaims{"jti": ""}), plugin: testPluginRef()},
		{desc: "no parent expiry", claims: jwt.MapClaims{"sub": "alice", "jti": "session-jti"}, plugin: testPluginRef()},
		{desc: "no plugin UID", claims: sessionClaims(nil), plugin: PluginRef{Cluster: "main", Name: "sql-explorer"}},
		{desc: "already delegated", claims: sessionClaims(jwt.MapClaims{PrincipalTypeClaim: PrincipalTypeDelegated}), plugin: testPluginRef()},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			_, err := s.MintDelegated(tc.claims, tc.plugin)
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

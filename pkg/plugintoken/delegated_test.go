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
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/pkg/session"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return NewServiceWithKey(key)
}

func parse(t *testing.T, s *Service, raw string) jwt.MapClaims {
	t.Helper()
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return s.signingKey.Public(), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}))
	require.NoError(t, err)
	return claims
}

func TestMintDelegated_Claims(t *testing.T) {
	t.Parallel()
	s := newTestService(t)
	perms := []Permission{{Verb: "read", Resource: "instances"}}
	user := jwt.MapClaims{
		"sub":                "alice@example.com",
		"oidc_issuer":        "https://idp.example.com",
		"email":              "alice@example.com",
		"groups":             []any{"dba", "ops"},
		"jti":                "session-jti",
		"exp":                float64(time.Now().Add(time.Hour).Unix()),
		"refresh_token_hash": "must-not-be-copied",
	}

	raw, err := s.MintDelegated(user, "sql-explorer", perms)
	require.NoError(t, err)
	claims := parse(t, s, raw)

	assert.Equal(t, session.SessionManagerClaimsIssuer, claims["iss"])
	aud, err := claims.GetAudience()
	require.NoError(t, err)
	assert.Equal(t, jwt.ClaimStrings{DelegatedAudience}, aud)
	assert.Equal(t, "alice@example.com", claims["sub"])
	assert.Equal(t, "https://idp.example.com", claims["oidc_issuer"])
	assert.Equal(t, "alice@example.com", claims["email"])
	assert.NotEqual(t, "session-jti", claims["jti"], "a delegated token gets its own ID")
	assert.NotContains(t, claims, "refresh_token_hash")
	assert.NotContains(t, claims, "nbf", "another replica's clock may run behind")

	actor, ok := DelegatedActor(claims)
	assert.True(t, ok)
	assert.Equal(t, "sql-explorer", actor)

	assert.Equal(t, []any{map[string]any{"verb": "read", "resource": "instances"}}, claims[PermissionsClaim])
}

func TestMintDelegated_GroupsAreSealed(t *testing.T) {
	t.Parallel()
	s := newTestService(t)
	user := jwt.MapClaims{"sub": "alice", "groups": []any{"dba-secret-team"}}

	raw, err := s.MintDelegated(user, "sql-explorer", nil)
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

	raw, err := s.MintDelegated(jwt.MapClaims{"sub": "admin:login"}, "sql-explorer", nil)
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
		userExp    time.Duration // zero: the session token never expires
		wantAtMost time.Duration
	}{
		{desc: "capped at the delegated TTL", userExp: time.Hour, wantAtMost: DelegatedTTL},
		{desc: "never outlives the session", userExp: time.Minute, wantAtMost: time.Minute},
		{desc: "non-expiring session", wantAtMost: DelegatedTTL},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			user := jwt.MapClaims{"sub": "alice"}
			if tc.userExp != 0 {
				user["exp"] = float64(time.Now().Add(tc.userExp).Unix())
			}

			raw, err := s.MintDelegated(user, "sql-explorer", nil)
			require.NoError(t, err)
			exp, err := parse(t, s, raw).GetExpirationTime()
			require.NoError(t, err)

			assert.WithinDuration(t, exp.Time, time.Now().Add(tc.wantAtMost), 2*time.Second)
		})
	}
}

func TestMintDelegated_RequiresSubject(t *testing.T) {
	t.Parallel()
	_, err := newTestService(t).MintDelegated(jwt.MapClaims{}, "sql-explorer", nil)
	require.Error(t, err)
}

func TestDelegatedActor(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		desc   string
		claims jwt.MapClaims
		want   string
		wantOK bool
	}{
		{desc: "session token", claims: jwt.MapClaims{"sub": "alice"}},
		{desc: "plugin actor", claims: jwt.MapClaims{"act": map[string]any{"sub": "plugin:audit"}}, want: "audit", wantOK: true},
		{desc: "non-plugin actor", claims: jwt.MapClaims{"act": map[string]any{"sub": "alice"}}},
		{desc: "empty plugin name", claims: jwt.MapClaims{"act": map[string]any{"sub": "plugin:"}}},
		{desc: "malformed act", claims: jwt.MapClaims{"act": "plugin:audit"}},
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

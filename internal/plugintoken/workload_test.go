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
	"maps"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/session"
)

func testBinding() WorkloadBinding {
	return WorkloadBinding{
		Namespace:         "everest-plugins",
		ServiceAccount:    "audit",
		ServiceAccountUID: "sa-uid",
		Pod:               "audit-7d9c",
		PodUID:            "pod-uid",
	}
}

func testAuditRef() PluginRef {
	return PluginRef{Cluster: "main", Name: "audit", UID: "audit-uid"}
}

// testWorkloadClaims returns the claims of a workload token, with extra.
func testWorkloadClaims(extra jwt.MapClaims) jwt.MapClaims {
	claims := jwt.MapClaims{
		"sub":              "plugin:main/audit",
		PrincipalTypeClaim: PrincipalTypePlugin,
		PluginUIDClaim:     "audit-uid",
		WorkloadClaim: map[string]any{
			"namespace":           "everest-plugins",
			"service_account":     "audit",
			"service_account_uid": "sa-uid",
			"pod":                 "audit-7d9c",
			"pod_uid":             "pod-uid",
		},
	}
	maps.Copy(claims, extra)
	return claims
}

func TestMintWorkload_Claims(t *testing.T) {
	t.Parallel()
	s := newTestService(t)

	before := time.Now()
	raw, expires, err := s.MintWorkload(testAuditRef(), testBinding(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	claims := parseKind(t, s, raw, session.KindWorkload)

	assert.Equal(t, session.SessionManagerClaimsIssuer, claims["iss"])
	assert.Equal(t, []any{session.APIAudience}, claims["aud"])
	assert.Equal(t, "plugin:main/audit", claims["sub"])
	assert.Equal(t, PrincipalTypePlugin, claims[PrincipalTypeClaim])
	assert.Equal(t, "audit-uid", claims[PluginUIDClaim])
	assert.Equal(t, map[string]any{
		"namespace":           "everest-plugins",
		"service_account":     "audit",
		"service_account_uid": "sa-uid",
		"pod":                 "audit-7d9c",
		"pod_uid":             "pod-uid",
	},
		claims[WorkloadClaim],
	)
	assert.NotEmpty(t, claims["jti"])
	assert.NotContains(t, claims, "nbf")
	assert.NotContains(t, claims, ActClaim)
	assert.NotContains(t, claims, GroupsClaim)

	exp, err := claims.GetExpirationTime()
	require.NoError(t, err)
	assert.Equal(t, expires.Unix(), exp.Unix())
	assert.WithinDuration(t, exp.Time, before.Add(WorkloadTTL), 2*time.Second, "at most 15 minutes")

	kind, err := PrincipalType(claims)
	require.NoError(t, err)
	assert.Equal(t, PrincipalTypePlugin, kind)
	ref, binding, ok := WorkloadPrincipal(claims)
	require.True(t, ok)
	assert.Equal(t, testAuditRef(), ref)
	assert.Equal(t, testBinding(), binding)
}

func TestMintWorkload_FreshIDs(t *testing.T) {
	t.Parallel()
	s := newTestService(t)

	first, _, err := s.MintWorkload(testAuditRef(), testBinding(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	second, _, err := s.MintWorkload(testAuditRef(), testBinding(), time.Now().Add(time.Hour))
	require.NoError(t, err)

	assert.NotEqual(t, parse(t, s, first)["jti"], parse(t, s, second)["jti"])
}

// A workload token never outlives the projected token it was exchanged for.
func TestMintWorkload_NeverOutlivesTheSourceToken(t *testing.T) {
	t.Parallel()
	s := newTestService(t)

	source := time.Now().Add(2 * time.Minute)
	raw, expires, err := s.MintWorkload(testAuditRef(), testBinding(), source)
	require.NoError(t, err)

	exp, err := parse(t, s, raw).GetExpirationTime()
	require.NoError(t, err)
	assert.False(t, exp.After(source), "exp %s is after the source token's %s", exp, source)
	assert.Equal(t, expires.Unix(), exp.Unix())

	_, _, err = s.MintWorkload(testAuditRef(), testBinding(), time.Now().Add(-time.Second))
	require.ErrorIs(t, err, errExpired)
}

func TestMintWorkload_RejectsInvalidInput(t *testing.T) {
	t.Parallel()
	s := newTestService(t)
	soon := time.Now().Add(time.Hour)

	_, _, err := s.MintWorkload(PluginRef{Cluster: "main", Name: "audit"}, testBinding(), soon)
	require.ErrorIs(t, err, errInvalidPlugin)

	for _, drop := range []func(*WorkloadBinding){
		func(b *WorkloadBinding) { b.Namespace = "" },
		func(b *WorkloadBinding) { b.ServiceAccount = "" },
		func(b *WorkloadBinding) { b.ServiceAccountUID = "" },
		func(b *WorkloadBinding) { b.Pod = "" },
		func(b *WorkloadBinding) { b.PodUID = "" },
	} {
		binding := testBinding()
		drop(&binding)
		_, _, err := s.MintWorkload(testAuditRef(), binding, soon)
		require.ErrorIs(t, err, errInvalidBinding)
	}
}

// After the signing key is rotated, tokens signed with the old key are no
// longer accepted, and the workload exchanges again for one signed with the
// new key.
func TestMintWorkload_SigningKeyRotation(t *testing.T) {
	t.Parallel()
	before := newTestService(t)
	after := newTestService(t)

	old, _, err := before.MintWorkload(testAuditRef(), testBinding(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	_, err = session.ParseAccessToken(old, func(*jwt.Token) (any, error) { return after.signingKey.Public(), nil })
	require.Error(t, err, "a token signed with the rotated-out key is rejected")

	fresh, _, err := after.MintWorkload(testAuditRef(), testBinding(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	_, err = session.ParseAccessToken(fresh, func(*jwt.Token) (any, error) { return after.signingKey.Public(), nil })
	require.NoError(t, err)
}

func TestWorkloadPrincipal(t *testing.T) {
	t.Parallel()

	without := func(field string) jwt.MapClaims {
		claims := testWorkloadClaims(nil)
		workload := maps.Clone(claims[WorkloadClaim].(map[string]any)) //nolint:forcetypeassert // set above
		delete(workload, field)
		claims[WorkloadClaim] = workload
		return claims
	}
	testCases := []struct {
		desc   string
		claims jwt.MapClaims
		wantOK bool
	}{
		{desc: "workload token", claims: testWorkloadClaims(nil), wantOK: true},
		{desc: "user token", claims: jwt.MapClaims{"sub": "alice"}},
		{desc: "delegated type", claims: testWorkloadClaims(jwt.MapClaims{PrincipalTypeClaim: PrincipalTypeDelegated})},
		{desc: "legacy subject", claims: testWorkloadClaims(jwt.MapClaims{"sub": "plugin:audit"})},
		{desc: "user subject", claims: testWorkloadClaims(jwt.MapClaims{"sub": "alice"})},
		{desc: "no plugin UID", claims: testWorkloadClaims(jwt.MapClaims{PluginUIDClaim: ""})},
		{desc: "no workload", claims: testWorkloadClaims(jwt.MapClaims{WorkloadClaim: nil})},
		{desc: "malformed workload", claims: testWorkloadClaims(jwt.MapClaims{WorkloadClaim: "audit"})},
		{desc: "no namespace", claims: without("namespace")},
		{desc: "no ServiceAccount", claims: without("service_account")},
		{desc: "no ServiceAccount UID", claims: without("service_account_uid")},
		{desc: "no pod", claims: without("pod")},
		{desc: "no pod UID", claims: without("pod_uid")},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			_, _, ok := WorkloadPrincipal(tc.claims)
			assert.Equal(t, tc.wantOK, ok)
		})
	}
}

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

package session

import (
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// typedToken returns an unsigned token of kind with claims, as the JWT
// middleware stores a verified one.
func typedToken(kind TokenKind, claims jwt.MapClaims) *jwt.Token {
	return &jwt.Token{Header: map[string]any{"alg": "RS256", "typ": string(kind)}, Claims: claims}
}

// kindClaims returns valid claims of a token of kind.
func kindClaims(kind TokenKind) jwt.MapClaims {
	now := time.Now()
	claims := jwt.MapClaims{
		"iss": SessionManagerClaimsIssuer,
		"aud": []string{APIAudience},
		"sub": "alice:login",
		"jti": "jti",
		"iat": now.Unix(),
		"exp": now.Add(time.Minute).Unix(),
	}
	switch kind {
	case KindSession:
	case KindSSO:
		claims["sub"] = "oidc-subject"
		claims[OIDCIssuerClaim] = "https://idp.example.com"
	case KindDelegated:
		claims[PrincipalTypeClaim] = PrincipalTypeDelegated
	case KindWorkload:
		claims["sub"] = "plugin:main/audit"
		claims[PrincipalTypeClaim] = PrincipalTypePlugin
	}
	return claims
}

func TestParse_EachKindAcceptsOnlyItsOwn(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	keyFunc := (&Manager{signingKey: key}).KeyFunc()

	for _, verifier := range APIKinds() {
		for _, kind := range APIKinds() {
			t.Run(string(verifier)+" given "+string(kind), func(t *testing.T) {
				t.Parallel()
				raw, err := Sign(key, kind, kindClaims(kind))
				require.NoError(t, err)

				token, err := Parse(raw, keyFunc, verifier)
				if kind != verifier {
					require.ErrorIs(t, err, ErrUnexpectedKind)
					return
				}
				require.NoError(t, err)
				got, err := KindOf(token)
				require.NoError(t, err)
				assert.Equal(t, kind, got)
			})
		}
	}
}

func TestParse_Rejects(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	keyFunc := (&Manager{signingKey: key}).KeyFunc()

	signWithTyp := func(t *testing.T, typ any, claims jwt.MapClaims) string {
		t.Helper()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		if typ == nil {
			delete(token.Header, "typ")
		} else {
			token.Header["typ"] = typ
		}
		raw, err := token.SignedString(key)
		require.NoError(t, err)
		return raw
	}
	with := func(kind TokenKind, mutate func(jwt.MapClaims)) jwt.MapClaims {
		claims := kindClaims(kind)
		mutate(claims)
		return claims
	}

	tests := []struct {
		name    string
		raw     func(t *testing.T, kind TokenKind) string
		wantErr error
	}{
		{
			name: "wrong issuer",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, string(kind), with(kind, func(c jwt.MapClaims) { c["iss"] = "everest" }))
			},
			wantErr: jwt.ErrTokenInvalidIssuer,
		},
		{
			name: "missing issuer",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, string(kind), with(kind, func(c jwt.MapClaims) { delete(c, "iss") }))
			},
			wantErr: jwt.ErrTokenRequiredClaimMissing,
		},
		{
			name: "missing audience",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, string(kind), with(kind, func(c jwt.MapClaims) { delete(c, "aud") }))
			},
			wantErr: jwt.ErrTokenRequiredClaimMissing,
		},
		{
			name: "wrong audience",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, string(kind), with(kind, func(c jwt.MapClaims) { c["aud"] = []string{"sql-explorer"} }))
			},
			wantErr: jwt.ErrTokenInvalidAudience,
		},
		{
			name: "missing typ",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, nil, kindClaims(kind))
			},
			wantErr: ErrUnexpectedKind,
		},
		{
			name: "generic JWT typ",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, "JWT", kindClaims(kind))
			},
			wantErr: ErrUnexpectedKind,
		},
		{
			name: "typ in another case",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, "OPENEVEREST"+string(kind)[len("openeverest"):], kindClaims(kind))
			},
			wantErr: ErrUnexpectedKind,
		},
		{
			name: "missing expiry",
			raw: func(t *testing.T, kind TokenKind) string {
				t.Helper()
				return signWithTyp(t, string(kind), with(kind, func(c jwt.MapClaims) { delete(c, "exp") }))
			},
			wantErr: jwt.ErrTokenRequiredClaimMissing,
		},
	}
	for _, tt := range tests {
		for _, kind := range APIKinds() {
			t.Run(tt.name+" "+string(kind), func(t *testing.T) {
				t.Parallel()
				_, err := Parse(tt.raw(t, kind), keyFunc, kind)
				require.ErrorIs(t, err, tt.wantErr)
				_, err = ParseAccessToken(tt.raw(t, kind), keyFunc)
				require.ErrorIs(t, err, tt.wantErr)
			})
		}
	}
}

func TestParse_ClaimsMustMatchKind(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	keyFunc := (&Manager{signingKey: key}).KeyFunc()

	// A token whose claims are those of another kind is refused, even signed:
	// its kind decides how it is treated, and must agree with them.
	for _, kind := range APIKinds() {
		for _, claimsOf := range APIKinds() {
			if claimsOf == kind || (kind == KindDelegated && claimsOf == KindSSO) {
				continue
			}
			t.Run(string(kind)+" with the claims of "+string(claimsOf), func(t *testing.T) {
				t.Parallel()
				claims := kindClaims(claimsOf)
				if kind == KindDelegated {
					// Only the principal type tells a delegated token apart.
					delete(claims, PrincipalTypeClaim)
				}
				raw, err := Sign(key, kind, claims)
				require.NoError(t, err)
				_, err = Parse(raw, keyFunc, kind)
				require.ErrorIs(t, err, ErrKindClaimsMismatch)
			})
		}
	}

	t.Run("sso session without its oidc issuer", func(t *testing.T) {
		t.Parallel()
		claims := kindClaims(KindSSO)
		claims[OIDCIssuerClaim] = ""
		raw, err := Sign(key, KindSSO, claims)
		require.NoError(t, err)
		_, err = Parse(raw, keyFunc, KindSSO)
		require.ErrorIs(t, err, ErrKindClaimsMismatch)
	})
}

func TestManagerSignsEachKindForTheAPI(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	mgr := &Manager{signingKey: key}

	session, err := mgr.Create("alice:login", 60, "id")
	require.NoError(t, err)
	sso, err := mgr.CreateSSO("oidc-subject", 60, "id", "https://idp.example.com", SSOIdentity{})
	require.NoError(t, err)

	for raw, kind := range map[string]TokenKind{session: KindSession, sso: KindSSO} {
		token, err := Parse(raw, mgr.KeyFunc(), kind)
		require.NoError(t, err)
		assert.Equal(t, string(kind), token.Header["typ"])
		iss, err := token.Claims.GetIssuer()
		require.NoError(t, err)
		assert.Equal(t, "openeverest", iss)
		aud, err := token.Claims.GetAudience()
		require.NoError(t, err)
		assert.Equal(t, jwt.ClaimStrings{"openeverest-api"}, aud)
	}

	t.Run("BlockRaw parses only user sessions", func(t *testing.T) {
		t.Parallel()
		raw, err := Sign(key, KindDelegated, kindClaims(KindDelegated))
		require.NoError(t, err)
		require.ErrorIs(t, mgr.BlockRaw(t.Context(), raw), ErrUnexpectedKind)
	})
}

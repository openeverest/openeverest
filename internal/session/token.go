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
	"crypto/rsa"
	"errors"
	"fmt"
	"slices"

	"github.com/golang-jwt/jwt/v5"
)

// APIAudience is the "aud" of every token the server signs: each kind is a
// credential for the OpenEverest API.
const APIAudience = "openeverest-api"

// TokenKind is the kind of a JWT the server signs. It is carried in the
// token's "typ" header (RFC 8725 §3.11), so that a token of one kind cannot
// stand in for another wherever their claims overlap. Code that needs to
// know what a token is decides it by its kind, never by its claims.
type TokenKind string

const (
	// KindSession is a password session of an OpenEverest account.
	KindSession TokenKind = "openeverest-session+jwt"
	// KindSSO is a session of a user who signed in with the OIDC provider.
	KindSSO TokenKind = "openeverest-sso+jwt"
	// KindDelegated is a delegated user token: a plugin acting for a user.
	KindDelegated TokenKind = "openeverest-delegated+jwt"
	// KindWorkload is a plugin workload token: a plugin acting for itself.
	KindWorkload TokenKind = "openeverest-workload+jwt"

	// typHeader is the JOSE header that carries the token kind.
	typHeader = "typ"
)

// APIKinds returns the kinds of token the API accepts as a bearer
// credential: every kind the server signs.
func APIKinds() []TokenKind {
	return []TokenKind{KindSession, KindSSO, KindDelegated, KindWorkload}
}

// UserSessionKinds returns the kinds of token that are a user's own
// session, rather than a plugin's.
func UserSessionKinds() []TokenKind {
	return []TokenKind{KindSession, KindSSO}
}

var (
	// ErrUnexpectedKind is returned for a token whose "typ" header is
	// missing, unknown, or not a kind the verifier accepts.
	ErrUnexpectedKind = errors.New("unexpected token type")
	// ErrKindClaimsMismatch is returned for a token whose claims are not
	// those of its kind.
	ErrKindClaimsMismatch = errors.New("token claims do not match its type")
)

// Sign signs claims with key as a token of kind, with RS256. The claims must
// carry the issuer SessionManagerClaimsIssuer and the audience APIAudience,
// which Parse requires.
func Sign(key *rsa.PrivateKey, kind TokenKind, claims jwt.Claims) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header[typHeader] = string(kind)
	return token.SignedString(key)
}

// Parse parses rawToken and checks its signature with the key keyFunc
// returns. It accepts only a token whose "typ" header names one of kinds,
// signed with RS256, the only method the server signs with, issued by
// SessionManagerClaimsIssuer for APIAudience, and carrying an expiry (RFC
// 9068 §2.2): a token that never expires could only be revoked by keeping it
// on the blocklist forever. The token's claims must also be those of its
// kind.
func Parse(rawToken string, keyFunc jwt.Keyfunc, kinds ...TokenKind) (*jwt.Token, error) {
	token, err := jwt.ParseWithClaims(
		rawToken,
		jwt.MapClaims{},
		func(token *jwt.Token) (any, error) {
			kind, err := KindOf(token)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(kinds, kind) {
				return nil, fmt.Errorf("%w: %q", ErrUnexpectedKind, kind)
			}
			return keyFunc(token)
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(SessionManagerClaimsIssuer),
		jwt.WithAudience(APIAudience),
	)
	if err != nil {
		return token, err
	}
	kind, err := KindOf(token)
	if err != nil {
		return token, err
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !claimsMatchKind(kind, claims) {
		return token, fmt.Errorf("%w: %q", ErrKindClaimsMismatch, kind)
	}
	return token, nil
}

// ParseAccessToken parses rawToken as an API bearer credential: a token of
// any kind of APIKinds. See Parse.
func ParseAccessToken(rawToken string, keyFunc jwt.Keyfunc) (*jwt.Token, error) {
	return Parse(rawToken, keyFunc, APIKinds()...)
}

// KindOf returns the kind of token from its "typ" header. Only a token Parse
// verified may be trusted to be of the kind it names.
func KindOf(token *jwt.Token) (TokenKind, error) {
	if token == nil {
		return "", fmt.Errorf("%w: no token", ErrUnexpectedKind)
	}
	typ, _ := token.Header[typHeader].(string)
	kind := TokenKind(typ)
	if !slices.Contains(APIKinds(), kind) {
		return "", fmt.Errorf("%w: %q", ErrUnexpectedKind, typ)
	}
	return kind, nil
}

// claimsMatchKind reports whether claims are those of a token of kind: only
// plugin tokens name a principal type, which must be theirs, and only SSO
// sessions, and the delegated tokens minted from them, name an OIDC issuer.
func claimsMatchKind(kind TokenKind, claims jwt.MapClaims) bool {
	principalType, hasPrincipalType := claims[PrincipalTypeClaim]
	oidcIssuer, hasOIDCIssuer := claims[OIDCIssuerClaim]
	switch kind {
	case KindSession:
		return !hasPrincipalType && !hasOIDCIssuer
	case KindSSO:
		issuer, ok := oidcIssuer.(string)
		return !hasPrincipalType && ok && issuer != ""
	case KindDelegated:
		return principalType == PrincipalTypeDelegated
	case KindWorkload:
		return principalType == PrincipalTypePlugin && !hasOIDCIssuer
	}
	return false
}

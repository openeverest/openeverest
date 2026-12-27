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
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/openeverest/openeverest/v2/internal/session"
)

// A delegated user token lets a plugin backend call the OpenEverest API on
// behalf of the user whose request the plugin proxy forwarded (spec 005
// §4.12). It follows the delegation semantics of RFC 8693: the plugin keeps
// its own identity in the "act" claim and acts for the user named in "sub".
// The API reads the Plugin's current delegated declaration on every request.
const (
	// DelegatedTTL bounds a delegated user token's lifetime. It is never
	// refreshed, so it also bounds how long a token outlives a logout.
	DelegatedTTL = 5 * time.Minute

	// ActClaim names the actor (RFC 8693 §4.1).
	ActClaim = "act"
	// PluginUIDClaim binds an actor to one Plugin object.
	PluginUIDClaim = "plugin_uid"
	// ParentJTIClaim and ParentExpClaim identify the parent session token,
	// so revoking that session also revokes delegated tokens minted from it.
	ParentJTIClaim = session.ParentJTIClaim
	ParentExpClaim = session.ParentExpClaim

	// SealedGroupsClaim carries the user's groups encrypted, so that the
	// plugin holding the token cannot read them (spec 013 §4.8).
	SealedGroupsClaim = "sealed_groups"

	// GroupsClaim is the plain groups claim of a session token.
	GroupsClaim = "groups"
)

// userClaimsCopied are the session-token claims a delegated token keeps, so
// that the API identifies the user exactly as it would from their session:
// the subject, and the claims that mark an SSO session and name the user.
//
//nolint:gochecknoglobals // immutable lookup table
var userClaimsCopied = []string{"sub", "oidc_issuer", "email", "name", "preferred_username"}

var (
	errNoSubject     = errors.New("user token has no subject")
	errNoParent      = errors.New("user token has no ID or expiry")
	errInvalidPlugin = errors.New("invalid plugin reference")
	// ErrInvalidPrincipal is returned for a token whose principal claims are
	// malformed, unsupported, or mixed.
	ErrInvalidPrincipal = errors.New("invalid principal")
)

// NewServiceWithKey creates a token service that signs with the given key.
func NewServiceWithKey(key *rsa.PrivateKey) *Service {
	return &Service{signingKey: key}
}

// MintDelegated mints a delegated user token for the user identified by
// userToken, their verified session token, for plugin. It is issued for the
// OpenEverest API (session.APIAudience), not for the plugin that carries it.
func (s *Service) MintDelegated(userToken *jwt.Token, plugin PluginRef) (string, error) {
	userClaims, err := userSessionClaims(userToken)
	if err != nil {
		return "", err
	}
	if sub, _ := userClaims.GetSubject(); sub == "" {
		return "", errNoSubject
	}
	if !plugin.valid() {
		return "", errInvalidPlugin
	}
	parentJTI, _ := userClaims["jti"].(string)
	parentExp, err := userClaims.GetExpirationTime()
	if parentJTI == "" || err != nil || parentExp == nil {
		return "", errNoParent
	}

	now := time.Now().UTC()
	expires := now.Add(DelegatedTTL)
	if parentExp.Before(expires) {
		expires = parentExp.Time
	}

	// No "nbf": the token is used within milliseconds, possibly on another
	// replica, and the API verifies it with no clock-skew leeway.
	claims := jwt.MapClaims{
		"iss":              session.SessionManagerClaimsIssuer,
		"aud":              []string{session.APIAudience},
		"jti":              uuid.NewString(),
		"iat":              jwt.NewNumericDate(now),
		"exp":              jwt.NewNumericDate(expires),
		PrincipalTypeClaim: PrincipalTypeDelegated,
		ActClaim: map[string]any{
			"sub":          plugin.Subject(),
			PluginUIDClaim: plugin.UID,
		},
		ParentJTIClaim: parentJTI,
		ParentExpClaim: parentExp.Unix(),
	}
	for _, name := range userClaimsCopied {
		if v, ok := userClaims[name]; ok {
			claims[name] = v
		}
	}
	if groups := stringSlice(userClaims[GroupsClaim]); len(groups) > 0 {
		sealed, err := s.seal(groups)
		if err != nil {
			return "", fmt.Errorf("seal groups: %w", err)
		}
		claims[SealedGroupsClaim] = sealed
	}

	return session.Sign(s.signingKey, session.KindDelegated, claims)
}

// userSessionClaims returns the claims of token, which must be a user's
// own session: a delegated or workload token is never delegated further.
func userSessionClaims(token *jwt.Token) (jwt.MapClaims, error) {
	if kind, err := session.KindOf(token); err != nil || !slices.Contains(session.UserSessionKinds(), kind) {
		return nil, ErrInvalidPrincipal
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, ErrInvalidPrincipal
	}
	if kind, err := PrincipalType(claims); err != nil || kind != "" {
		return nil, ErrInvalidPrincipal
	}
	return claims, nil
}

// UnsealGroups returns the groups a delegated token carries sealed, or nil
// when it carries none.
func (s *Service) UnsealGroups(claims jwt.MapClaims) ([]string, error) {
	sealed, ok := claims[SealedGroupsClaim].(string)
	if !ok || sealed == "" {
		return nil, nil
	}
	aead, err := s.groupsAEAD()
	if err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < aead.NonceSize() {
		return nil, errors.New("malformed sealed groups")
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return nil, fmt.Errorf("open sealed groups: %w", err)
	}
	var groups []string
	if err := json.Unmarshal(plain, &groups); err != nil {
		return nil, fmt.Errorf("decode sealed groups: %w", err)
	}
	return groups, nil
}

// PrincipalTypeOf returns the non-user principal type of a verified token,
// or "" for a user's session. The type follows from the token's kind, its
// "typ" header; the token's claims must be those of that type (see
// PrincipalType).
func PrincipalTypeOf(token *jwt.Token) (string, error) {
	kind, err := session.KindOf(token)
	if err != nil {
		return "", ErrInvalidPrincipal
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return "", ErrInvalidPrincipal
	}
	var want string
	switch kind {
	case session.KindSession, session.KindSSO:
		want = ""
	case session.KindDelegated:
		want = PrincipalTypeDelegated
	case session.KindWorkload:
		want = PrincipalTypePlugin
	}
	got, err := PrincipalType(claims)
	if err != nil || got != want {
		return "", ErrInvalidPrincipal
	}
	return want, nil
}

// PrincipalType checks the principal claims and returns the non-user
// principal type they name, or "" for a user token. A user token may not
// carry delegated or plugin-only claims. It validates claims only: what a
// token is follows from its kind, see PrincipalTypeOf.
func PrincipalType(claims jwt.MapClaims) (string, error) {
	raw, ok := claims[PrincipalTypeClaim]
	if !ok {
		if hasAnyClaim(claims, ActClaim, SealedGroupsClaim, ParentJTIClaim, ParentExpClaim, PluginUIDClaim, WorkloadClaim, "permissions") {
			return "", ErrInvalidPrincipal
		}
		return "", nil
	}
	kind, ok := raw.(string)
	if !ok {
		return "", ErrInvalidPrincipal
	}
	switch kind {
	case PrincipalTypeDelegated:
		if _, ok := DelegatedActor(claims); !ok || hasAnyClaim(claims, PluginUIDClaim, WorkloadClaim) {
			return "", ErrInvalidPrincipal
		}
		return kind, nil
	case PrincipalTypePlugin:
		// A workload token is the plugin's own: it carries no user, so
		// none of a user's or a delegation's claims.
		if _, _, ok := WorkloadPrincipal(claims); !ok ||
			hasAnyClaim(claims, ActClaim, SealedGroupsClaim, ParentJTIClaim, ParentExpClaim, GroupsClaim, session.OIDCIssuerClaim, "permissions") {
			return "", ErrInvalidPrincipal
		}
		return kind, nil
	default:
		return "", ErrInvalidPrincipal
	}
}

func hasAnyClaim(claims jwt.MapClaims, names ...string) bool {
	for _, name := range names {
		if _, ok := claims[name]; ok {
			return true
		}
	}
	return false
}

// DelegatedActor returns the Plugin a delegated user token was issued to.
func DelegatedActor(claims jwt.MapClaims) (PluginRef, bool) {
	if claims[PrincipalTypeClaim] != PrincipalTypeDelegated {
		return PluginRef{}, false
	}
	act, ok := claims[ActClaim].(map[string]any)
	if !ok {
		return PluginRef{}, false
	}
	sub, _ := act["sub"].(string)
	uid, _ := act[PluginUIDClaim].(string)
	cluster, name, ok := ParsePluginSubject(sub)
	ref := PluginRef{Cluster: cluster, Name: name, UID: uid}
	if !ok || !ref.valid() {
		return PluginRef{}, false
	}
	return ref, true
}

func (s *Service) seal(groups []string) (string, error) {
	aead, err := s.groupsAEAD()
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(groups)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, nil)), nil
}

// groupsAEAD returns the cipher that seals groups, derived once per Service.
func (s *Service) groupsAEAD() (cipher.AEAD, error) {
	s.aeadOnce.Do(func() { s.aead, s.aeadErr = deriveGroupsAEAD(s.signingKey) })
	return s.aead, s.aeadErr
}

// deriveGroupsAEAD derives the groups-sealing key from the signing key, so
// every API server replica that can verify a token can also unseal it, and
// no extra secret has to be distributed.
func deriveGroupsAEAD(signingKey *rsa.PrivateKey) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, x509.MarshalPKCS1PrivateKey(signingKey), nil, "openeverest delegated-token groups", 32)
	if err != nil {
		return nil, fmt.Errorf("derive groups key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func stringSlice(v any) []string {
	switch val := v.(type) {
	case []string:
		return val
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

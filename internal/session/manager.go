// everest
// Copyright (C) 2023 Percona LLC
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

// Package session provides a session manager for creating and verifying JWT tokens.
package session

import (
	"context"
	"crypto/hkdf"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	echomiddleware "github.com/labstack/echo/v4/middleware"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/fields"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/common"
)

const (
	// SessionManagerClaimsIssuer fills the "iss" field of the token.
	SessionManagerClaimsIssuer = "everest"
	// OIDCIssuerClaim marks an Everest-signed token as an SSO session. Its subject is the raw
	// OIDC subject rather than the "<user>:<capability>" form of built-in accounts.
	OIDCIssuerClaim = "oidc_issuer"
	// PrincipalTypeClaim names the signed claim that identifies non-user principals.
	PrincipalTypeClaim = "principal_type"
	// PrincipalTypeDelegated is a plugin acting for a user.
	PrincipalTypeDelegated = "delegated"
	// PrincipalTypePlugin is an autonomous plugin workload. Its subject is
	// the plugin's, not an account's.
	PrincipalTypePlugin = "plugin"
	// ParentJTIClaim identifies the session a delegated token was minted from.
	ParentJTIClaim = "parent_jti"
	// ParentExpClaim is the expiry of that parent session.
	ParentExpClaim = "parent_exp"

	// metadataNameField is the field selector key for filtering objects by name.
	metadataNameField = "metadata.name"
)

var (
	errExtractSub       = errors.New("could not extract sub")
	errExtractIss       = errors.New("could not extract iss")
	errExtractIssueTime = errors.New("could not extract issue time")
)

// Manager provides functionality for creating and managing JWT tokens.
type Manager struct {
	Blocklist

	accountManager accounts.Interface
	signingKey     *rsa.PrivateKey
	l              *zap.SugaredLogger
	namespace      string
}

// Option is a function that modifies a SessionManager.
type Option func(*Manager)

// IsBlocked checks if the given token is blocked. In addition to the blocklist check,
// tokens of built-in users are considered blocked if the account no longer exists or
// if the token was issued before the account's password was last updated.
func (mgr *Manager) IsBlocked(ctx context.Context, token *jwt.Token) (bool, error) {
	username, isBuiltInUser, err := extractUsername(token)
	if err != nil {
		return false, fmt.Errorf("failed to extract username: %w", err)
	}

	// for the built-in users check if the account exists. A plugin
	// workload token names a plugin, never an account: the API checks its
	// Plugin on every request instead.
	if isBuiltInUser && !isPluginWorkload(token) {
		blocked, err := mgr.isBuiltInUserBlocked(ctx, username, token)
		if err != nil {
			return false, err
		}
		if blocked {
			return true, nil
		}
	}
	blocked, err := mgr.Blocklist.IsBlocked(ctx, token)
	if err != nil || blocked {
		return blocked, err
	}
	return mgr.isParentSessionBlocked(ctx, token)
}

// New creates a new session manager with the given options.
func New(ctx context.Context, l *zap.SugaredLogger, namespace string, options ...Option) (*Manager, error) {
	m := &Manager{namespace: namespace}
	for _, opt := range options {
		opt(m)
	}

	if m.signingKey == nil {
		privKey, err := getPrivateKey()
		if err != nil {
			return nil, errors.Join(err, errors.New("failed to get private key"))
		}
		m.signingKey = privKey
	}
	m.l = l

	if m.Blocklist == nil {
		blockList, err := NewBlocklist(ctx, l, m.namespace)
		if err != nil {
			return nil, errors.Join(err, errors.New("failed to configure tokens blocklist"))
		}
		m.Blocklist = blockList
	}
	return m, nil
}

// WithBlocklist sets the blocklist of revoked tokens, instead of the one
// New reads from the cluster.
func WithBlocklist(b Blocklist) Option {
	return func(m *Manager) {
		m.Blocklist = b
	}
}

// WithAccountManager sets the account manager to use for verifying user credentials.
func WithAccountManager(i accounts.Interface) Option {
	return func(m *Manager) {
		m.accountManager = i
	}
}

// WithSigningKey sets the private key used to sign and verify session tokens.
func WithSigningKey(key *rsa.PrivateKey) Option {
	return func(m *Manager) {
		m.signingKey = key
	}
}

// errNoExpiry is returned when a token would be minted without an expiry.
var errNoExpiry = errors.New("access tokens must expire: secondsBeforeExpiry must be positive")

// Create creates a new token for a given subject (user) and returns it as a string.
// The token expires after secondsBeforeExpiry, which must be positive.
// The id parameter holds an optional unique JWT token identifier and stored as a standard claim "jti" in the JWT token.
func (mgr *Manager) Create(subject string, secondsBeforeExpiry int64, id string) (string, error) {
	if secondsBeforeExpiry <= 0 {
		return "", errNoExpiry
	}
	now := time.Now().UTC()
	claims := jwt.RegisteredClaims{
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Duration(secondsBeforeExpiry) * time.Second)),
		IssuedAt:  jwt.NewNumericDate(now),
		Issuer:    SessionManagerClaimsIssuer,
		NotBefore: jwt.NewNumericDate(now),
		Subject:   subject,
		ID:        id,
	}

	return mgr.signClaims(claims)
}

// SSOIdentity holds the human-readable identity claims mirrored from the OIDC provider
// into the Everest token, so that the UI can show a display name instead of the raw subject.
type SSOIdentity struct {
	Email             string
	Name              string
	PreferredUsername string
	// Groups is read by rbac.GetUser from the token's "groups" claim for group-based policies.
	Groups []string
}

// SSOClaims extends the standard registered claims with the original OIDC issuer.
// extractUsername() uses the oidc_issuer claim to distinguish SSO sessions from built-in ones.
//
//nolint:tagliatelle // oidc_issuer/email/preferred_username are OIDC/JWT claim names, not Go-style identifiers.
type SSOClaims struct {
	jwt.RegisteredClaims

	OIDCIssuer        string   `json:"oidc_issuer"`
	Email             string   `json:"email,omitempty"`
	Name              string   `json:"name,omitempty"`
	PreferredUsername string   `json:"preferred_username,omitempty"`
	Groups            []string `json:"groups,omitempty"`
}

// CreateSSO creates a new Everest-signed token for an SSO user whose identity was
// validated against the OIDC provider. The oidcIssuer is stored as a custom claim so that
// extractUsername() treats the resulting session as an external (non-built-in) user.
// The token expires after secondsBeforeExpiry, which must be positive.
func (mgr *Manager) CreateSSO(subject string, secondsBeforeExpiry int64, id, oidcIssuer string, identity SSOIdentity) (string, error) {
	if secondsBeforeExpiry <= 0 {
		return "", errNoExpiry
	}
	now := time.Now().UTC()
	claims := SSOClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Duration(secondsBeforeExpiry) * time.Second)),
			IssuedAt:  jwt.NewNumericDate(now),
			Issuer:    SessionManagerClaimsIssuer,
			NotBefore: jwt.NewNumericDate(now),
			Subject:   subject,
			ID:        id,
		},
		OIDCIssuer:        oidcIssuer,
		Email:             identity.Email,
		Name:              identity.Name,
		PreferredUsername: identity.PreferredUsername,
		Groups:            identity.Groups,
	}

	return mgr.signClaims(claims)
}

// Authenticate verifies the given username and password. Every attempt
// costs one password verification, whoever the user is, before anything
// about the account is told: an unknown user and a wrong password give the
// same error, and a disabled account or one without the login capability
// is reported only after a correct password.
func (mgr *Manager) Authenticate(ctx context.Context, username string, password string) error {
	if password == "" {
		return fmt.Errorf("blank passwords are not allowed")
	}

	if err := mgr.accountManager.Verify(ctx, username, password); err != nil {
		return err
	}

	_, err := mgr.CanLogin(ctx, username)
	return err
}

// CanLogin checks that the given account exists, is enabled and holds the login
// capability, and returns the account.
func (mgr *Manager) CanLogin(ctx context.Context, username string) (*accounts.Account, error) {
	account, err := mgr.accountManager.Get(ctx, username)
	if err != nil {
		return nil, err
	}

	if !account.Enabled {
		return nil, accounts.ErrAccountDisabled
	}

	if !account.HasCapability(accounts.AccountCapabilityLogin) {
		return nil, errors.Join(accounts.ErrInsufficientCapabilities, errors.New("user does not have capability to login"))
	}
	return account, nil
}

func getPrivateKey() (*rsa.PrivateKey, error) {
	pemString, err := os.ReadFile(common.EverestJWTPrivateKeyFile)
	if err != nil {
		return nil, errors.Join(err, errors.New("failed to read JWT private key"))
	}
	key, err := ParsePrivateKeyPEM(pemString)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", common.EverestJWTPrivateKeyFile, err)
	}
	return key, nil
}

// ParsePrivateKeyPEM decodes a PEM-encoded PKCS1 RSA private key.
//
// pem.Decode returns a nil block (without an error) when the input does not
// contain a valid PEM block, so that case must be checked explicitly before
// the block is dereferenced.
func ParsePrivateKeyPEM(pemString []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemString)
	if block == nil {
		return nil, errors.New("failed to decode JWT private key: no PEM data found")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.Join(err, errors.New("failed to parse JWT private key"))
	}
	return key, nil
}

// derivedKeyLength is the length of a key DeriveKey derives: 256 bits.
const derivedKeyLength = 32

// DeriveKey derives a 32-byte key for info from the signing key, with
// HKDF-SHA256 over the key's PKCS #8 DER encoding, without a salt. The
// same signing key and info always derive the same key, so replicas that
// share the signing key derive the same keys; different infos derive
// independent keys, and none reveals the signing key.
//
// The signing key is read once, when the Manager is created, so a key
// derived from it changes only when the server restarts with a rotated
// signing key.
func (mgr *Manager) DeriveKey(info string) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(mgr.signingKey)
	if err != nil {
		return nil, fmt.Errorf("failed to encode the signing key: %w", err)
	}
	key, err := hkdf.Key(sha256.New, der, nil, info, derivedKeyLength)
	if err != nil {
		return nil, fmt.Errorf("failed to derive a key: %w", err)
	}
	return key, nil
}

// KeyFunc retruns a function for getting the public RSA keys used
// for verifying the JWT tokens signed by everest.
func (mgr *Manager) KeyFunc() jwt.Keyfunc {
	return func(_ *jwt.Token) (any, error) {
		return mgr.signingKey.Public(), nil
	}
}

// ParseAccessToken parses rawToken and checks its signature with the key keyFunc
// returns. The token must be signed with RS256, the only method Everest signs
// with, and must carry an expiry (RFC 9068 §2.2): a token that never expires
// could only be revoked by keeping it on the blocklist forever.
func ParseAccessToken(rawToken string, keyFunc jwt.Keyfunc) (*jwt.Token, error) {
	return jwt.ParseWithClaims(
		rawToken,
		jwt.MapClaims{},
		keyFunc,
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithExpirationRequired(),
	)
}

// BlockRaw parses rawToken and adds it to the blocklist.
// It is equivalent to calling Block with the already-parsed token returned by
// the JWT middleware, but can be used when the middleware has not run (e.g. on
// unauthenticated endpoints that still want to opportunistically blocklist a
// presented access JWT).
func (mgr *Manager) BlockRaw(ctx context.Context, rawToken string) error {
	token, err := ParseAccessToken(rawToken, mgr.KeyFunc())
	if err != nil {
		return fmt.Errorf("parse token: %w", err)
	}
	return mgr.Block(ctx, token)
}

// BlocklistMiddleWare returns an echo middleware that rejects requests carrying
// a blocked JWT token. The provided skipperFunc builds a skipper that decides
// which requests bypass the check.
func (mgr *Manager) BlocklistMiddleWare(skipperFunc func() (echomiddleware.Skipper, error)) (echo.MiddlewareFunc, error) {
	skipper, err := skipperFunc()
	if err != nil {
		return nil, err
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if skipper(c) {
				return next(c)
			}
			ctx := c.Request().Context()
			token, tErr := common.ExtractToken(ctx)
			if tErr != nil {
				return tErr
			}
			if isBlocked, err := mgr.IsBlocked(ctx, token); err != nil {
				mgr.l.Error(err)
				return c.JSON(http.StatusInternalServerError, errorBody{Message: "Internal error"})
			} else if isBlocked {
				return c.JSON(http.StatusUnauthorized, errorBody{Message: "Invalid token"})
			}
			return next(c)
		}
	}, nil
}

// errorBody is the body of an error response, the shape of the API's Error
// schema.
type errorBody struct {
	Message string `json:"message"`
}

// isPluginWorkload reports whether token is a plugin workload token.
func isPluginWorkload(token *jwt.Token) bool {
	claims, ok := token.Claims.(jwt.MapClaims)
	return ok && claims[PrincipalTypeClaim] == PrincipalTypePlugin
}

// isParentSessionBlocked reports whether a delegated token's parent session
// is blocked. A delegated token without a parent is treated as blocked.
func (mgr *Manager) isParentSessionBlocked(ctx context.Context, token *jwt.Token) (bool, error) {
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || claims[PrincipalTypeClaim] != PrincipalTypeDelegated {
		return false, nil
	}
	parentJTI, _ := claims[ParentJTIClaim].(string)
	parentExp, ok := claims[ParentExpClaim].(float64)
	if parentJTI == "" || !ok {
		return true, nil
	}
	return mgr.Blocklist.IsBlocked(ctx, &jwt.Token{Claims: jwt.MapClaims{"jti": parentJTI, "exp": parentExp}})
}

// isBuiltInUserBlocked checks if the token of a built-in user should be considered blocked:
// either the account no longer exists, or the token was issued before the password was last updated.
func (mgr *Manager) isBuiltInUserBlocked(ctx context.Context, username string, token *jwt.Token) (bool, error) {
	user, err := mgr.accountManager.Get(ctx, username)
	if err != nil {
		if errors.Is(err, accounts.ErrAccountNotFound) {
			return true, nil
		}
		return false, err
	}
	// checking the time when the password was last updated
	if user.PasswordMtime == "" {
		return false, nil
	}
	passwordCreationTime, err := time.Parse(time.RFC3339, user.PasswordMtime)
	if err != nil {
		return false, err
	}
	tokenIssueTime, err := extractCreationTime(token)
	if err != nil {
		return false, err
	}
	// if the token was issued before the password was last updated for the user - consider the token as invalid.
	return tokenIssueTime.Before(passwordCreationTime), nil
}

func (mgr *Manager) signClaims(claims jwt.Claims) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	return token.SignedString(mgr.signingKey)
}

// extractUsername returns
// - the current username from the token
// - a bool flag that indicates whereas it's a built-in auth user
// - an error.
func extractUsername(token *jwt.Token) (string, bool, error) {
	content, err := extractContent(token)
	if err != nil {
		return "", false, err
	}
	sub, ok := content.Payload["sub"].(string)
	if !ok {
		return "", false, errExtractSub
	}
	iss, ok := content.Payload["iss"].(string)
	if !ok {
		return "", false, errExtractIss
	}
	// An Everest-signed SSO session carries the oidc_issuer claim; treat it as an external user
	// whose identity lives in the OIDC provider, not the built-in account store.
	if iss == SessionManagerClaimsIssuer {
		if _, hasOIDC := content.Payload[OIDCIssuerClaim].(string); hasOIDC {
			return sub, false, nil
		}
	}
	username := strings.TrimSuffix(sub, ":login")
	return username, iss == SessionManagerClaimsIssuer, nil
}

func extractCreationTime(token *jwt.Token) (*time.Time, error) {
	content, err := extractContent(token)
	if err != nil {
		return nil, err
	}
	issTS, ok := content.Payload["iat"].(float64)
	if !ok {
		return nil, errExtractIssueTime
	}
	parsedTime := time.Unix(int64(issTS), 0).UTC()
	return &parsedTime, nil
}

// ClientCacheOptions returns the cache options for the session manager k8s client.
// To avoid overwhelming k8s API with requests, the client should cache the accounts secret,
// because every authenticated API request checks the secret.
// It also defines a rule for the system namespace which gets requested otherwise the ByObject won't allow to read the ns.
func ClientCacheOptions(namespace string) *cache.Options {
	return &cache.Options{
		ByObject: map[client.Object]cache.ByObject{
			&corev1.Secret{}: {
				Field: fields.SelectorFromSet(fields.Set{metadataNameField: common.EverestAccountsSecretName}),
			},
			&corev1.Namespace{}: {
				Field: fields.SelectorFromSet(fields.Set{metadataNameField: namespace}),
			},
		},
	}
}

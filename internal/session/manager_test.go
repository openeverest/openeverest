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
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// testRSAKeyBits is deliberately small since these keys are only used to
// exercise the PEM decoding path in tests, not for any real cryptographic use.
const testRSAKeyBits = 2048

func pkcs8PEM(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func TestParsePrivateKeyPEM(t *testing.T) {
	t.Parallel()

	validKey, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	validPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(validKey),
	})

	tcases := []struct {
		name        string
		in          []byte
		expectError bool
	}{
		{
			name:        "valid PKCS1 PEM key",
			in:          validPEM,
			expectError: false,
		},
		{
			name:        "valid PKCS8 PEM key",
			in:          pkcs8PEM(t, validKey),
			expectError: false,
		},
		{
			name: "PKCS8 PEM key that is not RSA",
			in: func() []byte {
				ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
				require.NoError(t, err)
				return pkcs8PEM(t, ecKey)
			}(),
			expectError: true,
		},
		{
			name:        "empty input",
			in:          []byte(""),
			expectError: true,
		},
		{
			name:        "not PEM-encoded data",
			in:          []byte("this is not a PEM encoded private key"),
			expectError: true,
		},
		{
			name: "PEM block that is not a valid PKCS1 key",
			in: pem.EncodeToMemory(&pem.Block{
				Type:  "RSA PRIVATE KEY",
				Bytes: []byte("not actually a key"),
			}),
			expectError: true,
		},
	}

	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			key, err := ParsePrivateKeyPEM(tc.in)
			if tc.expectError {
				require.Error(t, err)
				assert.Nil(t, key)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, key)
			assert.True(t, key.Equal(validKey))
		})
	}
}

func TestExtractUsername(t *testing.T) {
	t.Parallel()
	type tcase struct {
		name          string
		token         *jwt.Token
		error         error
		username      string
		isBuiltInUser bool
	}
	tcases := []tcase{
		{
			name:          "built-in user",
			token:         typedToken(KindSession, jwt.MapClaims{"sub": "admin:login"}),
			username:      "admin",
			isBuiltInUser: true,
		},
		{
			name:          "everest-signed sso session",
			token:         typedToken(KindSSO, jwt.MapClaims{"sub": "oidc-subject-uuid", "oidc_issuer": "https://idp.example.com"}),
			username:      "oidc-subject-uuid",
			isBuiltInUser: false,
		},
		{
			name:          "delegated token of a built-in user",
			token:         typedToken(KindDelegated, jwt.MapClaims{"sub": "admin:login", PrincipalTypeClaim: PrincipalTypeDelegated}),
			username:      "admin",
			isBuiltInUser: true,
		},
		{
			name:          "delegated token of an sso user",
			token:         typedToken(KindDelegated, jwt.MapClaims{"sub": "oidc:subject", "oidc_issuer": "https://idp.example.com", PrincipalTypeClaim: PrincipalTypeDelegated}),
			username:      "oidc:subject",
			isBuiltInUser: false,
		},
		{
			name:          "plugin workload",
			token:         typedToken(KindWorkload, jwt.MapClaims{"sub": "plugin:main/audit", PrincipalTypeClaim: PrincipalTypePlugin}),
			username:      "plugin:main/audit",
			isBuiltInUser: false,
		},
		{
			// The kind decides, not the claims: a session naming an OIDC
			// issuer is still a built-in user's.
			name:          "session token with an oidc_issuer claim",
			token:         typedToken(KindSession, jwt.MapClaims{"sub": "admin:login", "oidc_issuer": "https://idp.example.com"}),
			username:      "admin",
			isBuiltInUser: true,
		},
		{
			name:  "no sub in token",
			token: typedToken(KindSession, jwt.MapClaims{}),
			error: errExtractSub,
		},
		{
			name:  "no typ in token",
			token: jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "admin:login", "iss": SessionManagerClaimsIssuer}),
			error: ErrUnexpectedKind,
		},
	}

	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			username, isBuiltInUser, err := extractUsername(tc.token)
			if tc.error != nil {
				require.ErrorIs(t, err, tc.error)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.username, username)
			assert.Equal(t, tc.isBuiltInUser, isBuiltInUser)
		})
	}
}

func TestCreateSSO(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	mgr := &Manager{signingKey: key}

	subject := "oidc-subject-uuid"
	id := "9d1c1f98-a479-41e3-8939-c7cb3e049a"
	issuer := "https://idp.example.com/application/o/everest/"
	identity := SSOIdentity{
		Email:             "user@example.com",
		Name:              "Example User",
		PreferredUsername: "euser",
		Groups:            []string{"everest-admins", "everest-devs"},
	}

	tokenStr, err := mgr.CreateSSO(subject, int64(time.Hour.Seconds()), id, issuer, identity)
	require.NoError(t, err)

	keyFunc := func(_ *jwt.Token) (any, error) {
		return key.Public(), nil
	}
	parsed, err := Parse(tokenStr, keyFunc, KindSSO)
	require.NoError(t, err)
	require.True(t, parsed.Valid)
	assert.Equal(t, string(KindSSO), parsed.Header["typ"])

	claims, ok := parsed.Claims.(jwt.MapClaims)
	require.True(t, ok)
	assert.Equal(t, subject, claims["sub"])
	assert.Equal(t, SessionManagerClaimsIssuer, claims["iss"])
	assert.Equal(t, []any{APIAudience}, claims["aud"])
	assert.Equal(t, id, claims["jti"])
	assert.Equal(t, issuer, claims["oidc_issuer"])
	assert.Equal(t, identity.Email, claims["email"])
	// The UI resolves the displayed user as preferred_username || name || email || sub.
	assert.Equal(t, identity.Name, claims["name"])
	assert.Equal(t, identity.PreferredUsername, claims["preferred_username"])
	// rbac.GetUser reads group memberships from the "groups" claim.
	assert.Equal(t, []any{"everest-admins", "everest-devs"}, claims["groups"])
	assert.Contains(t, claims, "exp")

	// An SSO session token must be treated as an external (non-built-in) user keyed on the OIDC subject.
	username, isBuiltInUser, err := extractUsername(parsed)
	require.NoError(t, err)
	assert.Equal(t, subject, username)
	assert.False(t, isBuiltInUser)
}

func TestDeriveKey(t *testing.T) {
	t.Parallel()

	newManager := func(t *testing.T, pemKey []byte) *Manager {
		t.Helper()
		key, err := ParsePrivateKeyPEM(pemKey)
		require.NoError(t, err)
		return &Manager{signingKey: key}
	}
	newPEM := func(t *testing.T) []byte {
		t.Helper()
		key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
		require.NoError(t, err)
		return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	}
	signingKey := newPEM(t)
	mgr := newManager(t, signingKey)

	key, err := mgr.DeriveKey("authz-rev")
	require.NoError(t, err)
	assert.Len(t, key, derivedKeyLength)

	der, err := x509.MarshalPKCS8PrivateKey(mgr.signingKey)
	require.NoError(t, err)
	want, err := hkdf.Key(sha256.New, der, nil, "authz-rev", derivedKeyLength)
	require.NoError(t, err)
	assert.Equal(t, want, key, "the key is HKDF-SHA256 over the signing key's PKCS #8 DER")

	replica, err := newManager(t, signingKey).DeriveKey("authz-rev")
	require.NoError(t, err)
	assert.Equal(t, key, replica, "replicas that load the same signing key derive the same key")

	other, err := mgr.DeriveKey("other")
	require.NoError(t, err)
	assert.NotEqual(t, key, other, "another info derives another key")

	rotated, err := newManager(t, newPEM(t)).DeriveKey("authz-rev")
	require.NoError(t, err)
	assert.NotEqual(t, key, rotated, "a rotated signing key derives another key")
}

func TestExtractIssueTime(t *testing.T) {
	t.Parallel()
	type tcase struct {
		name  string
		token *jwt.Token
		error error
		time  *time.Time
	}
	issuedAt := time.Date(2025, 5, 12, 14, 32, 5, 0, time.UTC)
	tcases := []tcase{
		{
			name:  "no iat field",
			token: jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{}),
			error: errExtractIssueTime,
			time:  nil,
		},
		{
			name:  "wrong iat field",
			token: jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iat": "sdfssfsf"}),
			error: errExtractIssueTime,
			time:  nil,
		},
		{
			name:  "valid iat field",
			token: jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iat": float64(1747060325)}),
			error: nil,
			time:  &issuedAt,
		},
	}

	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			time, err := extractCreationTime(tc.token)
			assert.Equal(t, tc.time, time)
			assert.Equal(t, tc.error, err)
		})
	}
}

func TestIsBlocked(t *testing.T) {
	t.Parallel()
	type tcase struct {
		name      string
		token     *jwt.Token
		isBlocked bool
		error     error
		usersFile string
	}
	tcases := []tcase{
		{
			name:      "token issue date is older than password last edit date",
			isBlocked: true,
			error:     nil,
			token: typedToken(KindSession, jwt.MapClaims{
				"iat": float64(1747058324), // token creation time is 1 second earlier than the password timestamp
				"sub": "test:login",
				"iss": SessionManagerClaimsIssuer,
			}),
			usersFile: `test:
  enabled: true
  capabilities:
  - login
  passwordMtime: "2025-05-12T18:58:45+05:00"`, // timestamp is 1747058325
		},
		{
			// this case covers:
			// - creating users with the same name as the deleted users
			// - changed password
			name:      "token issue date is younger than password last edit date",
			isBlocked: false,
			error:     nil,
			token: typedToken(KindSession, jwt.MapClaims{
				"iat": float64(1747058326), // token creation time is 1 second later than the password timestamp
				"sub": "test:login",
				"iss": SessionManagerClaimsIssuer,
			}),
			usersFile: `test:
  enabled: true
  capabilities:
  - login
  passwordMtime: "2025-05-12T18:58:45+05:00"`, // timestamp is 1747058325
		},
		{
			name:      "default admin user without the passwordMtime set",
			isBlocked: false,
			error:     nil,
			token: typedToken(KindSession, jwt.MapClaims{
				"iat": float64(1847058325),
				"sub": "admin:login",
				"iss": SessionManagerClaimsIssuer,
			}),
			usersFile: `admin:
  enabled: true
  capabilities:
  - login`,
		},
		{
			name: "account not found - block the request",
			token: typedToken(KindSession, jwt.MapClaims{
				"iat": float64(1847058325),
				"sub": "unknown_account:login",
				"iss": SessionManagerClaimsIssuer,
			}),
			error:     nil,
			isBlocked: true,
			usersFile: `test:
  enabled: true
  capabilities:
  - login
  passwordMtime: "2025-05-12T18:58:45+05:00"`,
		},
		{
			// other error cases are covered by unit tests for specific functions
			name: "error parse passwordMtime",
			token: typedToken(KindSession, jwt.MapClaims{
				"iat": float64(1847058325),
				"sub": "test:login",
				"iss": SessionManagerClaimsIssuer,
			}), // ts is earlier than the password time
			error:     errors.New(`parsing time "some weird string" as "2006-01-02T15:04:05Z07:00": cannot parse "some weird string" as "2006"`),
			isBlocked: false,
			usersFile: `test:
  enabled: true
  capabilities:
  - login
  passwordMtime: "some weird string"`,
		},
	}
	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			manager, err := mockManager(ctx, tc.usersFile, "")
			require.NoError(t, err)
			isBlocked, err := manager.IsBlocked(ctx, tc.token)
			if tc.error != nil {
				require.EqualError(t, err, tc.error.Error())
			}
			assert.Equal(t, tc.isBlocked, isBlocked)
		})
	}
}

func TestIsBlocked_DelegatedParent(t *testing.T) {
	t.Parallel()

	const parentExp = float64(1847058325)
	delegated := func(parent bool) *jwt.Token {
		claims := jwt.MapClaims{
			"iat":                  float64(1847058000),
			"exp":                  parentExp,
			"jti":                  "delegated-jti",
			"sub":                  "admin:login",
			"iss":                  SessionManagerClaimsIssuer,
			PrincipalTypeClaim:     PrincipalTypeDelegated,
			"act":                  map[string]any{"sub": "plugin:main/audit", "plugin_uid": "uid"},
			"aud":                  []any{"openeverest-api"},
			"sealed_groups":        "",
			"preferred_username":   "admin",
			"unrelated_user_claim": "kept",
		}
		if parent {
			claims[ParentJTIClaim] = "session-jti"
			claims[ParentExpClaim] = parentExp
		}
		return typedToken(KindDelegated, claims)
	}
	users := `admin:
  enabled: true
  capabilities:
  - login`

	testCases := []struct {
		name         string
		token        *jwt.Token
		revokeParent bool
		want         bool
	}{
		{name: "parent active", token: delegated(true), want: false},
		{name: "parent revoked", token: delegated(true), revokeParent: true, want: true},
		{name: "parent missing", token: delegated(false), want: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			manager, err := mockManager(ctx, users, "")
			require.NoError(t, err)
			revoked := make(map[string]bool)
			if tc.revokeParent {
				revoked["session-jti"] = true
			}
			manager.Blocklist = parentBlocklist{blocked: revoked}

			blocked, err := manager.IsBlocked(ctx, tc.token)
			require.NoError(t, err)
			assert.Equal(t, tc.want, blocked)
		})
	}
}

// A plugin workload token names a plugin, not an account, so it is not
// blocked for having no account; the blocklist still applies to it.
func TestIsBlocked_PluginWorkload(t *testing.T) {
	t.Parallel()

	workload := func(kind TokenKind) *jwt.Token {
		return typedToken(kind, jwt.MapClaims{
			"iat":              float64(1847058000),
			"exp":              float64(1847058325),
			"jti":              "workload-jti",
			"sub":              "plugin:main/audit",
			"iss":              SessionManagerClaimsIssuer,
			PrincipalTypeClaim: PrincipalTypePlugin,
		})
	}
	testCases := []struct {
		name    string
		token   *jwt.Token
		revoked bool
		want    bool
	}{
		{name: "workload token", token: workload(KindWorkload), want: false},
		{name: "revoked workload token", token: workload(KindWorkload), revoked: true, want: true},
		{name: "same claims in a session token are an unknown account", token: workload(KindSession), want: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			manager, err := mockManager(ctx, "", "")
			require.NoError(t, err)
			manager.Blocklist = parentBlocklist{blocked: map[string]bool{"workload-jti": tc.revoked}}

			blocked, err := manager.IsBlocked(ctx, tc.token)
			require.NoError(t, err)
			assert.Equal(t, tc.want, blocked)
		})
	}
}

type parentBlocklist struct {
	blocked map[string]bool
}

func (parentBlocklist) Block(context.Context, *jwt.Token) error {
	return nil
}

func (b parentBlocklist) IsBlocked(_ context.Context, token *jwt.Token) (bool, error) {
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return false, errors.New("invalid claims")
	}
	jti, _ := claims["jti"].(string)
	return b.blocked[jti], nil
}

func mockManager(ctx context.Context, usersFile, blocklistContent string) (*Manager, error) {
	l := zap.NewNop().Sugar()

	blocklistSecret := getBlockListSecretTemplate("test-ns", blocklistContent)
	usersSecret := userSecret(usersFile)

	objs := []ctrlclient.Object{blocklistSecret, usersSecret}
	mockClient := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme())
	mockClient.WithObjects(objs...)

	k := kubernetes.NewEmpty(l, "test-ns").WithKubernetesClient(mockClient.Build())

	bl, err := mockNewBlocklist(ctx, l, k)
	if err != nil {
		return nil, err
	}

	return &Manager{
		accountManager: k.Accounts(),
		signingKey:     nil,
		Blocklist:      bl,
		l:              l,
	}, nil
}

func userSecret(file string) *corev1.Secret {
	return &corev1.Secret{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Secret",
			APIVersion: "v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      common.EverestAccountsSecretName,
			Namespace: "test-ns",
		},
		Data: map[string][]byte{
			common.EverestAccountsFileName: []byte(file),
		},
	}
}

func TestCreateRequiresExpiry(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	mgr := &Manager{signingKey: key}

	for _, seconds := range []int64{0, -1} {
		_, err := mgr.Create("alice", seconds, "id")
		require.ErrorIs(t, err, errNoExpiry, "Create with %d seconds", seconds)
		_, err = mgr.CreateSSO("alice", seconds, "id", "https://idp.example.com", SSOIdentity{})
		require.ErrorIs(t, err, errNoExpiry, "CreateSSO with %d seconds", seconds)
	}

	raw, err := mgr.Create("alice", 60, "id")
	require.NoError(t, err)
	token, err := ParseAccessToken(raw, mgr.KeyFunc())
	require.NoError(t, err)
	exp, err := token.Claims.GetExpirationTime()
	require.NoError(t, err)
	require.NotNil(t, exp)
	assert.WithinDuration(t, exp.Time, time.Now().Add(time.Minute), 5*time.Second)
}

func TestParseAccessToken(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, testRSAKeyBits)
	require.NoError(t, err)
	keyFunc := (&Manager{signingKey: key}).KeyFunc()
	sign := func(t *testing.T, claims jwt.MapClaims) string {
		t.Helper()
		claims["iss"] = SessionManagerClaimsIssuer
		claims["aud"] = APIAudience
		raw, err := Sign(key, KindSession, claims)
		require.NoError(t, err)
		return raw
	}
	now := time.Now()

	tests := []struct {
		name    string
		raw     func(t *testing.T) string
		wantErr error
	}{
		{
			name: "expiring token",
			raw: func(t *testing.T) string {
				t.Helper()
				return sign(t, jwt.MapClaims{"sub": "alice", "exp": now.Add(time.Minute).Unix()})
			},
		},
		{
			name: "token without exp",
			raw: func(t *testing.T) string {
				t.Helper()
				return sign(t, jwt.MapClaims{"sub": "alice"})
			},
			wantErr: jwt.ErrTokenRequiredClaimMissing,
		},
		{
			name: "expired token",
			raw: func(t *testing.T) string {
				t.Helper()
				return sign(t, jwt.MapClaims{"sub": "alice", "exp": now.Add(-time.Minute).Unix()})
			},
			wantErr: jwt.ErrTokenExpired,
		},
		{
			name: "token signed with another method",
			raw: func(t *testing.T) string {
				t.Helper()
				claims := jwt.MapClaims{"sub": "alice", "exp": now.Add(time.Minute).Unix(), "iss": SessionManagerClaimsIssuer, "aud": APIAudience}
				token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
				token.Header["typ"] = string(KindSession)
				raw, err := token.SignedString([]byte("secret"))
				require.NoError(t, err)
				return raw
			},
			wantErr: jwt.ErrTokenSignatureInvalid,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			token, err := ParseAccessToken(tt.raw(t), keyFunc)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.True(t, token.Valid)
		})
	}
}

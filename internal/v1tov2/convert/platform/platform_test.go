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

package platform

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

const (
	testNamespace = "everest-system"
	// testNamespaceUID is the UID of testNamespace, the salt of v1's
	// password hashes.
	testNamespaceUID = "1c9b6a2e-0000-4000-8000-00000000e5e5"
	// The values of the test Secrets: not real credentials, but distinct
	// enough to find in anything that leaks them.
	testUsers = `admin:
  passwordHash: 0f1e2d3c-generated-admin-password
  enabled: true
  capabilities:
  - login
alice:
  passwordHash: 4b5a6978-alice-password-hash
  passwordMtime: "2026-01-02T03:04:05Z"
  enabled: true
  capabilities:
  - login
  - apiKey
`
	testJWTKey    = "not-a-real-key-5e6f"
	testBlocklist = "blocked-token-7a8b,blocked-token-9c0d"
	testOIDC      = "issuerUrl: https://idp.example.com/realms/everest\nclientId: everest\nscopes:\n- openid\n- profile\n- email\n- groups\n"
)

// helmMeta returns the metadata v1's chart gives the platform objects:
// Helm's ownership label and annotations, and the resource policy.
func helmMeta(name string, annotations map[string]string) metav1.ObjectMeta {
	meta := metav1.ObjectMeta{
		Name:      name,
		Namespace: testNamespace,
		Labels:    map[string]string{"app.kubernetes.io/managed-by": "Helm"},
		Annotations: map[string]string{
			"meta.helm.sh/release-name":      "everest",
			"meta.helm.sh/release-namespace": testNamespace,
			"helm.sh/resource-policy":        "keep",
		},
		UID:             "8d6f1c2e-0000-4000-8000-000000000001",
		ResourceVersion: "4242",
	}
	maps.Copy(meta.Annotations, annotations)
	return meta
}

// testInput returns the platform state of a v1 installation, as v1's chart
// and server write it, with RBAC on and the policy given.
func testInput(policy string) Input {
	return Input{
		Namespace:    testNamespace,
		NamespaceUID: testNamespaceUID,
		Accounts: &corev1.Secret{
			ObjectMeta: helmMeta(names.V1(names.Accounts), map[string]string{"insecure-password/admin": "true"}),
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{common.EverestAccountsFileName: []byte(testUsers)},
		},
		JWT: &corev1.Secret{
			ObjectMeta: helmMeta(names.V1(names.JWT), nil),
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{JWTKeyFile: []byte(testJWTKey)},
		},
		Blocklist: &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: names.V1(names.Blocklist), Namespace: testNamespace},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{"list": []byte(testBlocklist)},
		},
		Settings: &corev1.ConfigMap{
			ObjectMeta: helmMeta(names.V1(names.Settings), nil),
			Data:       map[string]string{"oidc.config": testOIDC},
		},
		RBAC: &corev1.ConfigMap{
			ObjectMeta: helmMeta(names.V1(names.RBAC), nil),
			Data:       map[string]string{EnabledKey: "true", PolicyKey: policy},
		},
		Providers: testProviders(),
	}
}

func TestConvert(t *testing.T) {
	t.Parallel()
	in := testInput("g, admin, role:admin\n")
	res, err := Convert(t.Context(), in)
	require.NoError(t, err)
	assert.Empty(t, res.Dropped)
	assert.Equal(t, []Note{{
		Object:  "Secret everest-system/everest-jwt",
		Message: "not carried over: v2 signs sessions with a key of its own, so every user, admin included, logs in once more after switch",
	}}, res.Changed)

	require.Len(t, res.Secrets, 2, "v2's accounts and initial admin password; no JWT key, no blocklist")
	for i, name := range []string{"openeverest-accounts", "openeverest-initial-admin-password"} {
		got := res.Secrets[i]
		assert.Equal(t, metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"}, got.TypeMeta)
		assert.Equal(t, name, got.Name)
		assert.Equal(t, testNamespace, got.Namespace)
		assert.Equal(t, corev1.SecretTypeOpaque, got.Type)
		assert.Equal(t, map[string]string{"helm.sh/resource-policy": "keep"}, got.Annotations, "%s marks no plain-text password", name)
		assert.Empty(t, got.Labels, "%s has no Helm ownership label", name)
		assert.Empty(t, got.UID)
		assert.Empty(t, got.ResourceVersion)
	}
	assert.Equal(t, map[string][]byte{"password": []byte("0f1e2d3c-generated-admin-password")}, res.Secrets[1].Data)

	require.Len(t, res.ConfigMaps, 2)
	for i, want := range []struct {
		name string
		in   *corev1.ConfigMap
	}{{"openeverest-rbac", in.RBAC}, {"openeverest-settings", in.Settings}} {
		got := res.ConfigMaps[i]
		assert.Equal(t, metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}, got.TypeMeta)
		assert.Equal(t, want.name, got.Name)
		assert.Equal(t, testNamespace, got.Namespace)
		assert.Equal(t, map[string]string{"helm.sh/resource-policy": "keep"}, got.Annotations)
		assert.Empty(t, got.Labels)
		assert.Equal(t, want.in.Data, got.Data)
	}

	// v2 reads them.
	users := make(map[string]*accounts.Account)
	require.NoError(t, yaml.Unmarshal(res.Secrets[0].Data[common.EverestAccountsFileName], &users))
	assert.Equal(t, []string{"admin", "alice"}, slices.Sorted(maps.Keys(users)))
	assert.Equal(t, "2026-01-02T03:04:05Z", users["alice"].PasswordMtime)
	assert.Equal(t, []accounts.AccountCapability{"login", "apiKey"}, users["alice"].Capabilities)
	assert.True(t, users["alice"].Enabled)
	assert.Equal(t, password.EncodeLegacy([]byte("4b5a6978-alice-password-hash"), []byte(testNamespaceUID)), users["alice"].PasswordHash)
	ok, needsRehash, err := password.Verify(users["admin"].PasswordHash, "0f1e2d3c-generated-admin-password")
	require.NoError(t, err)
	assert.True(t, ok, "admin's plain-text password is hashed")
	assert.False(t, needsRehash)
	settings := common.EverestSettings{}
	require.NoError(t, settings.FromMap(res.ConfigMaps[1].Data))
	oidc, err := settings.OIDCConfig()
	require.NoError(t, err)
	want := common.OIDCConfig{
		IssuerURL: "https://idp.example.com/realms/everest",
		ClientID:  "everest",
		Scopes:    []string{"openid", "profile", "email", "groups"},
	}
	assert.Equal(t, want, oidc)
	assert.True(t, rbac.IsEnabled(res.ConfigMaps[0]))

	// The result shares nothing with the input.
	res.ConfigMaps[1].Data["oidc.config"] = ""
	assert.Equal(t, testOIDC, in.Settings.Data["oidc.config"])
	assert.Equal(t, testUsers, string(in.Accounts.Data[common.EverestAccountsFileName]))
}

func TestAccounts(t *testing.T) {
	t.Parallel()
	legacy, err := pbkdf2.Key(sha256.New, "alice-v1-password", []byte(testNamespaceUID), password.LegacyIterations, password.KeyLength)
	require.NoError(t, err)
	phc, err := password.Hash("bob-v2-password")
	require.NoError(t, err)
	v1Users, err := yaml.Marshal(map[string]*accounts.Account{
		"admin": {Enabled: true, PasswordHash: "admin-plain-5e6f"},                                    //nolint:gosec // a test password.
		"alice": {Enabled: true, PasswordHash: string(legacy), PasswordMtime: "2026-01-02T03:04:05Z"}, //nolint:gosec // a test hash.
		"bob":   {Enabled: true, PasswordHash: phc},
		"carol": {Enabled: true, PasswordHash: "carol-plain-7a8b"},
		"dave":  {Enabled: false},
	})
	require.NoError(t, err)
	v1 := &corev1.Secret{
		ObjectMeta: helmMeta(names.V1(names.Accounts), map[string]string{"insecure-password/admin": "true", "insecure-password/carol": "true"}),
		Data:       map[string][]byte{common.EverestAccountsFileName: v1Users},
	}

	got, err := Accounts(testNamespace, testNamespaceUID, v1)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "openeverest-accounts", got[0].Name)
	assert.Equal(t, "openeverest-initial-admin-password", got[1].Name)
	assert.Equal(t, map[string][]byte{"password": []byte("admin-plain-5e6f")}, got[1].Data)
	users := make(map[string]*accounts.Account)
	require.NoError(t, yaml.Unmarshal(got[0].Data[common.EverestAccountsFileName], &users))
	assert.NotContains(t, string(got[0].Data[common.EverestAccountsFileName]), "plain", "v2's accounts hold no plain text")

	for user, pw := range map[string]struct {
		password    string
		needsRehash bool
	}{
		"admin": {"admin-plain-5e6f", false},
		"alice": {"alice-v1-password", true},
		"bob":   {"bob-v2-password", false},
		"carol": {"carol-plain-7a8b", false},
	} {
		ok, needsRehash, err := password.Verify(users[user].PasswordHash, pw.password)
		require.NoError(t, err, user)
		assert.True(t, ok, "%s logs in with their v1 password", user)
		assert.Equal(t, pw.needsRehash, needsRehash, user)
	}
	assert.Equal(t, phc, users["bob"].PasswordHash, "a PHC string is kept")
	assert.Equal(t, "2026-01-02T03:04:05Z", users["alice"].PasswordMtime)
	assert.Empty(t, users["dave"].PasswordHash)

	t.Run("no plain-text admin password", func(t *testing.T) {
		t.Parallel()
		v1 := v1.DeepCopy()
		delete(v1.Annotations, "insecure-password/admin")
		got, err := Accounts(testNamespace, testNamespaceUID, v1)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "openeverest-accounts", got[0].Name)
	})
	t.Run("no namespace UID", func(t *testing.T) {
		t.Parallel()
		_, err := Accounts(testNamespace, "", v1)
		require.EqualError(t, err, "the UID of the namespace everest-system, which v1 salted the password of alice with, is unknown")
	})
	t.Run("users v1 can't read", func(t *testing.T) {
		t.Parallel()
		v1 := v1.DeepCopy()
		v1.Data[common.EverestAccountsFileName] = []byte("- a list")
		_, err := Accounts(testNamespace, testNamespaceUID, v1)
		require.ErrorContains(t, err, "read the users of the Secret everest-system/everest-accounts")
	})
}

func TestConvertRBACEnabled(t *testing.T) {
	t.Parallel()
	for name, enabled := range map[string]*string{"true": new("true"), "false": new("false"), "absent": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := testInput("g, admin, role:admin\n")
			delete(in.RBAC.Data, EnabledKey)
			if enabled != nil {
				in.RBAC.Data[EnabledKey] = *enabled
			}
			res, err := Convert(t.Context(), in)
			require.NoError(t, err)
			require.Len(t, res.ConfigMaps, 2)
			assert.Equal(t, in.RBAC.Data, res.ConfigMaps[0].Data)
			assert.Equal(t, enabled != nil && *enabled == "true", rbac.IsEnabled(res.ConfigMaps[0]))
		})
	}
}

func TestConvertSettings(t *testing.T) {
	t.Parallel()
	tests := map[string]map[string]string{
		"OIDC":            {"oidc.config": testOIDC},
		"no OIDC":         nil,
		"OIDC turned off": {},
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := Input{
				Namespace: testNamespace,
				Settings:  &corev1.ConfigMap{ObjectMeta: helmMeta(names.V1(names.Settings), nil), Data: data},
			}
			res, err := Convert(t.Context(), in)
			require.NoError(t, err)
			assert.Empty(t, res.Secrets)
			require.Len(t, res.ConfigMaps, 1)
			assert.Equal(t, names.V2(names.Settings), res.ConfigMaps[0].Name)
			assert.Equal(t, data, res.ConfigMaps[0].Data)
		})
	}
}

func TestConvertNothing(t *testing.T) {
	t.Parallel()
	res, err := Convert(t.Context(), Input{Namespace: testNamespace})
	require.NoError(t, err)
	assert.Empty(t, res.Secrets)
	assert.Empty(t, res.ConfigMaps)
}

func TestConvertPolicy(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/v1-policy-edge.csv")
	require.NoError(t, err)
	want, err := os.ReadFile("testdata/v2/v1-policy-edge.csv")
	require.NoError(t, err)

	in := testInput(string(b))
	in.JWT = nil
	res, err := Convert(t.Context(), in)
	require.NoError(t, err)
	require.Len(t, res.ConfigMaps, 2)
	assert.Equal(t, string(want), res.ConfigMaps[0].Data[PolicyKey])
	assert.Equal(t, "true", res.ConfigMaps[0].Data[EnabledKey])

	require.NotEmpty(t, res.Dropped)
	require.NotEmpty(t, res.Changed)
	for _, n := range append(res.Dropped, res.Changed...) {
		assert.Equal(t, "ConfigMap everest-system/everest-rbac", n.Object)
		assert.Equal(t, "data[policy.csv]", n.Field)
	}
	assert.Contains(t, res.Dropped, Note{
		Object:  "ConfigMap everest-system/everest-rbac",
		Field:   "data[policy.csv]",
		Message: `line 46, "p, role:importer, data-import-jobs, *, dev/*": v2 has no data import jobs; kept as a comment`,
	})
	assert.Contains(t, res.Changed, Note{
		Object: "ConfigMap everest-system/everest-rbac",
		Field:  "data[policy.csv]",
		Message: "a '*' action became the actions it allowed in v1, one by one, and read-events, which reads the lifecycle events of the objects" +
			" the rule covers and which v1 didn't have; v2's '*' would also allow every action v2 adds later",
	})
}

func TestConvertServerTLS(t *testing.T) {
	t.Parallel()
	tlsData := func() map[string][]byte {
		return map[string][]byte{corev1.TLSCertKey: []byte("cert-5e6f"), corev1.TLSPrivateKeyKey: []byte("key-7a8b")}
	}
	tests := map[string]struct {
		tls *corev1.Secret
		// want is the name of the Secret copied, empty if none is.
		want    string
		changed string
	}{
		"from the chart's values": {
			tls:     &corev1.Secret{ObjectMeta: helmMeta(names.DefaultServerTLSSecret, nil), Data: tlsData()},
			want:    names.DefaultServerTLSSecret,
			changed: "install v2 with server.tls.enabled=true and server.tls.secret.name=everest-server-tls, and leave the Secret out of the release",
		},
		"named in the chart's values": {
			tls:     &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "a-tls", Namespace: testNamespace}, Type: corev1.SecretTypeTLS, Data: tlsData()},
			want:    "a-tls",
			changed: "server.tls.secret.name=a-tls",
		},
		"issued by cert-manager": {
			tls: &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:        names.DefaultServerTLSSecret,
					Namespace:   testNamespace,
					Annotations: map[string]string{"cert-manager.io/certificate-name": names.DefaultServerTLSSecret},
				},
				Type: corev1.SecretTypeTLS,
				Data: tlsData(),
			},
			changed: "cert-manager issues it for the Certificate everest-server-tls, so it is left as it is",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := testInput("g, admin, role:admin\n")
			in.ServerTLS = tt.tls
			res, err := Convert(t.Context(), in)
			require.NoError(t, err)
			names := make([]string, 0, len(res.Secrets))
			for _, s := range res.Secrets {
				names = append(names, s.Name)
			}
			assert.IsNonDecreasing(t, names)
			require.Len(t, res.Changed, 2, "the JWT key's, and the certificate's")
			assert.Contains(t, res.Changed[1].Message, tt.changed)
			assertNoSecretValue(t, fmt.Sprint(res.Changed))
			if tt.want == "" {
				assert.Len(t, res.Secrets, 2)
				return
			}
			require.Len(t, res.Secrets, 3)
			i := slices.Index(names, tt.want)
			require.GreaterOrEqual(t, i, 0)
			got := res.Secrets[i]
			assert.Equal(t, tt.tls.Type, got.Type)
			assert.Equal(t, tt.tls.Data, got.Data)
			assert.Equal(t, testNamespace, got.Namespace)
			assert.Empty(t, got.Labels)
			assert.Equal(t, map[string]string{"helm.sh/resource-policy": "keep"}, got.Annotations)
		})
	}
}

func TestConvertErrors(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		change func(*Input)
		err    string
	}{
		"no namespace": {
			change: func(in *Input) { in.Namespace = "" },
			err:    `the system namespace is "", not everest-system: v2 must run in everest-system, where the server's Service and Ingresses are, for them to keep their addresses`,
		},
		"another system namespace": {
			change: func(in *Input) {
				in.Namespace = "everest"
				for _, s := range []*corev1.Secret{in.Accounts, in.JWT, in.Blocklist} {
					s.Namespace = "everest"
				}
			},
			err: `the system namespace is "everest", not everest-system: v2 must run in everest-system, where the server's Service and Ingresses are, for them to keep their addresses`,
		},
		"another namespace": {
			change: func(in *Input) { in.JWT.Namespace = "everest" },
			err:    "Secret everest-jwt is in namespace everest, not in the system namespace everest-system: v2 must run in the namespace v1 runs in",
		},
		"another object": {
			change: func(in *Input) {
				in.Settings = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: names.V1(names.RBAC)}}
			},
			err: `got ConfigMap "everest-rbac" as everest-settings`,
		},
		"no users": {
			change: func(in *Input) { delete(in.Accounts.Data, common.EverestAccountsFileName) },
			err:    "the Secret everest-system/everest-accounts has no key users.yaml",
		},
		"no namespace UID": {
			change: func(in *Input) { in.NamespaceUID = "" },
			err:    "the UID of the namespace everest-system, which v1 salted the password of alice with, is unknown",
		},
		"no policy": {
			change: func(in *Input) { delete(in.RBAC.Data, PolicyKey) },
			err:    "the ConfigMap everest-system/everest-rbac has no key policy.csv, which v1 requires",
		},
		"a server certificate without a key": {
			change: func(in *Input) {
				in.ServerTLS = &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: names.DefaultServerTLSSecret},
					Data:       map[string][]byte{corev1.TLSCertKey: []byte("cert-5e6f")},
				}
			},
			err: "the Secret everest-system/everest-server-tls has no key tls.key",
		},
		"a server certificate in another namespace": {
			change: func(in *Input) {
				in.ServerTLS = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: names.DefaultServerTLSSecret, Namespace: "everest"}}
			},
			err: "Secret everest-server-tls is in namespace everest, not in the system namespace everest-system: v2 must run in the namespace v1 runs in",
		},
		"a policy v1 rejects": {
			change: func(in *Input) { in.RBAC.Data[PolicyKey] = "p, role:dev, database-clusters, read, */*\n" },
			err:    `v1 rejects the RBAC policy in the ConfigMap everest-system/everest-rbac, so it enforces an earlier one or none: fix it in v1 first: line 1: role "role:dev" is assigned to no one`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := testInput("g, admin, role:admin\n")
			tt.change(&in)
			_, err := Convert(t.Context(), in)
			require.EqualError(t, err, tt.err)
			assertNoSecretValue(t, err.Error())
		})
	}
}

// TestConvertKeepsSecretValuesOutOfTheResult checks that what a report
// shows of a Result holds none of the values of the Secrets.
func TestConvertKeepsSecretValuesOutOfTheResult(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/v1-policy-edge.csv")
	require.NoError(t, err)
	res, err := Convert(t.Context(), testInput(string(b)))
	require.NoError(t, err)
	require.Len(t, res.Secrets, 2)

	report, err := json.Marshal(res)
	require.NoError(t, err)
	assertNoSecretValue(t, string(report))
	assert.NotContains(t, string(report), "openeverest-accounts", "the Secrets aren't part of a report")
	assertNoSecretValue(t, fmt.Sprint(res.Dropped, res.Changed))
}

func assertNoSecretValue(t *testing.T, s string) {
	t.Helper()
	for _, v := range []string{"0f1e2d3c", "4b5a6978", "5e6f", "7a8b", "9c0d"} {
		assert.NotContains(t, s, v, "it leaks a secret value")
	}
}

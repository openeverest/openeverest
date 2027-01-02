// everest
// Copyright (C) 2025 Percona LLC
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

package kubernetes

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
)

const testNamespace = "test-ns"

func TestAccounts(t *testing.T) {
	t.Parallel()

	objs := []ctrlclient.Object{
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: "test-ns"},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      common.EverestAccountsSecretName,
				Namespace: "test-ns",
			},
		},
	}

	mockClient := fakeclient.NewClientBuilder().WithScheme(CreateScheme())
	mockClient.WithObjects(objs...)
	k := NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(mockClient.Build())
	accounts.Tests(t, k.Accounts())
}

// conflictClient wraps a ctrlclient.Client and injects a Conflict error
// on the first Update call, simulating a concurrent modification.
// On that first call it also mutates the underlying secret using the provided
// mutate function, so the retry must re-read fresh data.
type conflictClient struct {
	ctrlclient.Client

	attempt atomic.Int32
	mutate  func(*corev1.Secret)
}

func (c *conflictClient) Update(ctx context.Context, obj ctrlclient.Object, opts ...ctrlclient.UpdateOption) error {
	if c.attempt.Add(1) == 1 {
		// Simulate a concurrent writer that adds a new user.
		sec := &corev1.Secret{}
		if err := c.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      common.EverestAccountsSecretName,
		}, sec); err != nil {
			return err
		}

		c.mutate(sec)

		if err := c.Client.Update(ctx, sec); err != nil {
			return err
		}

		// Return a Conflict error so RetryOnConflict triggers a retry.
		return apierrors.NewConflict(
			schema.GroupResource{Resource: "secrets"},
			common.EverestAccountsSecretName,
			nil,
		)
	}

	return c.Client.Update(ctx, obj, opts...)
}

func TestAccounts_DeleteConflict(t *testing.T) {
	t.Parallel()

	objs := []ctrlclient.Object{
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: testNamespace},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            common.EverestAccountsSecretName,
				Namespace:       testNamespace,
				ResourceVersion: "1",
			},
			Data: map[string][]byte{
				common.EverestAccountsFileName: []byte("admin:\n  enabled: true\n"),
			},
		},
	}

	mockClient := fakeclient.NewClientBuilder().
		WithScheme(CreateScheme()).
		WithObjects(objs...).
		Build()

	k := NewEmpty(zap.NewNop().Sugar(), testNamespace).WithKubernetesClient(&conflictClient{
		Client: mockClient,
		mutate: func(sec *corev1.Secret) {
			sec.Data[common.EverestAccountsFileName] = []byte("admin:\n  enabled: true\nconcurrent-user:\n  enabled: true\n")
		},
	})
	err := k.Accounts().Delete(context.Background(), "admin")
	require.NoError(t, err)

	accs, err := k.Accounts().List(context.Background())
	require.NoError(t, err)
	require.NotContains(t, accs, "admin")
	require.Contains(t, accs, "concurrent-user")
}

func TestAccounts_CreateConflict(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		mutateFn      func(sec *corev1.Secret)
		expectedError error
		expectedUsers []string
	}{
		{
			name: "concurrent writer adds an unrelated user",
			mutateFn: func(sec *corev1.Secret) {
				sec.Data[common.EverestAccountsFileName] = []byte("admin:\n  enabled: true\nunrelated-user:\n  enabled: true\n")
			},
			expectedError: nil,
			expectedUsers: []string{"newuser", "unrelated-user"},
		},
		{
			name: "concurrent writer adds the same user",
			mutateFn: func(sec *corev1.Secret) {
				sec.Data[common.EverestAccountsFileName] = []byte("admin:\n  enabled: true\nnewuser:\n  enabled: true\n")
			},
			expectedError: accounts.ErrUserAlreadyExists,
			expectedUsers: []string{"newuser"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			objs := []ctrlclient.Object{
				&corev1.Namespace{
					ObjectMeta: metav1.ObjectMeta{Name: testNamespace},
				},
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:            common.EverestAccountsSecretName,
						Namespace:       testNamespace,
						ResourceVersion: "1",
					},
					Data: map[string][]byte{
						common.EverestAccountsFileName: []byte("admin:\n  enabled: true\n"),
					},
				},
			}

			mockClient := fakeclient.NewClientBuilder().
				WithScheme(CreateScheme()).
				WithObjects(objs...).
				Build()

			k := NewEmpty(zap.NewNop().Sugar(), testNamespace).WithKubernetesClient(&conflictClient{
				Client: mockClient,
				mutate: tt.mutateFn,
			})
			err := k.Accounts().Create(context.Background(), "newuser", "password")

			if tt.expectedError != nil {
				require.ErrorIs(t, err, tt.expectedError)
			} else {
				require.NoError(t, err)
			}

			accs, err := k.Accounts().List(context.Background())
			require.NoError(t, err)
			for _, u := range tt.expectedUsers {
				require.Contains(t, accs, u)
			}
		})
	}
}

func TestAccounts_Errors(t *testing.T) {
	t.Parallel()

	objs := []ctrlclient.Object{
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: testNamespace},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      common.EverestAccountsSecretName,
				Namespace: testNamespace,
			},
			Data: map[string][]byte{
				common.EverestAccountsFileName: []byte("admin:\n  enabled: true\n"),
			},
		},
	}

	mockClient := fakeclient.NewClientBuilder().
		WithScheme(CreateScheme()).
		WithObjects(objs...).
		Build()

	k := NewEmpty(zap.NewNop().Sugar(), testNamespace).WithKubernetesClient(mockClient)

	err := k.Accounts().Create(context.Background(), "admin", "password")
	require.ErrorIs(t, err, accounts.ErrUserAlreadyExists)

	err = k.Accounts().SetPassword(context.Background(), "missing", "password")
	require.ErrorIs(t, err, accounts.ErrAccountNotFound)
}

// usersOf returns the accounts the accounts Secret of c holds.
func usersOf(t *testing.T, c ctrlclient.Client) map[string]*accounts.Account {
	t.Helper()
	sec := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: common.EverestAccountsSecretName}, sec))
	users := make(map[string]*accounts.Account)
	require.NoError(t, yaml.Unmarshal(sec.Data[common.EverestAccountsFileName], users))
	return users
}

// legacyAccountsObjects returns a namespace and an accounts Secret whose
// user alice has a legacy hash of "alice-password", salted with the UID
// of the namespace.
func legacyAccountsObjects(t *testing.T) []ctrlclient.Object {
	t.Helper()
	const uid = "8d6f1c2e-0000-4000-8000-000000000001"
	key, err := pbkdf2.Key(sha256.New, "alice-password", []byte(uid), password.LegacyIterations, password.KeyLength)
	require.NoError(t, err)
	data, err := yaml.Marshal(map[string]*accounts.Account{
		"alice": { //nolint:gosec // a test hash.
			Enabled:       true,
			Capabilities:  []accounts.AccountCapability{accounts.AccountCapabilityLogin},
			PasswordMtime: "2026-01-02T03:04:05Z",
			PasswordHash:  string(key),
		},
	})
	require.NoError(t, err)
	return []ctrlclient.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNamespace, UID: uid}},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: common.EverestAccountsSecretName, Namespace: testNamespace, ResourceVersion: "1"},
			Data:       map[string][]byte{common.EverestAccountsFileName: data},
		},
	}
}

func TestAccounts_PHCHashes(t *testing.T) {
	t.Parallel()
	c := fakeclient.NewClientBuilder().WithScheme(CreateScheme()).WithObjects(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNamespace, UID: "ns-uid"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.EverestAccountsSecretName, Namespace: testNamespace}},
	).Build()
	a := NewEmpty(zap.NewNop().Sugar(), testNamespace).WithKubernetesClient(c).Accounts()
	ctx := context.Background()

	require.NoError(t, a.Create(ctx, "bob", "bob-password"))
	require.NoError(t, a.Create(ctx, "carol", "bob-password"))
	require.NoError(t, a.SetPassword(ctx, "carol", "carol-password"))
	users := usersOf(t, c)
	for _, name := range []string{"bob", "carol"} {
		assert.True(t, strings.HasPrefix(users[name].PasswordHash, "$pbkdf2-sha256$i=600000$"), "%s: %q", name, users[name].PasswordHash)
	}
	assert.NotEqual(t, strings.Split(users["bob"].PasswordHash, "$")[3], strings.Split(users["carol"].PasswordHash, "$")[3],
		"every user has its own salt")

	require.NoError(t, a.Verify(ctx, "carol", "carol-password"))
	require.ErrorIs(t, a.Verify(ctx, "carol", "bob-password"), accounts.ErrIncorrectPassword)
	assert.Equal(t, users, usersOf(t, c), "a current hash is not rehashed")
}

func TestAccounts_LegacyHashRehashedAtLogin(t *testing.T) {
	t.Parallel()
	c := fakeclient.NewClientBuilder().WithScheme(CreateScheme()).WithObjects(legacyAccountsObjects(t)...).Build()
	a := NewEmpty(zap.NewNop().Sugar(), testNamespace).WithKubernetesClient(c).Accounts()
	ctx := context.Background()
	legacy := usersOf(t, c)["alice"]

	require.ErrorIs(t, a.Verify(ctx, "alice", "wrong"), accounts.ErrIncorrectPassword)
	assert.Equal(t, legacy, usersOf(t, c)["alice"], "a failed login rehashes nothing")

	require.NoError(t, a.Verify(ctx, "alice", "alice-password"))
	alice := usersOf(t, c)["alice"]
	assert.True(t, strings.HasPrefix(alice.PasswordHash, "$pbkdf2-sha256$i=600000$"), alice.PasswordHash)
	assert.Equal(t, legacy.PasswordMtime, alice.PasswordMtime, "a rehash keeps the user's sessions")

	require.NoError(t, a.Verify(ctx, "alice", "alice-password"), "the new hash verifies")
	assert.Equal(t, alice, usersOf(t, c)["alice"], "and is not rehashed again")
}

// failingUpdateClient fails every Update.
type failingUpdateClient struct {
	ctrlclient.Client
}

func (c *failingUpdateClient) Update(context.Context, ctrlclient.Object, ...ctrlclient.UpdateOption) error {
	return errors.New("update refused")
}

func TestAccounts_Rehash(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// wrap wraps the fake client of the test.
		wrap func(ctrlclient.Client) ctrlclient.Client
		// wantHash checks alice's stored hash after the login.
		wantHash func(t *testing.T, legacy, stored string)
		wantLogs int
	}{
		{
			name: "a failure to store the hash is logged",
			wrap: func(c ctrlclient.Client) ctrlclient.Client { return &failingUpdateClient{Client: c} },
			wantHash: func(t *testing.T, legacy, stored string) {
				t.Helper()
				assert.Equal(t, legacy, stored)
			},
			wantLogs: 1,
		},
		{
			name: "a password changed meanwhile wins",
			wrap: func(c ctrlclient.Client) ctrlclient.Client {
				return &conflictClient{Client: c, mutate: func(sec *corev1.Secret) {
					sec.Data[common.EverestAccountsFileName] = []byte("alice:\n  enabled: true\n  passwordHash: changed\n")
				}}
			},
			wantHash: func(t *testing.T, _, stored string) {
				t.Helper()
				assert.Equal(t, "changed", stored)
			},
		},
		{
			name: "a conflict is retried",
			wrap: func(c ctrlclient.Client) ctrlclient.Client {
				return &conflictClient{Client: c, mutate: func(*corev1.Secret) {}}
			},
			wantHash: func(t *testing.T, _, stored string) {
				t.Helper()
				assert.True(t, strings.HasPrefix(stored, "$pbkdf2-sha256$i=600000$"), stored)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := fakeclient.NewClientBuilder().WithScheme(CreateScheme()).WithObjects(legacyAccountsObjects(t)...).Build()
			core, logs := observer.New(zap.ErrorLevel)
			legacy := usersOf(t, c)["alice"].PasswordHash
			a := NewEmpty(zap.New(core).Sugar(), testNamespace).WithKubernetesClient(tt.wrap(c)).Accounts()

			require.NoError(t, a.Verify(context.Background(), "alice", "alice-password"), "the login succeeds")
			tt.wantHash(t, legacy, usersOf(t, c)["alice"].PasswordHash)
			assert.Equal(t, tt.wantLogs, logs.Len())
		})
	}
}

func TestAccounts_PlainTextPasswordRehashedAtLogin(t *testing.T) {
	t.Parallel()
	c := fakeclient.NewClientBuilder().WithScheme(CreateScheme()).WithObjects(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNamespace}},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:        common.EverestAccountsSecretName,
				Namespace:   testNamespace,
				Annotations: map[string]string{"insecure-password/admin": "true", "keep": "me"},
			},
			Data: map[string][]byte{common.EverestAccountsFileName: []byte(
				"admin:\n  enabled: true\n  capabilities: [login]\n  passwordHash: v1-initial-password\n",
			)},
		},
	).Build()
	a := NewEmpty(zap.NewNop().Sugar(), testNamespace).WithKubernetesClient(c).Accounts()
	ctx := context.Background()

	require.ErrorIs(t, a.Verify(ctx, "admin", "wrong"), accounts.ErrIncorrectPassword)
	assert.Equal(t, "v1-initial-password", usersOf(t, c)["admin"].PasswordHash, "a failed login stores nothing")

	require.NoError(t, a.Verify(ctx, "admin", "v1-initial-password"))
	admin := usersOf(t, c)["admin"]
	assert.True(t, strings.HasPrefix(admin.PasswordHash, "$pbkdf2-sha256$i=600000$"), "the plain text is gone: %q", admin.PasswordHash)
	sec := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: common.EverestAccountsSecretName}, sec))
	assert.Equal(t, map[string]string{"keep": "me"}, sec.Annotations, "and so is its annotation")

	require.NoError(t, a.Verify(ctx, "admin", "v1-initial-password"), "the hash verifies")
	require.ErrorIs(t, a.Verify(ctx, "admin", admin.PasswordHash), accounts.ErrIncorrectPassword, "the hash is not a password")
}

func TestAccounts_InitialAdminPassword(t *testing.T) {
	t.Parallel()
	initial := NewInitialAdminPasswordSecret(testNamespace, "initial-password")
	accountsSecret, err := NewInitialAccountsSecret(testNamespace, "$fake$")
	require.NoError(t, err)
	assert.Empty(t, accountsSecret.Annotations, "nothing marks a password as plain text")
	users := make(map[string]*accounts.Account)
	require.NoError(t, yaml.Unmarshal(accountsSecret.Data[common.EverestAccountsFileName], users))
	assert.Equal(t, "$fake$", users[common.EverestAdminUser].PasswordHash)
	accountsSecret.Data[common.EverestAccountsFileName] = []byte("admin:\n  enabled: true\nalice:\n  enabled: true\n")

	tests := []struct {
		name string
		// user is the one whose password changes.
		user        string
		wantInitial bool
	}{
		{name: "changing the admin password removes it", user: common.EverestAdminUser},
		{name: "changing another password keeps it", user: "alice", wantInitial: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := fakeclient.NewClientBuilder().WithScheme(CreateScheme()).WithObjects(initial.DeepCopy(), accountsSecret.DeepCopy()).Build()
			a := NewEmpty(zap.NewNop().Sugar(), testNamespace).WithKubernetesClient(c).Accounts()
			ctx := context.Background()

			pw, err := a.InitialAdminPassword(ctx)
			require.NoError(t, err)
			assert.Equal(t, "initial-password", pw)

			require.NoError(t, a.SetPassword(ctx, tt.user, "a-new-password"))
			pw, err = a.InitialAdminPassword(ctx)
			if tt.wantInitial {
				require.NoError(t, err)
				assert.Equal(t, "initial-password", pw)
				return
			}
			require.ErrorIs(t, err, accounts.ErrNoInitialAdminPassword)
			require.NoError(t, a.SetPassword(ctx, tt.user, "another-password"), "a Secret already gone is fine")
		})
	}
}

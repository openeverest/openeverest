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

package server

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	accountspkg "github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/session"
)

func TestEnsureBootstrapSecrets(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const namespace = "openeverest-system"
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	kube := kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(c)

	key, err := ensureBootstrapSecrets(ctx, kube, namespace, "")
	require.NoError(t, err)

	jwt := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestJWTSecretName}, jwt))
	persistedKey, err := session.ParsePrivateKeyPEM(jwt.Data[jwtPrivateKeyDataKey])
	require.NoError(t, err)
	assert.True(t, key.Equal(persistedKey))

	accounts := kube.Accounts()
	initial, err := accounts.InitialAdminPassword(ctx)
	require.NoError(t, err)
	assert.Len(t, initial, 26, "a random password")
	admin, err := accounts.Get(ctx, common.EverestAdminUser)
	require.NoError(t, err)
	assert.True(t, admin.Enabled)
	assert.True(t, strings.HasPrefix(admin.PasswordHash, "$pbkdf2-sha256$i=600000$"), "only a hash: %q", admin.PasswordHash)
	require.NoError(t, accounts.Verify(ctx, common.EverestAdminUser, initial))
	accountsSecret := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestAccountsSecretName}, accountsSecret))
	assert.Empty(t, accountsSecret.Annotations)
	assert.NotContains(t, string(accountsSecret.Data[common.EverestAccountsFileName]), initial)

	_, err = ensureBootstrapSecrets(ctx, kube, namespace, "")
	require.NoError(t, err)
	after := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(jwt), after))
	assert.Equal(t, jwt.Data, after.Data, "an existing Secret is not regenerated")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(accountsSecret), after))
	assert.Equal(t, accountsSecret.Data, after.Data, "an existing Secret is not regenerated")
	again, err := accounts.InitialAdminPassword(ctx)
	require.NoError(t, err)
	assert.Equal(t, initial, again)
}

func TestEnsureAccountsSecret(t *testing.T) {
	t.Parallel()
	const namespace = "openeverest-system"
	initialSecret := func(pw string) *corev1.Secret {
		return kubernetes.NewInitialAdminPasswordSecret(namespace, pw)
	}
	// Each subtest gets its own objects: the fake client's Build sets their
	// resourceVersion, which races when parallel subtests share one.
	existingAccounts := func() *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: common.EverestAccountsSecretName},
			Data:       map[string][]byte{common.EverestAccountsFileName: []byte("alice:\n  enabled: true\n")},
		}
	}
	tests := []struct {
		name    string
		objects []client.Object
		// wantInitial is the initial admin password left, empty for none.
		wantInitial string
		wantAdmin   bool
		wantErr     string
	}{
		{
			name:        "the chart's initial password is hashed",
			objects:     []client.Object{initialSecret("from-the-chart")},
			wantInitial: "from-the-chart",
			wantAdmin:   true,
		},
		{
			name:    "existing accounts are left alone",
			objects: []client.Object{existingAccounts()},
		},
		{
			name:        "existing accounts are left alone with an initial password",
			objects:     []client.Object{existingAccounts(), initialSecret("stale")},
			wantInitial: "stale",
		},
		{
			name:    "an empty initial password is refused",
			objects: []client.Object{initialSecret("")},
			wantErr: `has no "password" data`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.objects...).Build()
			kube := kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(c)

			err := ensureAccountsSecret(ctx, kube, namespace)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)

			accounts := kube.Accounts()
			initial, err := accounts.InitialAdminPassword(ctx)
			if tt.wantInitial == "" {
				require.ErrorIs(t, err, accountspkg.ErrNoInitialAdminPassword)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.wantInitial, initial)
			}
			_, err = accounts.Get(ctx, common.EverestAdminUser)
			if !tt.wantAdmin {
				require.ErrorIs(t, err, accountspkg.ErrAccountNotFound)
				return
			}
			require.NoError(t, err)
			require.NoError(t, accounts.Verify(ctx, common.EverestAdminUser, tt.wantInitial))
		})
	}
}

func TestGetOrCreateSecretUsesConcurrentWinner(t *testing.T) {
	t.Parallel()
	const namespace = "openeverest-system"
	winner := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      common.EverestJWTSecretName,
		},
		Data: map[string][]byte{jwtPrivateKeyDataKey: []byte("persisted")},
	}
	client := &racingSecretClient{winner: winner}
	key := types.NamespacedName{Namespace: namespace, Name: common.EverestJWTSecretName}

	got, err := getOrCreateSecret(t.Context(), client, key, func() (*corev1.Secret, error) {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: common.EverestJWTSecretName},
			Data:       map[string][]byte{jwtPrivateKeyDataKey: []byte("candidate")},
		}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, winner.Data, got.Data)
}

type racingSecretClient struct {
	winner *corev1.Secret
	gets   int
}

func (c *racingSecretClient) GetSecret(context.Context, types.NamespacedName) (*corev1.Secret, error) {
	c.gets++
	if c.gets == 1 {
		return nil, k8serrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, c.winner.Name)
	}
	return c.winner.DeepCopy(), nil
}

func (c *racingSecretClient) CreateSecret(_ context.Context, secret *corev1.Secret) (*corev1.Secret, error) {
	return nil, k8serrors.NewAlreadyExists(schema.GroupResource{Resource: "secrets"}, secret.Name)
}

func TestEnsureBootstrapSecretsSetsHelmRelease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const namespace = "oe"
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	kube := kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(c)

	_, err := ensureBootstrapSecrets(ctx, kube, namespace, "openeverest")
	require.NoError(t, err)

	jwt := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestJWTSecretName}, jwt))
	assert.Equal(t, "Helm", jwt.Labels["app.kubernetes.io/managed-by"], "the release can adopt the key once server.jwtKey sets it")
	assert.Equal(t, "openeverest", jwt.Annotations["meta.helm.sh/release-name"])
	assert.Equal(t, namespace, jwt.Annotations["meta.helm.sh/release-namespace"])
	accountsSecret := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestAccountsSecretName}, accountsSecret))
	assert.Empty(t, accountsSecret.Labels, "the chart never renders the accounts Secret")
}

func TestEnsureDefaultConfigMaps(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const namespace = "oe"
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	edited := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: common.EverestRBACConfigMapName},
		Data:       map[string]string{"enabled": "true", "policy.csv": "g, alice, role:admin\n"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(edited).Build()
	kube := kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(c)

	require.NoError(t, ensureDefaultConfigMaps(ctx, kube, namespace, "openeverest"))

	rbacCM := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(edited), rbacCM))
	assert.Equal(t, edited.Data, rbacCM.Data, "an existing ConfigMap is left as it is")
	assert.Empty(t, rbacCM.Labels)
	settings := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestSettingsConfigMapName}, settings))
	assert.Empty(t, settings.Data)
	assert.Equal(t, "openeverest", settings.Annotations["meta.helm.sh/release-name"])

	require.NoError(t, c.Delete(ctx, rbacCM))
	require.NoError(t, ensureDefaultConfigMaps(ctx, kube, namespace, ""))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(edited), rbacCM))
	assert.Equal(t, common.DefaultRBACData(), rbacCM.Data, "a missing ConfigMap is created with the defaults")
	assert.Empty(t, rbacCM.Annotations, "outside the chart it gets no Helm metadata")
}

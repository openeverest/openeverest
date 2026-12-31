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
	"crypto/rand"
	"crypto/rsa"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const jwtPrivateKeyDataKey = "id_rsa"

type bootstrapSecretClient interface {
	GetSecret(ctx context.Context, key types.NamespacedName) (*corev1.Secret, error)
	CreateSecret(ctx context.Context, secret *corev1.Secret) (*corev1.Secret, error)
}

func ensureBootstrapSecrets(
	ctx context.Context,
	client bootstrapSecretClient,
	namespace, release string,
) (*rsa.PrivateKey, error) {
	jwtSecret, err := getOrCreateSecret(
		ctx,
		client,
		types.NamespacedName{Namespace: namespace, Name: common.EverestJWTSecretName},
		func() (*corev1.Secret, error) {
			secret, err := kubernetes.NewJWTSecret(namespace)
			if err != nil {
				return nil, err
			}
			// The chart renders it when server.jwtKey is set.
			common.SetHelmRelease(secret, release)
			return secret, nil
		},
	)
	if err != nil {
		return nil, err
	}
	privateKeyPEM, ok := jwtSecret.Data[jwtPrivateKeyDataKey]
	if !ok {
		return nil, fmt.Errorf("secret %s/%s has no %q data", namespace, common.EverestJWTSecretName, jwtPrivateKeyDataKey)
	}
	privateKey, err := session.ParsePrivateKeyPEM(privateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse %s/%s: %w", namespace, common.EverestJWTSecretName, err)
	}

	if err := ensureAccountsSecret(ctx, client, namespace); err != nil {
		return nil, err
	}
	return privateKey, nil
}

// ensureAccountsSecret creates the accounts Secret when it is missing,
// with the admin account only. Its password is the one of the Secret of
// the initial admin password, which the chart renders when
// server.initialAdminPassword is set, or a random one, with which that
// Secret is created first. The accounts Secret holds only its hash.
//
// An existing accounts Secret is left alone, admin account or not, and so
// is the initial password Secret then: the admin may have deleted either.
func ensureAccountsSecret(ctx context.Context, client bootstrapSecretClient, namespace string) error {
	key := types.NamespacedName{Namespace: namespace, Name: common.EverestAccountsSecretName}
	_, err := client.GetSecret(ctx, key)
	if err == nil {
		return nil
	}
	if !k8serrors.IsNotFound(err) {
		return fmt.Errorf("get Secret %s: %w", key, err)
	}

	initial, err := getOrCreateSecret(
		ctx,
		client,
		types.NamespacedName{Namespace: namespace, Name: common.InitialAdminPasswordSecretName},
		func() (*corev1.Secret, error) {
			return kubernetes.NewInitialAdminPasswordSecret(namespace, rand.Text()), nil
		},
	)
	if err != nil {
		return err
	}
	pw := string(initial.Data[common.InitialAdminPasswordKey])
	if pw == "" {
		return fmt.Errorf("secret %s/%s has no %q data", namespace, common.InitialAdminPasswordSecretName, common.InitialAdminPasswordKey)
	}
	hash, err := password.Hash(pw)
	if err != nil {
		return fmt.Errorf("hash the initial admin password: %w", err)
	}
	_, err = getOrCreateSecret(ctx, client, key, func() (*corev1.Secret, error) {
		return kubernetes.NewInitialAccountsSecret(namespace, hash)
	})
	return err
}

func getOrCreateSecret(
	ctx context.Context,
	client bootstrapSecretClient,
	key types.NamespacedName,
	build func() (*corev1.Secret, error),
) (*corev1.Secret, error) {
	secret, err := client.GetSecret(ctx, key)
	if err == nil {
		return secret, nil
	}
	if !k8serrors.IsNotFound(err) {
		return nil, fmt.Errorf("get Secret %s: %w", key, err)
	}

	secret, err = build()
	if err != nil {
		return nil, fmt.Errorf("build Secret %s: %w", key, err)
	}
	created, err := client.CreateSecret(ctx, secret)
	if err == nil {
		return created, nil
	}
	if !k8serrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create Secret %s: %w", key, err)
	}

	created, err = client.GetSecret(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("read persisted Secret %s after concurrent create: %w", key, err)
	}
	return created, nil
}

type bootstrapConfigMapClient interface {
	GetConfigMap(ctx context.Context, key types.NamespacedName) (*corev1.ConfigMap, error)
	CreateConfigMap(ctx context.Context, cm *corev1.ConfigMap) (*corev1.ConfigMap, error)
}

// ensureDefaultConfigMaps creates the RBAC and settings ConfigMaps of
// namespace when they are missing, with the defaults the controller also
// creates: the chart renders them only when values set them, and the
// server reads both at start, whether or not a controller runs. They get
// the ownership metadata of release, so that it adopts them once its values
// set them.
func ensureDefaultConfigMaps(ctx context.Context, client bootstrapConfigMapClient, namespace, release string) error {
	for name, data := range map[string]map[string]string{
		common.EverestRBACConfigMapName:     common.DefaultRBACData(),
		common.EverestSettingsConfigMapName: nil,
	} {
		key := types.NamespacedName{Namespace: namespace, Name: name}
		_, err := client.GetConfigMap(ctx, key)
		if err == nil {
			continue
		}
		if !k8serrors.IsNotFound(err) {
			return fmt.Errorf("get ConfigMap %s: %w", key, err)
		}
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}, Data: data}
		common.SetHelmRelease(cm, release)
		if _, err := client.CreateConfigMap(ctx, cm); err != nil && !k8serrors.IsAlreadyExists(err) {
			return fmt.Errorf("create ConfigMap %s: %w", key, err)
		}
	}
	return nil
}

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
	"crypto/rsa"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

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
	namespace string,
) (*rsa.PrivateKey, error) {
	jwtSecret, err := getOrCreateSecret(
		ctx,
		client,
		types.NamespacedName{Namespace: namespace, Name: common.EverestJWTSecretName},
		func() (*corev1.Secret, error) {
			return kubernetes.NewJWTSecret(namespace)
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

	_, err = getOrCreateSecret(
		ctx,
		client,
		types.NamespacedName{Namespace: namespace, Name: common.EverestAccountsSecretName},
		func() (*corev1.Secret, error) {
			return kubernetes.NewInitialAccountsSecret(namespace)
		},
	)
	if err != nil {
		return nil, err
	}
	return privateKey, nil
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

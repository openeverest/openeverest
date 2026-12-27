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

// Package kubernetes ...
package kubernetes

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
)

const (
	// We set this annotation on the secret to indicate which passwords are stored in plain text.
	insecurePasswordAnnotation = "insecure-password/%s"
	insecurePasswordValueTrue  = "true"
)

// errPasswordHashChanged stops a rehash when the stored hash is no longer
// the one that was verified: the password changed meanwhile.
var errPasswordHashChanged = errors.New("the password hash changed")

type configMapsClient struct {
	k      KubernetesConnector
	l      *zap.SugaredLogger
	hasher password.Hasher
}

// Accounts returns an implementation of the accounts interface that
// manages everest accounts directly via ConfigMaps. It hashes passwords
// in the calling goroutine, without a bound, as the CLI does.
func (k *Kubernetes) Accounts() accounts.Interface {
	return k.AccountsWithHasher(password.Local)
}

// AccountsWithHasher returns the accounts client of Accounts, hashing and
// verifying passwords with hasher, such as the bounded password.Limiter
// of the API server.
func (k *Kubernetes) AccountsWithHasher(hasher password.Hasher) accounts.Interface {
	return &configMapsClient{k: k, l: k.l, hasher: hasher}
}

// NewInitialAccountsSecret returns the everest-accounts Secret for
// namespace, holding only the admin account with a random password. The
// password stays in plain text, marked insecure, until it is changed, so
// that `everestctl accounts initial-admin-password` can print it.
func NewInitialAccountsSecret(namespace string) (*corev1.Secret, error) {
	data, err := yaml.Marshal(map[string]*accounts.Account{
		common.EverestAdminUser: {
			Enabled:       true,
			Capabilities:  []accounts.AccountCapability{accounts.AccountCapabilityLogin},
			PasswordMtime: time.Now().Format(time.RFC3339),
			PasswordHash:  rand.Text(),
		},
	})
	if err != nil {
		return nil, err
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      common.EverestAccountsSecretName,
			Namespace: namespace,
			Annotations: map[string]string{
				fmt.Sprintf(insecurePasswordAnnotation, common.EverestAdminUser): insecurePasswordValueTrue,
			},
		},
		Data: map[string][]byte{common.EverestAccountsFileName: data},
	}, nil
}

// Get returns an account by username.
func (a *configMapsClient) Get(ctx context.Context, username string) (*accounts.Account, error) {
	users, err := a.listAllAccounts(ctx)
	if err != nil {
		return nil, err
	}
	user, found := users[username]
	if !found {
		return nil, accounts.ErrAccountNotFound
	}
	return user, nil
}

// List returns a list of all accounts.
func (a *configMapsClient) List(ctx context.Context) (map[string]*accounts.Account, error) {
	return a.listAllAccounts(ctx)
}

// Create a new user account.
func (a *configMapsClient) Create(ctx context.Context, username, pw string) error {
	if pw == "" {
		return errors.New("password cannot be empty")
	}

	hash, err := a.hasher.Hash(ctx, pw)
	if err != nil {
		return fmt.Errorf("failed to compute hash: %w", err)
	}

	return a.insertOrUpdateAccount(ctx, username, true, func(existing *accounts.Account) (*accounts.Account, error) {
		if existing != nil {
			return nil, accounts.ErrUserAlreadyExists
		}
		return &accounts.Account{
			Enabled:       true,
			Capabilities:  []accounts.AccountCapability{accounts.AccountCapabilityLogin},
			PasswordMtime: time.Now().Format(time.RFC3339),
			PasswordHash:  hash,
		}, nil
	})
}

// SetPassword sets a new password for an existing user account.
func (a *configMapsClient) SetPassword(ctx context.Context, username, newPassword string, secure bool) error {
	return a.insertOrUpdateAccount(ctx, username, secure, func(existing *accounts.Account) (*accounts.Account, error) {
		if existing == nil {
			return nil, accounts.ErrAccountNotFound
		}
		existing.PasswordHash = newPassword
		if secure {
			pwHash, err := a.hasher.Hash(ctx, newPassword)
			if err != nil {
				return nil, err
			}
			existing.PasswordHash = pwHash
		}
		existing.PasswordMtime = time.Now().Format(time.RFC3339)
		return existing, nil
	})
}

// Delete an existing user account specified by username.
func (a *configMapsClient) Delete(ctx context.Context, username string) error {
	return a.updateAccounts(ctx, func(_ *corev1.Secret, users map[string]*accounts.Account) error {
		if _, found := users[username]; !found {
			return accounts.ErrAccountNotFound
		}

		delete(users, username)
		return nil
	})
}

// Verify checks pw against the stored password of username. Every call
// that reads the accounts costs one verification, whoever the user is: an
// unknown user's password is verified against a dummy hash, so the time
// a call takes does not tell which users exist.
//
// A hash that needs a rehash, a legacy one or one computed with weaker
// parameters, is replaced by a hash with the current parameters once pw
// is known to be right; a failure to store it is logged, and Verify still
// succeeds.
func (a *configMapsClient) Verify(ctx context.Context, username, pw string) error {
	secret, err := a.k.GetSecret(ctx, types.NamespacedName{Namespace: a.k.Namespace(), Name: common.EverestAccountsSecretName})
	if err != nil {
		return err
	}

	users := make(map[string]*accounts.Account)
	if err := yaml.Unmarshal(secret.Data[common.EverestAccountsFileName], users); err != nil {
		return err
	}
	user, found := users[username]
	if !found {
		if err := a.verifyDummy(ctx, pw); err != nil {
			return err
		}
		return accounts.ErrAccountNotFound
	}

	// A password marked insecure is stored in plain text.
	if _, insecure := secret.GetAnnotations()[fmt.Sprintf(insecurePasswordAnnotation, username)]; insecure {
		if err := a.verifyDummy(ctx, pw); err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(user.PasswordHash), []byte(pw)) == 0 {
			return accounts.ErrIncorrectPassword
		}
		return nil
	}

	encoded, err := a.phcHash(ctx, user.PasswordHash)
	if err != nil {
		return err
	}
	ok, needsRehash, err := a.hasher.Verify(ctx, encoded, pw)
	if err != nil {
		return fmt.Errorf("verify the password of %s: %w", username, err)
	}
	if !ok {
		return accounts.ErrIncorrectPassword
	}
	if needsRehash {
		a.rehash(ctx, username, user.PasswordHash, pw)
	}
	return nil
}

// IsSecure returns true if the password for the given user is stored as a hash.
func (a *configMapsClient) IsSecure(ctx context.Context, username string) (bool, error) {
	secret, err := a.k.GetSecret(ctx, types.NamespacedName{Namespace: a.k.Namespace(), Name: common.EverestAccountsSecretName})
	if err != nil {
		return false, err
	}
	annotations := secret.GetAnnotations()
	isSecure, found := annotations[fmt.Sprintf(insecurePasswordAnnotation, username)]
	return !found || isSecure != insecurePasswordValueTrue, nil
}

// phcHash returns the PHC string of stored, a stored password hash. A
// legacy hash, salted with the UID of the namespace, is encoded with that
// salt.
func (a *configMapsClient) phcHash(ctx context.Context, stored string) (string, error) {
	if password.IsPHC(stored) {
		return stored, nil
	}
	salt, err := a.legacySalt(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get the salt of a legacy password hash: %w", err)
	}
	return password.EncodeLegacy([]byte(stored), salt), nil
}

// rehash stores a hash of pw with the current parameters for username,
// unless the stored hash is no longer stored, the one pw was verified
// against: the password changed meanwhile, and the change wins.
func (a *configMapsClient) rehash(ctx context.Context, username, stored, pw string) {
	hash, err := a.hasher.Hash(ctx, pw)
	if err == nil {
		err = a.updateAccounts(ctx, func(_ *corev1.Secret, users map[string]*accounts.Account) error {
			user, found := users[username]
			if !found || user.PasswordHash != stored {
				return errPasswordHashChanged
			}
			// The password stays the same, so PasswordMtime does too: a
			// newer one would end the user's sessions.
			user.PasswordHash = hash
			return nil
		})
	}
	if err != nil && !errors.Is(err, errPasswordHashChanged) {
		a.l.Errorw("failed to store the rehashed password", "user", username, "error", err)
	}
}

// verifyDummy verifies pw against the dummy hash, to spend the time a
// verification takes where there is no hash to verify.
func (a *configMapsClient) verifyDummy(ctx context.Context, pw string) error {
	dummy, err := password.DummyHash()
	if err != nil {
		return err
	}
	if _, _, err := a.hasher.Verify(ctx, dummy, pw); err != nil {
		return fmt.Errorf("verify a password: %w", err)
	}
	return nil
}

func (a *configMapsClient) listAllAccounts(ctx context.Context) (map[string]*accounts.Account, error) {
	result := make(map[string]*accounts.Account)
	secret, err := a.k.GetSecret(ctx, types.NamespacedName{Namespace: a.k.Namespace(), Name: common.EverestAccountsSecretName})
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(secret.Data[common.EverestAccountsFileName], result); err != nil {
		return nil, err
	}
	return result, nil
}

func (a *configMapsClient) updateAccounts(
	ctx context.Context,
	mutateFn func(secret *corev1.Secret, accountsMap map[string]*accounts.Account) error,
) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secret, err := a.k.GetSecret(ctx, types.NamespacedName{Namespace: a.k.Namespace(), Name: common.EverestAccountsSecretName})
		if err != nil {
			return err
		}

		accountsMap := make(map[string]*accounts.Account)
		if err := yaml.Unmarshal(secret.Data[common.EverestAccountsFileName], &accountsMap); err != nil {
			return err
		}

		if err := mutateFn(secret, accountsMap); err != nil {
			return err
		}

		data, err := yaml.Marshal(accountsMap)
		if err != nil {
			return err
		}

		if secret.Data == nil {
			secret.Data = make(map[string][]byte)
		}
		secret.Data[common.EverestAccountsFileName] = data

		if _, err := a.k.UpdateSecret(ctx, secret); err != nil {
			return err
		}
		return nil
	})
}

func (a *configMapsClient) insertOrUpdateAccount(
	ctx context.Context,
	username string,
	secure bool,
	mutateFn func(existing *accounts.Account) (*accounts.Account, error),
) error {
	return a.updateAccounts(ctx, func(secret *corev1.Secret, accountsMap map[string]*accounts.Account) error {
		updated, err := mutateFn(accountsMap[username])
		if err != nil {
			return err
		}

		accountsMap[username] = updated

		annotations := secret.GetAnnotations()
		if annotations == nil {
			annotations = make(map[string]string)
		}
		delete(annotations, fmt.Sprintf(insecurePasswordAnnotation, username))
		if !secure {
			annotations[fmt.Sprintf(insecurePasswordAnnotation, username)] = insecurePasswordValueTrue
		}
		secret.SetAnnotations(annotations)
		return nil
	})
}

// legacySalt returns the salt of a legacy password hash: the UID of the
// namespace OpenEverest runs in.
func (a *configMapsClient) legacySalt(ctx context.Context) ([]byte, error) {
	ns, err := a.k.GetNamespace(ctx, types.NamespacedName{Name: a.k.Namespace()})
	if err != nil {
		return nil, err
	}
	return []byte(ns.UID), nil
}

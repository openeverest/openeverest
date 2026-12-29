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
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"
	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
)

// plainTextPasswordAnnotation marks, on the accounts Secret, a user whose
// password is stored in plain text: the initial admin password of v1 and
// of the v2 pre-releases. Nothing writes it any more. Such a password is
// verified once, then stored as a hash and the annotation removed.
const plainTextPasswordAnnotation = "insecure-password/%s"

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

// EncodeAccounts returns the users.yaml of the accounts Secret that holds
// users, by name: the format the CLI writes through kubeconfig and every
// server reads. testdata/formats pins it.
func EncodeAccounts(users map[string]*accounts.Account) ([]byte, error) {
	return yaml.Marshal(users)
}

// DecodeAccounts reads the users.yaml of the accounts Secret, data, into
// the users it holds, by name. Empty data holds none.
func DecodeAccounts(data []byte) (map[string]*accounts.Account, error) {
	var users map[string]*accounts.Account
	if err := yaml.Unmarshal(data, &users); err != nil {
		return nil, err
	}
	if users == nil {
		users = make(map[string]*accounts.Account)
	}
	return users, nil
}

// NewInitialAccountsSecret returns the openeverest-accounts Secret for
// namespace, holding only the admin account with passwordHash, a PHC hash
// of the initial admin password.
func NewInitialAccountsSecret(namespace, passwordHash string) (*corev1.Secret, error) {
	data, err := EncodeAccounts(map[string]*accounts.Account{
		common.EverestAdminUser: {
			Enabled:       true,
			Capabilities:  []accounts.AccountCapability{accounts.AccountCapabilityLogin},
			PasswordMtime: time.Now().Format(time.RFC3339),
			PasswordHash:  passwordHash,
		},
	})
	if err != nil {
		return nil, err
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: common.EverestAccountsSecretName, Namespace: namespace},
		Data:       map[string][]byte{common.EverestAccountsFileName: data},
	}, nil
}

// NewInitialAdminPasswordSecret returns the Secret of namespace that holds
// pw, the initial admin password, so that `openeverest accounts
// initial-admin-password` can print it until the password is changed.
func NewInitialAdminPasswordSecret(namespace, pw string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: common.InitialAdminPasswordSecretName, Namespace: namespace},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{common.InitialAdminPasswordKey: []byte(pw)},
	}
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

	return a.insertOrUpdateAccount(ctx, username, func(existing *accounts.Account) (*accounts.Account, error) {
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

// SetPassword sets a new password for an existing user account. Setting
// the admin password deletes the Secret of the initial admin password,
// which no longer works.
func (a *configMapsClient) SetPassword(ctx context.Context, username, newPassword string) error {
	if newPassword == "" {
		return errors.New("password cannot be empty")
	}
	hash, err := a.hasher.Hash(ctx, newPassword)
	if err != nil {
		return fmt.Errorf("failed to compute hash: %w", err)
	}
	if err := a.insertOrUpdateAccount(ctx, username, func(existing *accounts.Account) (*accounts.Account, error) {
		if existing == nil {
			return nil, accounts.ErrAccountNotFound
		}
		existing.PasswordHash = hash
		existing.PasswordMtime = time.Now().Format(time.RFC3339)
		return existing, nil
	}); err != nil {
		return err
	}
	if username != common.EverestAdminUser {
		return nil
	}
	err = a.k.DeleteSecret(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: common.InitialAdminPasswordSecretName, Namespace: a.k.Namespace()},
	})
	if err != nil && !k8serrors.IsNotFound(err) {
		return fmt.Errorf("the password was changed, but deleting the Secret %s of the initial one failed: %w",
			common.InitialAdminPasswordSecretName, err)
	}
	return nil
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

	users, err := DecodeAccounts(secret.Data[common.EverestAccountsFileName])
	if err != nil {
		return err
	}
	user, found := users[username]
	if !found {
		if err := a.verifyDummy(ctx, pw); err != nil {
			return err
		}
		return accounts.ErrAccountNotFound
	}

	// A legacy password stored in plain text costs a verification too,
	// and is stored as a hash once it is known to be right.
	if _, plainText := secret.GetAnnotations()[fmt.Sprintf(plainTextPasswordAnnotation, username)]; plainText {
		if err := a.verifyDummy(ctx, pw); err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(user.PasswordHash), []byte(pw)) == 0 {
			return accounts.ErrIncorrectPassword
		}
		a.rehash(ctx, username, user.PasswordHash, pw)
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

// InitialAdminPassword returns the initial admin password from its
// Secret, or accounts.ErrNoInitialAdminPassword once the Secret is gone.
func (a *configMapsClient) InitialAdminPassword(ctx context.Context) (string, error) {
	secret, err := a.k.GetSecret(ctx, types.NamespacedName{Namespace: a.k.Namespace(), Name: common.InitialAdminPasswordSecretName})
	if k8serrors.IsNotFound(err) {
		return "", accounts.ErrNoInitialAdminPassword
	}
	if err != nil {
		return "", err
	}
	pw := string(secret.Data[common.InitialAdminPasswordKey])
	if pw == "" {
		return "", fmt.Errorf("the Secret %s has no %s", common.InitialAdminPasswordSecretName, common.InitialAdminPasswordKey)
	}
	return pw, nil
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
// against: the password changed meanwhile, and the change wins. A
// password stored in plain text loses its annotation.
func (a *configMapsClient) rehash(ctx context.Context, username, stored, pw string) {
	hash, err := a.hasher.Hash(ctx, pw)
	if err == nil {
		err = a.updateAccounts(ctx, func(secret *corev1.Secret, users map[string]*accounts.Account) error {
			user, found := users[username]
			if !found || user.PasswordHash != stored {
				return errPasswordHashChanged
			}
			// The password stays the same, so PasswordMtime does too: a
			// newer one would end the user's sessions.
			user.PasswordHash = hash
			removePlainTextAnnotation(secret, username)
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
	secret, err := a.k.GetSecret(ctx, types.NamespacedName{Namespace: a.k.Namespace(), Name: common.EverestAccountsSecretName})
	if err != nil {
		return nil, err
	}
	return DecodeAccounts(secret.Data[common.EverestAccountsFileName])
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

		accountsMap, err := DecodeAccounts(secret.Data[common.EverestAccountsFileName])
		if err != nil {
			return err
		}

		if err := mutateFn(secret, accountsMap); err != nil {
			return err
		}

		data, err := EncodeAccounts(accountsMap)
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

// insertOrUpdateAccount writes the account mutateFn returns for username,
// with a hash of its password: an annotation that marked its password as
// plain text goes.
func (a *configMapsClient) insertOrUpdateAccount(
	ctx context.Context,
	username string,
	mutateFn func(existing *accounts.Account) (*accounts.Account, error),
) error {
	return a.updateAccounts(ctx, func(secret *corev1.Secret, accountsMap map[string]*accounts.Account) error {
		updated, err := mutateFn(accountsMap[username])
		if err != nil {
			return err
		}

		accountsMap[username] = updated
		removePlainTextAnnotation(secret, username)
		return nil
	})
}

// removePlainTextAnnotation removes from secret the annotation that marks
// the password of username as plain text.
func removePlainTextAnnotation(secret *corev1.Secret, username string) {
	delete(secret.Annotations, fmt.Sprintf(plainTextPasswordAnnotation, username))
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

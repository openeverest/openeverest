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

package controller

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// StorageSettings is a BackupStorage as the package of its class decodes it.
type StorageSettings struct {
	// Class is the name of the BackupStorageClass of the storage.
	Class string
	// Bucket and Prefix are its object store location, empty when it has
	// none.
	Bucket, Prefix string
	// Parameters is its spec.parameters, as JSON, nil when unset.
	Parameters []byte
	// AuthMode is its spec.authentication.mode.
	AuthMode string
	// Credentials is the data of its credentials Secret, nil for a mode
	// without one.
	Credentials map[string][]byte
}

// ReadBackupStorage returns the settings of a BackupStorage, reading its
// credentials Secret with c. Context.BackupStorageSettings does the same
// within a reconcile; this is for code outside one, such as an importer.
func ReadBackupStorage(ctx context.Context, c client.Client, storage *backupv1alpha1.BackupStorage) (StorageSettings, error) {
	if storage == nil {
		return StorageSettings{}, errors.New("nil BackupStorage")
	}
	settings := StorageSettings{
		Class:    storage.Spec.BackupStorageClassRef.Name,
		AuthMode: storage.Spec.Authentication.Mode,
	}
	if store := storage.Spec.Location.ObjectStore; store != nil {
		settings.Bucket, settings.Prefix = store.Bucket, store.Prefix
	}
	if storage.Spec.Parameters != nil {
		settings.Parameters = storage.Spec.Parameters.Raw
	}
	if ref := storage.Spec.Authentication.CredentialsSecretRef; ref != nil {
		secret := &corev1.Secret{}
		if err := c.Get(ctx, client.ObjectKey{Namespace: storage.Namespace, Name: ref.Name}, secret); err != nil {
			return StorageSettings{}, fmt.Errorf("get credentials secret %q: %w", ref.Name, err)
		}
		settings.Credentials = secret.Data
	}
	return settings, nil
}

// BackupStorageTLSConfig returns the TLS client configuration of a
// storage's spec.tls: its CA bundle, read with c, or no verification.
func BackupStorageTLSConfig(ctx context.Context, c client.Client, storage *backupv1alpha1.BackupStorage) (*tls.Config, error) {
	return storageTLSConfig(ctx, c, storage)
}

// storageTLSConfig returns the TLS client configuration of a storage's
// spec.tls: its CA bundle, or no verification.
func storageTLSConfig(ctx context.Context, c client.Client, storage *backupv1alpha1.BackupStorage) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	t := storage.Spec.TLS
	switch {
	case t == nil:
	case t.InsecureSkipVerify:
		cfg.InsecureSkipVerify = true
	case t.CA != nil && t.CA.SecretKeyRef != nil:
		ref := t.CA.SecretKeyRef
		secret := &corev1.Secret{}
		if err := c.Get(ctx, client.ObjectKey{Namespace: storage.Namespace, Name: ref.Name}, secret); err != nil {
			return nil, fmt.Errorf("get CA secret %q: %w", ref.Name, err)
		}
		pool, err := common.ParseCABundle(secret.Data[ref.Key])
		if err != nil {
			return nil, fmt.Errorf("CA secret %q key %q: %w", ref.Name, ref.Key, err)
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

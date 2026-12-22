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

package inventory

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// PMMClient is how v1 set up the PMM client of a monitored database, from
// its Percona custom resource and the Secret v1 writes the client's
// credentials to.
//
// v1 1.17 and 1.18 don't record the version of the PMM server of a
// MonitoringConfig created through their API or UI, so this is what tells
// a database set up for PMM 2 from one set up for PMM 3: v1 writes a PMM 2
// API key or a PMM 3 token, under a key of its own for each, and a PMM 2 or
// a PMM 3 client image, after the version it knows.
type PMMClient struct {
	// Image is the spec.pmm.image of the Percona custom resource.
	Image string `json:"image,omitempty"`
	// Secret is the Secret with the client's credentials: spec.secretsName
	// (PXC), spec.secrets.users (PSMDB) or spec.pmm.secret (PostgreSQL) of
	// the Percona custom resource. It is empty if the resource names none.
	Secret string `json:"secret,omitempty"`
	// SecretFound is whether the Secret exists.
	SecretFound bool `json:"secretFound"`
	// TokenKey is the key of the PMM 3 token, e.g. PMM_SERVER_TOKEN, if
	// the Secret has it.
	TokenKey string `json:"tokenKey,omitempty"`
	// APIKeyKey is the key of the PMM 2 API key, e.g. PMM_SERVER_KEY, if
	// the Secret has it.
	APIKeyKey string `json:"apiKeyKey,omitempty"`
}

// PMMKeys are the keys v1 writes the credentials of a PMM client under, in
// its Secret: one for a PMM 3 token, another for a PMM 2 API key.
type PMMKeys struct {
	Token  string
	APIKey string
}

// PMMKeys returns the PMMKeys of e, after pmmServerKeys of v1's
// api/everest/v1alpha1/monitoringconfig_types.go. It returns false for an
// unknown engine.
//
//nolint:gosec // the names of the keys, not credentials
func (e Engine) PMMKeys() (PMMKeys, bool) {
	switch e {
	case EnginePXC:
		return PMMKeys{Token: "pmmservertoken", APIKey: "pmmserverkey"}, true
	case EnginePSMDB:
		return PMMKeys{Token: "PMM_SERVER_TOKEN", APIKey: "PMM_SERVER_API_KEY"}, true
	case EnginePostgreSQL:
		return PMMKeys{Token: "PMM_SERVER_TOKEN", APIKey: "PMM_SERVER_KEY"}, true
	default:
		return PMMKeys{}, false
	}
}

// pmmSecretPath returns the field of the Percona custom resource of e that
// names the Secret of the PMM client.
func (e Engine) pmmSecretPath() string {
	switch e {
	case EnginePXC:
		return "spec.secretsName"
	case EnginePSMDB:
		return "spec.secrets.users"
	case EnginePostgreSQL:
		return "spec.pmm.secret"
	default:
		return ""
	}
}

// pmmClient reads the PMM client of db, a monitored database with its
// Percona custom resource. It records only which keys the Secret has, never
// their values.
func pmmClient(ctx context.Context, c client.Reader, db *Database) (*PMMClient, error) {
	keys, ok := db.Engine.PMMKeys()
	if !ok || db.Percona == nil {
		return nil, nil //nolint:nilnil // no PMM client to read
	}
	cr := db.Percona.Object
	pmm := &PMMClient{}
	pmm.Image, _, _ = unstructured.NestedString(cr.Object, "spec", "pmm", "image")
	pmm.Secret, _, _ = unstructured.NestedString(cr.Object, strings.Split(db.Engine.pmmSecretPath(), ".")...)
	if pmm.Secret == "" {
		return pmm, nil
	}
	var s corev1.Secret
	err := c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: pmm.Secret}, &s)
	if apierrors.IsNotFound(err) {
		return pmm, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get Secret %s/%s, of the PMM credentials of %s: %w", db.Namespace, pmm.Secret, db.Key(), err)
	}
	pmm.SecretFound = true
	if _, ok := s.Data[keys.Token]; ok {
		pmm.TokenKey = keys.Token
	}
	if _, ok := s.Data[keys.APIKey]; ok {
		pmm.APIKeyKey = keys.APIKey
	}
	return pmm, nil
}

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

// Package plugintoken mints and inspects credentials plugin backends use to
// call the OpenEverest API.
package plugintoken

import (
	"crypto/cipher"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	extensionsv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const (
	// SubjectPrefix starts every plugin principal subject.
	SubjectPrefix = "plugin:"

	// PrincipalTypeClaim names the signed claim that identifies non-user
	// principals. A token without it is a user token.
	PrincipalTypeClaim = session.PrincipalTypeClaim
	// PrincipalTypeDelegated is a plugin acting for a user.
	PrincipalTypeDelegated = session.PrincipalTypeDelegated
	// PrincipalTypePlugin is an autonomous plugin workload.
	PrincipalTypePlugin = session.PrincipalTypePlugin
)

// Permission describes a single verb+resource pair a plugin may exercise.
type Permission struct {
	Verb     string `json:"verb"`
	Resource string `json:"resource"`
}

// PluginRef identifies a Plugin as an API principal.
type PluginRef struct {
	Cluster string
	Name    string
	UID     string
}

// Subject returns the canonical principal subject for r.
func (r PluginRef) Subject() string {
	return SubjectPrefix + r.Cluster + "/" + r.Name
}

func (r PluginRef) valid() bool {
	return r.Cluster != "" && r.UID != "" && !strings.Contains(r.Cluster, "/") &&
		extensionsv1alpha1.IsValidPluginName(r.Name)
}

// ParsePluginSubject parses a canonical plugin principal subject.
func ParsePluginSubject(subject string) (string, string, bool) {
	ref, ok := strings.CutPrefix(subject, SubjectPrefix)
	if !ok {
		return "", "", false
	}
	cluster, name, ok := strings.Cut(ref, "/")
	if !ok || cluster == "" || !extensionsv1alpha1.IsValidPluginName(name) {
		return "", "", false
	}
	return cluster, name, true
}

// Service mints and inspects plugin credentials.
type Service struct {
	signingKey *rsa.PrivateKey

	// The groups-sealing cipher of delegated user tokens, derived lazily.
	aeadOnce sync.Once
	aead     cipher.AEAD
	aeadErr  error
}

// NewService creates a token service using the Everest JWT private key.
func NewService() (*Service, error) {
	pemBytes, err := os.ReadFile(common.EverestJWTPrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("read JWT private key: %w", err)
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("failed to decode PEM block from private key")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	return &Service{signingKey: key}, nil
}

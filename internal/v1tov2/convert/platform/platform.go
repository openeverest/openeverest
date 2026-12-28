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

// Package platform converts the platform state OpenEverest v1 keeps in its
// system namespace into what v2 reads there, under the same names: the
// accounts, the key sessions are signed with, the sessions users logged
// out of and the server's TLS certificate, copied as they are; the
// settings, copied as they are; and the RBAC policy, translated to v2's
// resources and objects.
//
// v2 must run in everest-system, the very same namespace object v1 ran
// in: v1 hashes account passwords with the UID of everest-system as the
// salt, wherever it runs, and v2 with the UID of the namespace it runs in,
// so in a namespace created again, or another one, no password verifies.
//
// v1's objects of the same names are still there when v2 is installed:
// v1's chart marks them helm.sh/resource-policy: keep, so removing v1's
// release leaves them. The results replace them, by a Get and an Update
// that also drops v1's Helm ownership metadata, before the v2 chart is
// installed, so the server starts with them. The chart renders the
// accounts, JWT, settings, RBAC and server TLS objects on install only,
// and Helm refuses to install over an object it doesn't own, or adopts one
// it owns and writes the chart's values into it: a new JWT key and TLS
// certificate, the RBAC policy and settings of the chart's values. Only
// the accounts are looked up and kept. So the results carry none of Helm's
// ownership metadata, and the install must leave them out of the release.
// Whatever isn't there by then, v2 creates with its defaults: the server
// creates the JWT and accounts Secrets when it starts, and the controller
// the RBAC ConfigMap, with RBAC off, and the settings ConfigMap.
//
// It converts in memory only. It never writes to a cluster, and never puts
// the value of a Secret in a note or an error.
package platform

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

const (
	// SystemNamespace is the namespace v1 salts account passwords with,
	// whatever namespace it runs in, and so the one v2 must run in.
	SystemNamespace = "everest-system"
	// JWTKeyFile is the key of the JWT Secret that holds the private key
	// sessions are signed with.
	JWTKeyFile = "id_rsa"
	// PolicyKey is the key of the RBAC ConfigMap that holds the policy.
	PolicyKey = "policy.csv"
	// EnabledKey is the key of the RBAC ConfigMap that switches RBAC on
	// when it is "true".
	EnabledKey = "enabled"
	// DefaultServerTLSSecretName is the name of the server's TLS Secret
	// when v1's chart's server.tls.secret.name isn't set.
	DefaultServerTLSSecretName = "everest-server-tls"
	// DefaultServerServiceName is the name of the server's Service when
	// v1's chart's server.service.name isn't set.
	DefaultServerServiceName = "everest"

	// V1AccountsSecretName is the name of v1's accounts Secret in its
	// system namespace; v2 names its own openeverest-accounts.
	V1AccountsSecretName = "everest-accounts"
	// V1JWTSecretName is the name of v1's JWT key Secret.
	V1JWTSecretName = "everest-jwt"
	// V1BlocklistSecretName is the name of v1's session blocklist Secret.
	V1BlocklistSecretName = "everest-blocklist"
	// V1RBACConfigMapName is the name of v1's RBAC policy ConfigMap.
	V1RBACConfigMapName = "everest-rbac"
	// V1SettingsConfigMapName is the name of v1's settings ConfigMap.
	V1SettingsConfigMapName = "everest-settings"

	// resourcePolicyAnnotation tells Helm to keep an object when the
	// release that created it no longer renders it. v2's chart sets it on
	// the objects this package produces.
	resourcePolicyAnnotation = "helm.sh/resource-policy"
	resourcePolicyKeep       = "keep"
	// certManagerCertificateAnnotation names, on a Secret cert-manager
	// issues, the Certificate it is issued for.
	certManagerCertificateAnnotation = "cert-manager.io/certificate-name"
	// insecurePasswordAnnotationPrefix marks, on the accounts Secret, the
	// users whose password is still the generated one, stored in plain
	// text. v2 verifies such a password once, then stores a hash of it and
	// removes the annotation.
	insecurePasswordAnnotationPrefix = "insecure-password/"
)

// Note is something the conversion didn't carry over, or changed.
type Note struct {
	// Object is the kind and namespace/name of the v1 object.
	Object string `json:"object"`
	// Field is the JSON path of the field, empty if the note isn't about
	// one field.
	Field string `json:"field,omitempty"`
	// Message says what and why.
	Message string `json:"message"`
}

// Input is the platform state of v1, as read from its system namespace.
// An object v1 doesn't have is nil, and nothing is produced for it.
type Input struct {
	// Namespace is the system namespace v1 runs in, which v2 must be
	// installed in too. It must be SystemNamespace.
	Namespace string
	// Accounts is the Secret everest-accounts: the built-in users and
	// their password hashes.
	Accounts *corev1.Secret
	// JWT is the Secret everest-jwt: the key sessions are signed with.
	JWT *corev1.Secret
	// Blocklist is the Secret everest-blocklist: the sessions users
	// logged out of, which must stay revoked as the key stays the same.
	Blocklist *corev1.Secret
	// Settings is the ConfigMap everest-settings, with the OIDC
	// configuration.
	Settings *corev1.ConfigMap
	// RBAC is the ConfigMap everest-rbac.
	RBAC *corev1.ConfigMap
	// ServerTLS is the Secret the server's certificate is in, named by
	// v1's server.tls.secret.name, DefaultServerTLSSecretName by default;
	// nil when v1 serves plain HTTP.
	ServerTLS *corev1.Secret
	// Providers names the v2 Provider that takes over each v1 engine. The
	// rules on database-engines that name engines become rules on these
	// Providers; a rule on an engine without one is dropped.
	Providers map[inventory.Engine]string
}

// Result is the platform state to write in v2's system namespace before
// the v2 chart is installed, so the server finds it when it starts. Each
// object replaces v1's object of the same name, which v1's chart keeps.
type Result struct {
	// Secrets are the Secrets to write, sorted by name. They hold
	// credentials, so they are never part of a report.
	Secrets []*corev1.Secret `json:"-"`
	// ConfigMaps are the ConfigMaps to write, sorted by name.
	ConfigMaps []*corev1.ConfigMap `json:"configMaps"`
	// Dropped are the v1 settings v2 won't keep.
	Dropped []Note `json:"dropped,omitempty"`
	// Changed are the values the conversion transformed in a way the user
	// should know about.
	Changed []Note `json:"changed,omitempty"`
}

// Convert converts the platform state of v1 for v2. It fails on input it
// can't convert at all, such as an RBAC policy v1 itself rejects, and when
// the translated RBAC policy doesn't pass v2's own validation.
func Convert(ctx context.Context, in Input) (*Result, error) {
	if in.Namespace != SystemNamespace {
		return nil, fmt.Errorf("the system namespace is %q, not %s: v1 hashes passwords with the UID of %s wherever it runs,"+
			" so v2 must run in %s", in.Namespace, SystemNamespace, SystemNamespace, SystemNamespace,
		)
	}
	res := &Result{}

	secrets := []struct {
		name     string
		in       *corev1.Secret
		required string
	}{
		{name: V1AccountsSecretName, in: in.Accounts, required: common.EverestAccountsFileName},
		{name: V1BlocklistSecretName, in: in.Blocklist},
		{name: V1JWTSecretName, in: in.JWT, required: JWTKeyFile},
	}
	for _, s := range secrets {
		if s.in == nil {
			continue
		}
		if err := checkSource(in.Namespace, s.name, "Secret", s.in.ObjectMeta); err != nil {
			return nil, err
		}
		if _, ok := s.in.Data[s.required]; s.required != "" && !ok {
			return nil, fmt.Errorf("the Secret %s/%s has no key %s", in.Namespace, s.name, s.required)
		}
		res.Secrets = append(res.Secrets, copySecret(in.Namespace, s.in))
	}
	if in.ServerTLS != nil {
		if err := convertServerTLS(in.Namespace, in.ServerTLS, res); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(res.Secrets, func(a, b *corev1.Secret) int { return strings.Compare(a.Name, b.Name) })

	if in.RBAC != nil {
		if err := checkSource(in.Namespace, V1RBACConfigMapName, "ConfigMap", in.RBAC.ObjectMeta); err != nil {
			return nil, err
		}
		cm, err := convertRBAC(ctx, in, res)
		if err != nil {
			return nil, err
		}
		res.ConfigMaps = append(res.ConfigMaps, cm)
	}
	if in.Settings != nil {
		if err := checkSource(in.Namespace, V1SettingsConfigMapName, "ConfigMap", in.Settings.ObjectMeta); err != nil {
			return nil, err
		}
		cm := newConfigMap(in.Namespace, V1SettingsConfigMapName)
		cm.Data = maps.Clone(in.Settings.Data)
		cm.BinaryData = cloneBytes(in.Settings.BinaryData)
		res.ConfigMaps = append(res.ConfigMaps, cm)
	}
	return res, nil
}

// convertServerTLS adds to res the copy of the server's TLS Secret s,
// unless cert-manager issues it, and notes how to install v2 for it.
func convertServerTLS(namespace string, s *corev1.Secret, res *Result) error {
	if err := checkSource(namespace, s.Name, "Secret", s.ObjectMeta); err != nil {
		return err
	}
	for _, key := range []string{corev1.TLSCertKey, corev1.TLSPrivateKeyKey} {
		if _, ok := s.Data[key]; !ok {
			return fmt.Errorf("the Secret %s/%s has no key %s", namespace, s.Name, key)
		}
	}
	object := "Secret " + namespace + "/" + s.Name
	if certificate := s.Annotations[certManagerCertificateAnnotation]; certificate != "" {
		res.Changed = append(res.Changed, Note{Object: object, Message: fmt.Sprintf(
			"cert-manager issues it for the Certificate %s, so it is left as it is: install v2 with server.tls.enabled=true,"+
				" server.tls.secret.name=%s and server.tls.certificate.create=true, with v1's server.tls.certificate values",
			certificate, s.Name,
		)})
		return nil
	}
	res.Changed = append(res.Changed, Note{Object: object, Message: fmt.Sprintf(
		"v1 serves HTTPS with it: install v2 with server.tls.enabled=true and server.tls.secret.name=%s, and leave the Secret out of the release",
		s.Name,
	)})
	res.Secrets = append(res.Secrets, copySecret(namespace, s))
	return nil
}

// checkSource rejects an object other than the one the Input field is
// for: v2 reads each object by name, in the namespace it runs in.
func checkSource(namespace, name, kind string, meta metav1.ObjectMeta) error {
	if meta.Name != name {
		return fmt.Errorf("got %s %q as %s", kind, meta.Name, name)
	}
	if meta.Namespace != "" && meta.Namespace != namespace {
		return fmt.Errorf("%s %s is in namespace %s, not in the system namespace %s: v2 must run in the namespace v1 runs in",
			kind, name, meta.Namespace, namespace,
		)
	}
	return nil
}

// copySecret returns a copy of s for v2: its type and data and, on the
// accounts Secret, the annotations that mark the users whose password is
// still the generated one. Helm's ownership metadata is left out, so a v2
// install can't adopt the Secret and render new values into it.
func copySecret(namespace string, s *corev1.Secret) *corev1.Secret {
	out := &corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        s.Name,
			Namespace:   namespace,
			Annotations: map[string]string{resourcePolicyAnnotation: resourcePolicyKeep},
		},
		Type: s.Type,
		Data: cloneBytes(s.Data),
	}
	if s.Name == V1AccountsSecretName {
		for k, v := range s.Annotations {
			if strings.HasPrefix(k, insecurePasswordAnnotationPrefix) {
				out.Annotations[k] = v
			}
		}
	}
	return out
}

// newConfigMap returns an empty ConfigMap for v2, without Helm's ownership
// metadata, like copySecret.
func newConfigMap(namespace, name string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   namespace,
			Annotations: map[string]string{resourcePolicyAnnotation: resourcePolicyKeep},
		},
	}
}

func cloneBytes(in map[string][]byte) map[string][]byte {
	if in == nil {
		return nil
	}
	out := make(map[string][]byte, len(in))
	for k, v := range in {
		out[k] = bytes.Clone(v)
	}
	return out
}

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
// system namespace into what v2 reads there, under v2's names (see
// internal/v1tov2/names): the accounts, with each password hash wrapped so
// that it verifies wherever it is stored, and admin's generated password
// apart; the settings, copied as they are; and the RBAC policy, translated
// to v2's resources and objects. The key sessions are signed with and the
// sessions users logged out of aren't carried over: v2 signs with a key of
// its own, so every user logs in once more. The server's TLS certificate
// keeps v1's name, and is handed over in place.
//
// v2 must run in everest-system, the very same namespace object v1 ran
// in: the server's Service and Ingresses are there, and keep their
// addresses only there. v1 salted account passwords with the UID of
// everest-system; the wrapped hashes carry that salt, so they don't bind
// v2 to the namespace.
//
// v1's objects are left as they are, for rollback, until finalize deletes
// them. The results are new objects, written before the v2 chart is
// installed, so the server starts with them. The chart renders the JWT
// key, the settings and the RBAC objects on install only, and Helm refuses
// to install over an object it doesn't own: the results carry none of
// Helm's ownership metadata, and the install must leave them out of the
// release. Whatever isn't there by then, v2 creates with its defaults: the
// chart the JWT key, the settings and the RBAC ConfigMap, with RBAC off, and
// the server the accounts, with a generated admin password, when it starts.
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

	"gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

const (
	// SystemNamespace is the namespace v1 runs in and a migrated v2 must
	// run in, where the server's Service and Ingresses are.
	SystemNamespace = names.SystemNamespaceName
	// JWTKeyFile is the key of the JWT Secret that holds the private key
	// sessions are signed with.
	JWTKeyFile = "id_rsa"
	// PolicyKey is the key of the RBAC ConfigMap that holds the policy.
	PolicyKey = "policy.csv"
	// EnabledKey is the key of the RBAC ConfigMap that switches RBAC on
	// when it is "true".
	EnabledKey = "enabled"

	// resourcePolicyAnnotation tells Helm to keep an object when the
	// release that created it no longer renders it. v2's chart sets it on
	// the objects this package produces.
	resourcePolicyAnnotation = "helm.sh/resource-policy"
	resourcePolicyKeep       = "keep"
	// certManagerCertificateAnnotation names, on a Secret cert-manager
	// issues, the Certificate it is issued for.
	certManagerCertificateAnnotation = "cert-manager.io/certificate-name"
	// insecurePasswordAnnotationPrefix marks, on v1's accounts Secret, the
	// users whose password is still the generated one, stored in plain
	// text.
	insecurePasswordAnnotationPrefix = inventory.InsecurePasswordAnnotationPrefix
	// adminUser is the user whose generated password v2 keeps in the
	// initial admin password Secret.
	adminUser = "admin"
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
	// NamespaceUID is the UID of the system namespace, which v1 salted
	// every password hash with. It is needed when Accounts has a hash.
	NamespaceUID types.UID
	// Accounts is the Secret everest-accounts: the built-in users and
	// their password hashes.
	Accounts *corev1.Secret
	// JWT is the Secret everest-jwt: the key v1 signs sessions with,
	// which v2 doesn't take over.
	JWT *corev1.Secret
	// Blocklist is the Secret everest-blocklist: the sessions users
	// logged out of, signed with v1's key, which v2 doesn't take over.
	Blocklist *corev1.Secret
	// Settings is the ConfigMap everest-settings, with the OIDC
	// configuration.
	Settings *corev1.ConfigMap
	// RBAC is the ConfigMap everest-rbac.
	RBAC *corev1.ConfigMap
	// ServerTLS is the Secret the server's certificate is in, named by
	// v1's server.tls.secret.name, names.DefaultServerTLSSecret by default;
	// nil when v1 serves plain HTTP.
	ServerTLS *corev1.Secret
	// Providers names the v2 Provider that takes over each v1 engine. The
	// rules on database-engines that name engines become rules on these
	// Providers; a rule on an engine without one is dropped.
	Providers map[inventory.Engine]string
}

// Result is the platform state to write in v2's system namespace before
// the v2 chart is installed, so the server finds it when it starts. The
// objects are new, under v2's names, but the server's TLS Secret, which
// keeps v1's.
type Result struct {
	// Secrets are the Secrets to write, sorted by name: the accounts, the
	// initial admin password while admin's is the generated one, and the
	// server's TLS Secret. They hold credentials, so they are never part
	// of a report.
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
		return nil, fmt.Errorf("the system namespace is %q, not %s: v2 must run in %s, where the server's Service and Ingresses are,"+
			" for them to keep their addresses", in.Namespace, SystemNamespace, SystemNamespace,
		)
	}
	res := &Result{}

	if in.Accounts != nil {
		if err := checkSource(in.Namespace, names.V1(names.Accounts), "Secret", in.Accounts.ObjectMeta); err != nil {
			return nil, err
		}
		secrets, err := Accounts(in.Namespace, in.NamespaceUID, in.Accounts)
		if err != nil {
			return nil, err
		}
		res.Secrets = append(res.Secrets, secrets...)
	}
	for _, s := range []struct {
		id names.ID
		in *corev1.Secret
	}{{names.JWT, in.JWT}, {names.Blocklist, in.Blocklist}} {
		if s.in == nil {
			continue
		}
		if err := checkSource(in.Namespace, names.V1(s.id), "Secret", s.in.ObjectMeta); err != nil {
			return nil, err
		}
	}
	if in.JWT != nil {
		res.Changed = append(res.Changed, Note{
			Object:  "Secret " + in.Namespace + "/" + names.V1(names.JWT),
			Message: "not carried over: v2 signs sessions with a key of its own, so every user, admin included, logs in once more after switch",
		})
	}
	if in.ServerTLS != nil {
		if err := convertServerTLS(in.Namespace, in.ServerTLS, res); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(res.Secrets, func(a, b *corev1.Secret) int { return strings.Compare(a.Name, b.Name) })

	if in.RBAC != nil {
		if err := checkSource(in.Namespace, names.V1(names.RBAC), "ConfigMap", in.RBAC.ObjectMeta); err != nil {
			return nil, err
		}
		cm, err := convertRBAC(ctx, in, res)
		if err != nil {
			return nil, err
		}
		res.ConfigMaps = append(res.ConfigMaps, cm)
	}
	if in.Settings != nil {
		if err := checkSource(in.Namespace, names.V1(names.Settings), "ConfigMap", in.Settings.ObjectMeta); err != nil {
			return nil, err
		}
		cm := newConfigMap(in.Namespace, names.V2(names.Settings))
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

// copySecret returns a copy of s for v2: its type and data. Helm's
// ownership metadata is left out, so a v2 install can't adopt the Secret
// and render new values into it.
func copySecret(namespace string, s *corev1.Secret) *corev1.Secret {
	out := newSecret(namespace, s.Name)
	out.Type, out.Data = s.Type, cloneBytes(s.Data)
	return out
}

// newSecret returns an empty Secret for v2, without Helm's ownership
// metadata, like newConfigMap.
func newSecret(namespace, name string) *corev1.Secret {
	return &corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   namespace,
			Annotations: map[string]string{resourcePolicyAnnotation: resourcePolicyKeep},
		},
		Type: corev1.SecretTypeOpaque,
	}
}

// Accounts converts s, v1's accounts Secret, to v2's, under v2's name, in
// namespace, whose UID uid v1 salted the password hashes with. v1 stores
// the raw PBKDF2 key of each password; v2 stores a PHC string, which
// carries its salt and so verifies wherever it is stored, and which the
// server rehashes with its current parameters at the user's next login.
// A password v1 still stores in plain text, marked
// insecure-password/<user>, is hashed instead, so that v2's accounts hold
// no plain text; admin's is also returned in v2's initial admin password
// Secret, where v2 keeps the generated password until it is changed. The
// users keep their other fields, password change time included, so their
// sessions are as old as in v1. The Secrets are sorted by name.
func Accounts(namespace string, uid types.UID, s *corev1.Secret) ([]*corev1.Secret, error) {
	object := "the Secret " + namespace + "/" + s.Name
	raw, ok := s.Data[common.EverestAccountsFileName]
	if !ok {
		return nil, fmt.Errorf("%s has no key %s", object, common.EverestAccountsFileName)
	}
	users := make(map[string]*accounts.Account)
	if err := yaml.Unmarshal(raw, users); err != nil {
		return nil, fmt.Errorf("read the users of %s: %w", object, err)
	}
	initial := ""
	for _, name := range slices.Sorted(maps.Keys(users)) {
		u := users[name]
		if u == nil || u.PasswordHash == "" {
			continue
		}
		if _, plain := s.Annotations[insecurePasswordAnnotationPrefix+name]; plain {
			if name == adminUser {
				initial = u.PasswordHash
			}
			hash, err := password.Hash(u.PasswordHash)
			if err != nil {
				return nil, fmt.Errorf("hash the password of %s: %w", name, err)
			}
			u.PasswordHash = hash
			continue
		}
		if password.IsPHC(u.PasswordHash) {
			continue
		}
		if uid == "" {
			return nil, fmt.Errorf("the UID of the namespace %s, which v1 salted the password of %s with, is unknown", namespace, name)
		}
		u.PasswordHash = password.EncodeLegacy([]byte(u.PasswordHash), []byte(uid))
	}
	data, err := yaml.Marshal(users)
	if err != nil {
		return nil, fmt.Errorf("write the users of %s: %w", object, err)
	}
	out := newSecret(namespace, names.V2(names.Accounts))
	out.Data = map[string][]byte{common.EverestAccountsFileName: data}
	secrets := []*corev1.Secret{out}
	if initial != "" {
		pw := newSecret(namespace, names.V2(names.InitialAdminPassword))
		pw.Data = map[string][]byte{common.InitialAdminPasswordKey: []byte(initial)}
		secrets = append(secrets, pw)
	}
	slices.SortFunc(secrets, func(a, b *corev1.Secret) int { return strings.Compare(a.Name, b.Name) })
	return secrets, nil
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

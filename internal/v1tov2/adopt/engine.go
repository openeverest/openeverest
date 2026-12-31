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

package adopt

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

// pgClusterLabel is the label the PostgreSQL operator puts on everything of
// a cluster.
const pgClusterLabel = "postgres-operator.crunchydata.com/cluster"

// selector returns the labels of the pods, PVCs and StatefulSets of the
// cluster name of engine e.
func selector(e inventory.Engine, name string) client.MatchingLabels {
	if e == inventory.EnginePostgreSQL {
		return client.MatchingLabels{pgClusterLabel: name}
	}
	return client.MatchingLabels{"app.kubernetes.io/instance": name}
}

// crGVK returns the kind of the Percona custom resource of d.
func (d *Database) crGVK() (schema.GroupVersionKind, error) {
	gvk, ok := d.Engine().PerconaGVK()
	if !ok {
		return schema.GroupVersionKind{}, fmt.Errorf("%s: unknown engine %q", d.Key(), d.Plan.Engine)
	}
	return gvk, nil
}

// cr returns the Percona custom resource of d.
func (d *Database) cr(ctx context.Context, c client.Reader) (*unstructured.Unstructured, error) {
	gvk, err := d.crGVK()
	if err != nil {
		return nil, err
	}
	cr, err := kube.Get(ctx, c, gvk, d.Plan.Namespace, d.Plan.Name)
	if err != nil {
		return nil, fmt.Errorf("read the %s %s: %w", gvk.Kind, d.Key(), err)
	}
	return cr, nil
}

// usersSecret returns the name of the Secret of the cluster cr of d that
// holds its system users, and the PMM token: empty for PostgreSQL, whose
// users each have a Secret.
func (d *Database) usersSecret(cr *unstructured.Unstructured) string {
	var s string
	switch d.Engine() {
	case inventory.EnginePXC:
		s, _, _ = unstructured.NestedString(cr.Object, "spec", "secretsName")
	case inventory.EnginePSMDB:
		s, _, _ = unstructured.NestedString(cr.Object, "spec", "secrets", "users")
	case inventory.EnginePostgreSQL:
		return ""
	}
	return cmp.Or(s, d.Plan.Name+"-secrets")
}

// credentialSecrets returns the names of the Secrets that hold the
// credentials and the keys of the cluster cr of d: those its custom resource
// names, with the operator's defaults, the PostgreSQL users' Secrets, and
// the Secrets adopt copies.
func (d *Database) credentialSecrets(ctx context.Context, c client.Reader, cr *unstructured.Unstructured) ([]string, error) {
	name := d.Plan.Name
	names := d.clusterSecrets(cr)
	if d.Engine() == inventory.EnginePostgreSQL {
		var l corev1.SecretList
		if err := c.List(ctx, &l, client.InNamespace(d.Plan.Namespace), client.MatchingLabels{
			pgClusterLabel: name, "postgres-operator.crunchydata.com/role": "pguser",
		}); err != nil {
			return nil, fmt.Errorf("list the users Secrets of %s: %w", d.Key(), err)
		}
		for i := range l.Items {
			names = append(names, l.Items[i].Name)
		}
	}
	names = append(names, "everest-secrets-"+name)
	for _, cp := range d.Copies {
		names = append(names, cp.Source, cp.Target)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// clusterSecrets returns the names of the Secrets of credentials and keys
// the cluster cr of d reads, as its custom resource names them, with the
// operator's defaults: for PostgreSQL, only those it names.
func (d *Database) clusterSecrets(cr *unstructured.Unstructured) []string {
	name := d.Plan.Name
	str := func(path ...string) string {
		s, _, _ := unstructured.NestedString(cr.Object, path...)
		return s
	}
	var names []string
	switch d.Engine() {
	case inventory.EnginePXC:
		names = append(names,
			d.usersSecret(cr),
			cmp.Or(str("spec", "sslSecretName"), name+"-ssl"),
			cmp.Or(str("spec", "sslInternalSecretName"), name+"-ssl-internal"),
		)
	case inventory.EnginePSMDB:
		names = append(names,
			d.usersSecret(cr),
			cmp.Or(str("spec", "secrets", "keyFile"), name+"-mongodb-keyfile"),
			cmp.Or(str("spec", "secrets", "encryptionKey"), name+"-mongodb-encryption-key"),
			cmp.Or(str("spec", "secrets", "ssl"), name+"-ssl"),
			cmp.Or(str("spec", "secrets", "sslInternal"), name+"-ssl-internal"),
		)
	case inventory.EnginePostgreSQL:
		users, _, _ := unstructured.NestedSlice(cr.Object, "spec", "users")
		for _, u := range users {
			um, _ := u.(map[string]any)
			if s, _ := um["secretName"].(string); s != "" {
				names = append(names, s)
			}
		}
		for _, f := range []string{"customTLSSecret", "customReplicationTLSSecret"} {
			if s := str("spec", "secrets", f, "name"); s != "" {
				names = append(names, s)
			}
		}
	}
	return names
}

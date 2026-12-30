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

// Package v1test provides the tests of openeverest-v1-to-v2 with the
// OpenEverest v1 1.17.1 installation of the fixtures in internal/v1tov2/testdata, and a
// fake cluster to read it from.
package v1test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"
)

const (
	// SystemNamespace is the namespace v1 is installed in.
	SystemNamespace = "everest-system"
	// ReleaseName is the name of the v1 Helm release.
	ReleaseName = "everest"
	// DBNamespace is the DB namespace of the fixtures.
	DBNamespace = "everest"
	// Version is the version of v1 the fixtures are from.
	Version = "1.17.1"
	// ClusterUID is the UID of the kube-system namespace of the fixtures'
	// cluster.
	ClusterUID = "6f0b6c1e-9a39-4c47-8a3c-2f1d0e7b5a11"
)

// dbNamespaceLabels are the labels of a namespace v1 manages databases in.
func dbNamespaceLabels() map[string]string {
	return map[string]string{"app.kubernetes.io/managed-by": "everest"}
}

// testdata returns the directory of the fixtures.
func testdata(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(file), "..", "testdata")
}

// Fixture reads the object of the fixture file name, e.g. dc-pxc.yaml.
func Fixture(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(testdata(t), name)) //nolint:gosec // a fixture the test names.
	require.NoError(t, err)
	u := &unstructured.Unstructured{}
	require.NoError(t, yaml.Unmarshal(b, &u.Object))
	// The fake client refuses to create objects with a resourceVersion.
	u.SetResourceVersion("")
	return u
}

// NewHelmRelease returns a revision of the v1 Helm release name, of the chart
// version chartVersion.
func NewHelmRelease(name string, revision int, status release.Status, chartVersion string) *release.Release {
	return &release.Release{
		Name:      name,
		Namespace: SystemNamespace,
		Version:   revision,
		Info:      &release.Info{Status: status},
		Chart: &chart.Chart{Metadata: &chart.Metadata{
			Name: "everest", Version: chartVersion, AppVersion: chartVersion,
		}},
		Manifest: "# Source: everest/templates/everest-operator/deployment.yaml\n",
	}
}

// ReleaseSecrets stores releases with Helm's own Secret driver, so that the
// tests read Secrets as Helm writes them, and returns the Secrets.
func ReleaseSecrets(t *testing.T, releases ...*release.Release) []client.Object {
	t.Helper()
	secrets := k8sfake.NewClientset().CoreV1().Secrets(SystemNamespace)
	d := driver.NewSecrets(secrets)
	for _, r := range releases {
		require.NoError(t, d.Create(fmt.Sprintf("sh.helm.release.v1.%s.v%d", r.Name, r.Version), r))
	}
	l, err := secrets.List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	objs := make([]client.Object, 0, len(l.Items))
	for i := range l.Items {
		l.Items[i].ResourceVersion = ""
		objs = append(objs, &l.Items[i])
	}
	return objs
}

// NewNamespace returns a namespace with labels.
func NewNamespace(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

// NewSecret returns the Secret name of namespace with keys, each with a
// placeholder value.
func NewSecret(namespace, name string, keys ...string) *corev1.Secret {
	data := make(map[string][]byte, len(keys))
	for _, k := range keys {
		data[k] = []byte("placeholder")
	}
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Data: data}
}

// NewKubeSystem returns the kube-system namespace of the fixtures' cluster,
// whose UID tells the cluster apart.
func NewKubeSystem() *corev1.Namespace {
	ns := NewNamespace(metav1.NamespaceSystem, nil)
	ns.UID = ClusterUID
	return ns
}

// NewDBNamespace returns a namespace v1 manages databases in.
func NewDBNamespace(name string) *corev1.Namespace {
	return NewNamespace(name, dbNamespaceLabels())
}

// Installation returns the objects of the v1 1.17.1 installation of the
// fixtures: the Helm release, upgraded from 1.17.0; the kube-system, system
// and DB namespaces; a PXC, a PSMDB and a PostgreSQL database, ready, with their
// operators; an S3 BackupStorage and a MonitoringConfig of a PMM 3 server
// that no database uses; and a backup, a restore and a data import, all finished.
// Nothing in it blocks the upgrade.
func Installation(t *testing.T) []client.Object {
	t.Helper()
	objs := ReleaseSecrets(t,
		NewHelmRelease(ReleaseName, 1, release.StatusSuperseded, "1.17.0"),
		NewHelmRelease(ReleaseName, 2, release.StatusDeployed, Version),
	)
	objs = append(objs, NewKubeSystem(), NewNamespace(SystemNamespace, nil), NewDBNamespace(DBNamespace))
	for _, e := range []string{"pxc", "psmdb", "pg"} {
		objs = append(objs, Fixture(t, "dc-"+e+".yaml"), Fixture(t, "cr-"+e+".yaml"), Fixture(t, "csv-"+e+".yaml"))
	}
	for _, f := range []string{"backupstorage-s3.yaml", "monitoringconfig-pmm3.yaml", "dbb-pxc.yaml", "dbr-pxc.yaml", "dij-pg.yaml"} {
		objs = append(objs, Fixture(t, f))
	}
	return append(objs, Platform()...)
}

// UsersSecrets returns the Secrets with the system users of the fixtures'
// PXC and PSMDB databases, everest-secrets-<db>, which their custom
// resources name and adopt copies, with placeholder passwords. Installation
// leaves them out: they would change what the inventory finds of PMM.
func UsersSecrets() []client.Object {
	return []client.Object{
		NewSecret(DBNamespace, "everest-secrets-mig-pxc", "root", "operator", "monitor", "xtrabackup", "replication", "proxyadmin"),
		NewSecret(DBNamespace, "everest-secrets-mig-psmdb",
			"MONGODB_DATABASE_ADMIN_USER", "MONGODB_DATABASE_ADMIN_PASSWORD", "MONGODB_CLUSTER_ADMIN_USER", "MONGODB_CLUSTER_ADMIN_PASSWORD",
		),
	}
}

// InitialAdminPassword is admin's generated password in the fixtures'
// accounts Secret, where v1 keeps it in plain text.
const InitialAdminPassword = "not-a-real-password"

// Platform returns the platform Secrets and ConfigMaps v1 1.17.1 keeps in
// its system namespace, with placeholder values: the accounts, with
// admin's generated password still in plain text, the JWT key, the
// revoked sessions, the RBAC policy and the settings. The server creates
// the revoked sessions' Secret, so Helm owns all but that one.
func Platform() []client.Object {
	helm := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{
			Namespace: SystemNamespace, Name: name,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"},
			Annotations: map[string]string{
				"meta.helm.sh/release-name": ReleaseName, "meta.helm.sh/release-namespace": SystemNamespace,
				"helm.sh/resource-policy": "keep",
			},
		}
	}
	accounts := &corev1.Secret{ObjectMeta: helm("everest-accounts"), Data: map[string][]byte{
		"users.yaml": []byte("admin:\n  passwordHash: " + InitialAdminPassword + "\n  enabled: true\n  capabilities:\n  - login\n"),
	}}
	accounts.Annotations["insecure-password/admin"] = "true"
	return []client.Object{
		accounts,
		&corev1.Secret{ObjectMeta: helm("everest-jwt"), Data: map[string][]byte{"id_rsa": []byte("placeholder")}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: SystemNamespace, Name: "everest-blocklist"}},
		&corev1.ConfigMap{ObjectMeta: helm("everest-rbac"), Data: map[string]string{
			"enabled": "false", "policy.csv": "p, role:admin, *, *, *\ng, admin, role:admin\n",
		}},
		&corev1.ConfigMap{ObjectMeta: helm("everest-settings"), Data: map[string]string{}},
	}
}

// NewClient returns a fake client of a cluster that has objs and serves the
// built-in kinds and kinds, or every kind if kinds is nil. A cluster serves
// only the kinds of its CRDs, while the fake client serves any kind it is
// given unstructured.
//
//nolint:ireturn // the fake client is only a client.WithWatch.
func NewClient(t *testing.T, kinds []schema.GroupVersionKind, objs ...client.Object) client.WithWatch {
	t.Helper()
	s := k8sruntime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(s))
	served := func(obj k8sruntime.Object) error {
		if _, ok := obj.(k8sruntime.Unstructured); !ok || kinds == nil {
			return nil
		}
		gvk := obj.GetObjectKind().GroupVersionKind()
		gvk.Kind = strings.TrimSuffix(gvk.Kind, "List")
		if slices.Contains(kinds, gvk) {
			return nil
		}
		return &meta.NoKindMatchError{GroupKind: gvk.GroupKind(), SearchedVersions: []string{gvk.Version}}
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := served(obj); err != nil {
				return err
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if err := served(list); err != nil {
				return err
			}
			return c.List(ctx, list, opts...)
		},
	}).Build()
}

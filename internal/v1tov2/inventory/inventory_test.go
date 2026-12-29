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
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

const (
	systemNamespace = v1test.SystemNamespace
	releaseName     = v1test.ReleaseName
	dbNamespace     = v1test.DBNamespace
	// s3Endpoint is the endpoint of the BackupStorage fixture.
	s3Endpoint = "https://s3.us-east-2.amazonaws.com"
)

// servedKinds are the kinds of a cluster v1 is installed on.
func servedKinds() []schema.GroupVersionKind {
	kinds := make([]schema.GroupVersionKind, 0, 7+len(Engines()))
	kinds = append(kinds,
		DatabaseClusterGVK(), ClusterServiceVersionGVK(), BackupStorageGVK(), MonitoringConfigGVK(),
		DatabaseClusterBackupGVK(), DatabaseClusterRestoreGVK(), DataImportJobGVK(),
	)
	for _, e := range Engines() {
		gvk, _ := e.PerconaGVK()
		kinds = append(kinds, gvk)
	}
	return kinds
}

const v1Inventory = `{
  "namespace": "everest-system",
  "release": {
    "name": "everest",
    "namespace": "everest-system",
    "revision": 2,
    "status": "deployed",
    "chart": "everest",
    "chartVersion": "1.17.1",
    "appVersion": "1.17.1"
  },
  "dbNamespaces": ["everest"],
  "dbNamespaceReleases": [],
  "operators": [
    {"namespace": "everest", "engine": "postgresql", "name": "percona-postgresql-operator", "version": "3.1.0", "csv": "percona-postgresql-operator.v3.1.0", "phase": "Succeeded"},
    {"namespace": "everest", "engine": "psmdb", "name": "percona-server-mongodb-operator", "version": "1.23.1", "csv": "percona-server-mongodb-operator.v1.23.1", "phase": "Succeeded"},
    {"namespace": "everest", "engine": "pxc", "name": "percona-xtradb-cluster-operator", "version": "1.20.0", "csv": "percona-xtradb-cluster-operator.v1.20.0", "phase": "Succeeded"}
  ],
  "databases": [
    {
      "namespace": "everest",
      "name": "mig-pg",
      "engine": "postgresql",
      "engineVersion": "17.11.1-3",
      "crVersion": "3.1.0",
      "paused": false,
      "status": "ready",
      "replicas": 1,
      "resources": {"limits": {"cpu": "500m", "memory": "1G"}},
      "storage": {"size": "2Gi"},
      "userSecretsName": "everest-secrets-mig-pg",
      "proxy": {"type": "pgbouncer", "replicas": 1, "resources": {"limits": {"cpu": "200m", "memory": "128M"}}, "exposeType": "ClusterIP"},
      "backup": {"pitr": {"enabled": false}},
      "percona": {"kind": "PerconaPGCluster", "state": "ready"}
    },
    {
      "namespace": "everest",
      "name": "mig-psmdb",
      "engine": "psmdb",
      "engineVersion": "7.0.43-23",
      "crVersion": "1.23.1",
      "paused": false,
      "status": "ready",
      "replicas": 1,
      "resources": {"limits": {"cpu": "500m", "memory": "1G"}},
      "storage": {"size": "2Gi"},
      "userSecretsName": "everest-secrets-mig-psmdb",
      "proxy": {"type": "mongos", "resources": {"limits": {"cpu": "0", "memory": "0"}}, "exposeType": "ClusterIP"},
      "backup": {"pitr": {"enabled": false}},
      "percona": {"kind": "PerconaServerMongoDB", "state": "ready"}
    },
    {
      "namespace": "everest",
      "name": "mig-pxc",
      "engine": "pxc",
      "engineVersion": "8.4.8-8.1",
      "crVersion": "1.20.0",
      "paused": false,
      "status": "ready",
      "replicas": 1,
      "resources": {"limits": {"cpu": "600m", "memory": "1G"}},
      "storage": {"size": "2Gi"},
      "userSecretsName": "everest-secrets-mig-pxc",
      "proxy": {"type": "haproxy", "replicas": 1, "resources": {"limits": {"cpu": "200m", "memory": "200M"}}, "exposeType": "ClusterIP"},
      "backup": {"pitr": {"enabled": false}},
      "percona": {"kind": "PerconaXtraDBCluster", "state": "ready"}
    }
  ],
  "databasesOutsideDbNamespaces": [],
  "backupStorages": [
    {"namespace": "everest", "name": "mig-s3", "type": "s3", "bucket": "mig-backups", "endpointUrl": "https://s3.us-east-2.amazonaws.com"}
  ],
  "monitoringConfigs": [
    {"namespace": "everest", "name": "mig-pmm", "type": "pmm", "url": "https://pmm.example.com", "credentialsSecretName": "mig-pmm", "verifyTls": true}
  ],
  "backups": [
    {"namespace": "everest", "name": "mig-pxc-backup", "database": "mig-pxc", "state": "Succeeded", "backupStorageName": "mig-s3", "started": "2026-12-01T11:30:12Z", "completed": "2026-12-01T11:32:47Z"}
  ],
  "restores": [
    {"namespace": "everest", "name": "mig-pxc-restore", "database": "mig-pxc", "state": "Succeeded", "backupName": "mig-pxc-backup"}
  ],
  "dataImports": [
    {"namespace": "everest", "name": "mig-pg-import", "database": "mig-pg", "state": "Succeeded", "dataImporterName": "everest-percona-pg-operator"}
  ],
  "platform": {
    "serverService": "everest",
    "secrets": ["everest-accounts", "everest-jwt", "everest-blocklist"],
    "configMaps": ["everest-rbac", "everest-settings"],
    "initialAdminPassword": true
  }
}`

func TestDiscover(t *testing.T) {
	t.Parallel()

	inv, err := Discover(t.Context(), v1test.NewClient(t, servedKinds(), v1test.Installation(t)...), systemNamespace, releaseName)
	require.NoError(t, err)

	got, err := json.Marshal(inv)
	require.NoError(t, err)
	assert.JSONEq(t, v1Inventory, string(got))

	for _, db := range inv.Databases {
		require.NotNil(t, db.Object, db.Key())
		assert.Equal(t, db.Name, db.Object.GetName())
		require.NotNil(t, db.Percona, db.Key())
		require.NotNil(t, db.Percona.Object, db.Key())
		assert.Equal(t, db.Percona.Kind, db.Percona.Object.GetKind())
		assert.True(t, db.Ready(), db.Key())
	}
}

func TestDiscoverInstallations(t *testing.T) {
	t.Parallel()

	withDB := func(name string, mutate func(u *unstructured.Unstructured)) func(t *testing.T) []client.Object {
		return func(t *testing.T) []client.Object {
			t.Helper()
			u := v1test.Fixture(t, name)
			mutate(u)
			return []client.Object{u}
		}
	}
	testCases := []struct {
		name string
		// kinds are the kinds the cluster serves; servedKinds() if nil.
		kinds []schema.GroupVersionKind
		// objects are added to the v1 1.17.1 installation of the fixtures.
		objects func(t *testing.T) []client.Object
		// without are objects of the installation, by name, to leave out.
		without []string
		check   func(t *testing.T, inv *Inventory)
	}{
		{
			name:    "no Helm release",
			without: []string{"sh.helm.release.v1.everest.v1", "sh.helm.release.v1.everest.v2"},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				assert.Nil(t, inv.Release)
				assert.Len(t, inv.Databases, 3)
			},
		},
		{
			name: "a Helm release of another name",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				return v1test.ReleaseSecrets(t, v1test.NewHelmRelease("everest-other", 3, release.StatusDeployed, "1.18.0"))
			},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				require.NotNil(t, inv.Release)
				assert.Equal(t, "everest", inv.Release.Name)
				assert.Equal(t, "1.17.1", inv.Release.ChartVersion)
			},
		},
		{
			name: "namespaces that aren't DB namespaces",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				objs := []client.Object{v1test.NewNamespace("other", map[string]string{"team": "a"}), v1test.NewNamespace("b-team", nil)}
				for _, f := range []struct{ file, namespace, name string }{
					{"dc-pxc.yaml", "other", "mig-pxc"},
					{"dc-pg.yaml", "other", "mig-pg"},
					{"dc-psmdb.yaml", "b-team", "orders"},
				} {
					dc := v1test.Fixture(t, f.file)
					dc.SetNamespace(f.namespace)
					dc.SetName(f.name)
					objs = append(objs, dc)
				}
				csv := v1test.Fixture(t, "csv-pxc.yaml")
				csv.SetNamespace("other")
				return append(objs, csv)
			},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				assert.Equal(t, []string{dbNamespace}, inv.DBNamespaces)
				assert.Len(t, inv.Operators, 3)
				assert.Len(t, inv.Databases, 3)
				want := []DatabaseRef{
					{Namespace: "b-team", Name: "orders", Engine: EnginePSMDB},
					{Namespace: "other", Name: "mig-pg", Engine: EnginePostgreSQL},
					{Namespace: "other", Name: "mig-pxc", Engine: EnginePXC},
				}
				assert.Equal(t, want, inv.DatabasesOutsideDBNamespaces)
				assert.Equal(t, "b-team/orders", inv.DatabasesOutsideDBNamespaces[0].Key())
			},
		},
		{
			name: "a second DB namespace",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				dc := v1test.Fixture(t, "dc-pxc.yaml")
				dc.SetNamespace("a-team")
				csv := v1test.Fixture(t, "csv-pxc.yaml")
				csv.SetNamespace("a-team")
				return []client.Object{v1test.NewDBNamespace("a-team"), dc, csv}
			},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				assert.Equal(t, []string{"a-team", dbNamespace}, inv.DBNamespaces)
				require.Len(t, inv.Databases, 4)
				assert.Equal(t, "a-team/mig-pxc", inv.Databases[0].Key())
				assert.Nil(t, inv.Databases[0].Percona)
				assert.Equal(t, "1.20.0", inv.Databases[0].CRVersion)
				require.Len(t, inv.Operators, 4)
				assert.Equal(t, "a-team", inv.Operators[0].Namespace)
			},
		},
		{
			name: "an operator being upgraded, and a copied ClusterServiceVersion",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				next := v1test.Fixture(t, "csv-pxc.yaml")
				next.SetName("percona-xtradb-cluster-operator.v1.21.0")
				require.NoError(t, unstructured.SetNestedField(next.Object, "1.21.0", "spec", "version"))
				require.NoError(t, unstructured.SetNestedField(next.Object, "Installing", "status", "phase"))
				copied := v1test.Fixture(t, "csv-psmdb.yaml")
				copied.SetName("percona-server-mongodb-operator.v1.22.0")
				copied.SetLabels(map[string]string{olmCopiedFromLabel: "everest-olm"})
				other := v1test.Fixture(t, "csv-pg.yaml")
				other.SetName("packageserver")
				return []client.Object{next, copied, other}
			},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				pxc := inv.OperatorsOf(EnginePXC)
				require.Len(t, pxc, 2)
				assert.Equal(t, "1.20.0", pxc[0].Version)
				assert.Equal(t, "Succeeded", pxc[0].Phase)
				assert.Equal(t, "1.21.0", pxc[1].Version)
				assert.Equal(t, "Installing", pxc[1].Phase)
				psmdb := inv.OperatorsOf(EnginePSMDB)
				require.Len(t, psmdb, 1)
				assert.Equal(t, "1.23.1", psmdb[0].Version)
				assert.Len(t, inv.Operators, 4)
			},
		},
		{
			name:  "OLM isn't installed",
			kinds: []schema.GroupVersionKind{DatabaseClusterGVK(), mustPerconaGVK(EnginePXC), mustPerconaGVK(EnginePSMDB), mustPerconaGVK(EnginePostgreSQL)},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				assert.Empty(t, inv.Operators)
				assert.Len(t, inv.Databases, 3)
			},
		},
		{
			name:  "the PostgreSQL operator's CRDs aren't installed",
			kinds: []schema.GroupVersionKind{DatabaseClusterGVK(), ClusterServiceVersionGVK(), mustPerconaGVK(EnginePXC), mustPerconaGVK(EnginePSMDB)},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				pg := inv.DatabasesOf(EnginePostgreSQL)
				require.Len(t, pg, 1)
				assert.Nil(t, pg[0].Percona)
				assert.Equal(t, "3.1.0", pg[0].CRVersion)
			},
		},
		{
			name:    "a Percona custom resource is missing",
			without: []string{"PerconaServerMongoDB/mig-psmdb"},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				psmdb := inv.DatabasesOf(EnginePSMDB)
				require.Len(t, psmdb, 1)
				assert.Nil(t, psmdb[0].Percona)
				assert.Equal(t, "1.23.1", psmdb[0].CRVersion, "falls back to the DatabaseCluster's status")
			},
		},
		{
			name: "a crVersion v1 hasn't caught up with",
			objects: withDB("cr-pxc.yaml", func(u *unstructured.Unstructured) {
				_ = unstructured.SetNestedField(u.Object, "1.19.1", "spec", "crVersion")
			}),
			without: []string{"PerconaXtraDBCluster/mig-pxc"},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				pxc := inv.DatabasesOf(EnginePXC)
				require.Len(t, pxc, 1)
				assert.Equal(t, "1.19.1", pxc[0].CRVersion, "the Percona custom resource's crVersion wins")
			},
		},
		{
			name: "an engine the tool doesn't know",
			objects: withDB("dc-pxc.yaml", func(u *unstructured.Unstructured) {
				u.SetName("mig-ps")
				_ = unstructured.SetNestedField(u.Object, "mysql", "spec", "engine", "type")
			}),
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				mysql := inv.DatabasesOf("mysql")
				require.Len(t, mysql, 1)
				assert.Nil(t, mysql[0].Percona)
				assert.Equal(t, []Engine{"mysql", EnginePostgreSQL, EnginePSMDB, EnginePXC}, inv.EnginesInUse())
			},
		},
		{
			name: "backups, restores and data imports in progress, in two DB namespaces",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				running := v1test.Fixture(t, "dbb-pxc.yaml")
				running.SetName("mig-pxc-running")
				require.NoError(t, unstructured.SetNestedField(running.Object, "Running", "status", "state"))
				deleting := v1test.Fixture(t, "dbb-pxc.yaml")
				deleting.SetName("mig-pxc-deleting")
				deleting.SetDeletionTimestamp(&metav1.Time{Time: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)})
				restore := v1test.Fixture(t, "dbr-pxc.yaml")
				restore.SetNamespace("a-team")
				require.NoError(t, unstructured.SetNestedField(restore.Object, "Restoring", "status", "state"))
				byPath := map[string]any{"backupSource": map[string]any{"backupStorageName": "a-team-s3", "path": "mig-pxc/full"}}
				require.NoError(t, unstructured.SetNestedMap(restore.Object, byPath, "spec", "dataSource"))
				dataImport := v1test.Fixture(t, "dij-pg.yaml")
				dataImport.SetNamespace("a-team")
				unstructured.RemoveNestedField(dataImport.Object, "status")
				azure := v1test.Fixture(t, "backupstorage-s3.yaml")
				azure.SetNamespace("a-team")
				azure.SetName("a-team-azure")
				require.NoError(t, unstructured.SetNestedField(azure.Object, "azure", "spec", "type"))
				pmm2 := v1test.Fixture(t, "monitoringconfig-pmm3.yaml")
				pmm2.SetNamespace("a-team")
				require.NoError(t, unstructured.SetNestedField(pmm2.Object, "2.44.1", "status", "pmmServerVersion"))
				return []client.Object{v1test.NewDBNamespace("a-team"), running, deleting, restore, dataImport, azure, pmm2}
			},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				require.Len(t, inv.Backups, 3)
				keys := []string{inv.Backups[0].Key(), inv.Backups[1].Key(), inv.Backups[2].Key()}
				assert.Equal(t, []string{"everest/mig-pxc-backup", "everest/mig-pxc-deleting", "everest/mig-pxc-running"}, keys)
				assert.False(t, inv.Backups[0].InProgress())
				assert.Equal(t, 155*time.Second, inv.Backups[0].Duration(), "from status.created to status.completed")
				assert.Zero(t, (&DatabaseClusterBackup{}).Duration(), "unknown")
				assert.True(t, inv.Backups[1].Deleting)
				assert.True(t, inv.Backups[1].InProgress())
				assert.True(t, inv.Backups[2].InProgress())
				assert.Equal(t, "everest/mig-pxc", inv.Backups[2].DatabaseKey())

				require.Len(t, inv.Restores, 2)
				wantRestore := DatabaseClusterRestore{
					Operation:         Operation{Namespace: "a-team", Name: "mig-pxc-restore", Database: "mig-pxc", State: "Restoring"},
					BackupStorageName: "a-team-s3",
				}
				assert.Equal(t, wantRestore, inv.Restores[0])
				assert.True(t, inv.Restores[0].InProgress())

				require.Len(t, inv.DataImports, 2)
				assert.Equal(t, "a-team/mig-pg-import", inv.DataImports[0].Key())
				assert.Empty(t, inv.DataImports[0].State)
				assert.True(t, inv.DataImports[0].InProgress())

				wantStorages := []BackupStorage{
					{Namespace: "a-team", Name: "a-team-azure", Type: BackupStorageTypeAzure, Bucket: "mig-backups", EndpointURL: s3Endpoint},
					{Namespace: "everest", Name: "mig-s3", Type: BackupStorageTypeS3, Bucket: "mig-backups", EndpointURL: s3Endpoint},
				}
				assert.Equal(t, wantStorages, inv.BackupStorages)
				require.Len(t, inv.MonitoringConfigs, 2)
				assert.Equal(t, "a-team", inv.MonitoringConfigs[0].Namespace)
				assert.Equal(t, "2.44.1", inv.MonitoringConfigs[0].PMMServerVersion)
				assert.Empty(t, inv.MonitoringConfigs[1].PMMServerVersion, "v1 doesn't record it")
			},
		},
		{
			name:    "monitored databases",
			without: []string{"DatabaseCluster/mig-pxc", "DatabaseCluster/mig-psmdb", "DatabaseCluster/mig-pg", "PerconaPGCluster/mig-pg"},
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				var objs []client.Object
				for _, e := range []string{"pxc", "psmdb", "pg"} {
					dc := v1test.Fixture(t, "dc-"+e+".yaml")
					require.NoError(t, unstructured.SetNestedField(dc.Object, "mig-pmm", "spec", "monitoring", "monitoringConfigName"))
					objs = append(objs, dc)
				}
				pg := v1test.Fixture(t, "cr-pg.yaml")
				//nolint:gosec // the name of a Secret, not a credential
				pmm := map[string]any{"enabled": true, "image": "percona/pmm-client:3", "secret": "mig-pg-pmm-secret"}
				require.NoError(t, unstructured.SetNestedMap(pg.Object, pmm, "spec", "pmm"))
				return append(objs, pg,
					v1test.NewSecret(dbNamespace, "everest-secrets-mig-pxc", "root", "pmmservertoken", "pmmserverkey"),
					v1test.NewSecret(dbNamespace, "mig-pg-pmm-secret", "PMM_SERVER_KEY"),
				)
			},
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				require.Len(t, inv.Databases, 3)
				got := make(map[string]*PMMClient, len(inv.Databases))
				for _, db := range inv.Databases {
					got[db.Name] = db.PMM
				}
				want := map[string]*PMMClient{
					//nolint:gosec // the name of a Secret, not a credential
					"mig-pg": {Image: "percona/pmm-client:3", Secret: "mig-pg-pmm-secret", SecretFound: true, APIKeyKey: "PMM_SERVER_KEY"},
					// The Secret of the PSMDB cluster doesn't exist.
					"mig-psmdb": {Secret: "everest-secrets-mig-psmdb"},
					"mig-pxc": {
						Secret: "everest-secrets-mig-pxc", SecretFound: true, TokenKey: "pmmservertoken", APIKeyKey: "pmmserverkey",
					},
				}
				assert.Equal(t, want, got)
			},
		},
		{
			name: "a v1 without data imports",
			kinds: slices.DeleteFunc(servedKinds(), func(gvk schema.GroupVersionKind) bool {
				return gvk == DataImportJobGVK()
			}),
			check: func(t *testing.T, inv *Inventory) {
				t.Helper()
				assert.Empty(t, inv.DataImports)
				assert.NotNil(t, inv.DataImports)
				assert.Len(t, inv.Backups, 1)
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kinds := tc.kinds
			if kinds == nil {
				kinds = servedKinds()
			}
			var objs []client.Object
			for _, o := range v1test.Installation(t) {
				// A cluster has no objects of a kind it doesn't serve.
				_, custom := o.(*unstructured.Unstructured)
				if custom && !slices.Contains(kinds, o.GetObjectKind().GroupVersionKind()) || leftOut(o, tc.without) {
					continue
				}
				objs = append(objs, o)
			}
			if tc.objects != nil {
				objs = append(objs, tc.objects(t)...)
			}
			inv, err := Discover(t.Context(), v1test.NewClient(t, kinds, objs...), systemNamespace, releaseName)
			require.NoError(t, err)
			tc.check(t, inv)
		})
	}
}

// leftOut reports whether o is named, as name or kind/name, in names.
func leftOut(o client.Object, names []string) bool {
	kind := o.GetObjectKind().GroupVersionKind().Kind
	for _, n := range names {
		if n == o.GetName() || n == kind+"/"+o.GetName() {
			return true
		}
	}
	return false
}

func mustPerconaGVK(e Engine) schema.GroupVersionKind {
	gvk, ok := e.PerconaGVK()
	if !ok {
		panic("no Percona kind for " + string(e))
	}
	return gvk
}

func TestDiscoverErrors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		objects func(t *testing.T) []client.Object
		// funcs intercept the calls to the cluster.
		funcs   interceptor.Funcs
		wantErr string
	}{
		{
			name: "a release Secret without a revision",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				objs := v1test.ReleaseSecrets(t, v1test.NewHelmRelease(releaseName, 1, release.StatusDeployed, "1.17.1"))
				objs[0].SetLabels(map[string]string{helmOwnerLabel: helmOwner, helmNameLabel: releaseName})
				return objs
			},
			wantErr: "has no valid revision",
		},
		{
			name: "a release Secret that isn't a release",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				objs := v1test.ReleaseSecrets(t, v1test.NewHelmRelease(releaseName, 1, release.StatusDeployed, "1.17.1"))
				secret, ok := objs[0].(*corev1.Secret)
				require.True(t, ok)
				secret.Data[helmReleaseKey] = []byte("not base64")
				return objs
			},
			wantErr: "decode Helm release Secret sh.helm.release.v1.everest.v1",
		},
		{
			name: "a DatabaseCluster that isn't valid",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				dc := v1test.Fixture(t, "dc-pxc.yaml")
				require.NoError(t, unstructured.SetNestedField(dc.Object, "three", "spec", "engine", "replicas"))
				return []client.Object{v1test.NewDBNamespace(dbNamespace), dc}
			},
			wantErr: "decode DatabaseCluster everest/mig-pxc",
		},
		{
			name: "the Secret of a PMM client that can't be read",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				dc := v1test.Fixture(t, "dc-pxc.yaml")
				require.NoError(t, unstructured.SetNestedField(dc.Object, "mig-pmm", "spec", "monitoring", "monitoringConfigName"))
				return []client.Object{v1test.NewDBNamespace(dbNamespace), dc, v1test.Fixture(t, "cr-pxc.yaml")}
			},
			funcs: interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.Secret); ok {
						return apierrors.NewForbidden(corev1.Resource("secrets"), key.Name, errors.New("no access"))
					}
					return c.Get(ctx, key, obj, opts...)
				},
			},
			wantErr: "get Secret everest/everest-secrets-mig-pxc, of the PMM credentials of everest/mig-pxc: " +
				`secrets "everest-secrets-mig-pxc" is forbidden`,
		},
		{
			name: "a BackupStorage that isn't valid",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				bs := v1test.Fixture(t, "backupstorage-s3.yaml")
				require.NoError(t, unstructured.SetNestedField(bs.Object, int64(3), "spec", "type"))
				return []client.Object{v1test.NewDBNamespace(dbNamespace), bs}
			},
			wantErr: "decode BackupStorage everest/mig-s3",
		},
		{
			name: "a DatabaseClusterBackup that isn't valid",
			objects: func(t *testing.T) []client.Object {
				t.Helper()
				dbb := v1test.Fixture(t, "dbb-pxc.yaml")
				require.NoError(t, unstructured.SetNestedField(dbb.Object, true, "status", "state"))
				return []client.Object{v1test.NewDBNamespace(dbNamespace), dbb}
			},
			wantErr: "decode DatabaseClusterBackup everest/mig-pxc-backup",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := interceptor.NewClient(v1test.NewClient(t, servedKinds(), tc.objects(t)...), tc.funcs)
			_, err := Discover(t.Context(), c, systemNamespace, releaseName)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestReadRelease(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		releases []*release.Release
		want     *Release
	}{
		{
			name: "the latest revision, by number",
			releases: []*release.Release{
				v1test.NewHelmRelease(releaseName, 9, release.StatusSuperseded, "1.16.0"),
				v1test.NewHelmRelease(releaseName, 10, release.StatusDeployed, "1.17.1"),
			},
			want: &Release{
				Name: releaseName, Namespace: systemNamespace, Revision: 10, Status: "deployed",
				Chart: "everest", ChartVersion: "1.17.1", AppVersion: "1.17.1",
			},
		},
		{
			name: "a failed upgrade",
			releases: []*release.Release{
				v1test.NewHelmRelease(releaseName, 1, release.StatusDeployed, "1.17.0"),
				v1test.NewHelmRelease(releaseName, 2, release.StatusFailed, "1.17.1"),
			},
			want: &Release{
				Name: releaseName, Namespace: systemNamespace, Revision: 2, Status: "failed",
				Chart: "everest", ChartVersion: "1.17.1", AppVersion: "1.17.1",
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, v1test.ReleaseSecrets(t, tc.releases...)...)
			got, err := readRelease(t.Context(), c, systemNamespace, releaseName)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// inNamespace returns the release Secrets of releases, moved to namespace.
func inNamespace(t *testing.T, namespace string, releases ...*release.Release) []client.Object {
	t.Helper()
	objs := v1test.ReleaseSecrets(t, releases...)
	for _, o := range objs {
		o.SetNamespace(namespace)
	}
	return objs
}

func withChart(r *release.Release, name, version string) *release.Release {
	r.Chart.Metadata.Name, r.Chart.Metadata.Version = name, version
	return r
}

// withAppVersion sets the appVersion of r's chart.
func withAppVersion(r *release.Release, appVersion string) *release.Release {
	r.Chart.Metadata.AppVersion = appVersion
	return r
}

func TestFindRelease(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		releases   []*release.Release
		want       string
		candidates []string
	}{
		{
			name:     "everestctl's release",
			releases: []*release.Release{withChart(v1test.NewHelmRelease("everest-system", 1, release.StatusDeployed, "1.17.1"), "openeverest", "1.17.1")},
			want:     "everest-system",
		},
		{
			name: "a release of the chart's old name, next to v2's and another chart's",
			releases: []*release.Release{
				v1test.NewHelmRelease(releaseName, 1, release.StatusDeployed, "1.15.0"),
				withChart(v1test.NewHelmRelease("everest-system", 1, release.StatusDeployed, "2.0.0"), "openeverest", "2.0.0"),
				withChart(v1test.NewHelmRelease("pmm", 1, release.StatusDeployed, "1.4.0"), "pmm", "1.4.0"),
			},
			want: releaseName,
		},
		{
			name: "only v2",
			releases: []*release.Release{
				withChart(v1test.NewHelmRelease("everest-system", 1, release.StatusDeployed, "2.0.0"), "openeverest", "2.0.0"),
			},
		},
		{
			name: "by appVersion, not chart version",
			releases: []*release.Release{
				withAppVersion(withChart(v1test.NewHelmRelease("everest", 1, release.StatusDeployed, "1.17.1"), "openeverest", "2.0.0"), "1.17.1"),
				withAppVersion(withChart(v1test.NewHelmRelease("everest-system", 1, release.StatusDeployed, "2.0.0"), "openeverest", "1.17.1"), "2.0.0"),
			},
			want: "everest",
		},
		{
			name: "no appVersion, which assess refuses",
			releases: []*release.Release{
				withAppVersion(withChart(v1test.NewHelmRelease("everest", 1, release.StatusDeployed, "1.17.1"), "openeverest", "1.17.1"), ""),
			},
			want: "everest",
		},
		{
			name: "two of v1",
			releases: []*release.Release{
				withChart(v1test.NewHelmRelease("everest-system", 1, release.StatusDeployed, "1.17.1"), "openeverest", "1.17.1"),
				withChart(v1test.NewHelmRelease("everest", 3, release.StatusDeployed, "1.18.0"), "openeverest", "1.18.0"),
			},
			candidates: []string{"everest", "everest-system"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, v1test.ReleaseSecrets(t, tc.releases...)...)
			got, candidates, err := FindRelease(t.Context(), c, systemNamespace)
			assert.Equal(t, tc.candidates, candidates)
			if tc.want == "" {
				require.ErrorIs(t, err, errNoRelease)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Name)
		})
	}
}

func TestDiscoverWithoutReleaseName(t *testing.T) {
	t.Parallel()

	objs := v1test.Installation(t)
	objs = append(objs, v1test.NewDBNamespace("a-team"))
	objs = append(objs, inNamespace(t, "a-team",
		withChart(v1test.NewHelmRelease("a-team", 1, release.StatusSuperseded, "1.17.0"), "everest-db-namespace", "1.17.0"),
		withChart(v1test.NewHelmRelease("a-team", 2, release.StatusDeployed, "1.17.1"), "everest-db-namespace", "1.17.1"),
	)...)
	// The DB namespace v1's main release renders has no release of its own.
	objs = append(objs, inNamespace(t, dbNamespace,
		withChart(v1test.NewHelmRelease("other", 1, release.StatusDeployed, "0.1.0"), "other", "0.1.0"),
	)...)
	inv, err := Discover(t.Context(), v1test.NewClient(t, servedKinds(), objs...), systemNamespace, "")
	require.NoError(t, err)
	require.NotNil(t, inv.Release)
	assert.Equal(t, releaseName, inv.Release.Name)
	assert.Empty(t, inv.ReleaseCandidates)
	want := []Release{{
		Name: "a-team", Namespace: "a-team", Revision: 2, Status: "deployed",
		Chart: "everest-db-namespace", ChartVersion: "1.17.1", AppVersion: "1.17.1",
	}}
	assert.Equal(t, want, inv.DBNamespaceReleases)
}

func TestDecodeRelease(t *testing.T) {
	t.Parallel()

	// Helm reads releases it didn't gzip, so the tool does too.
	plain := `{"name":"everest","version":3,"info":{"status":"deployed"},"chart":{"metadata":{"name":"everest","version":"1.17.1"}}}`
	got, err := decodeRelease([]byte(base64.StdEncoding.EncodeToString([]byte(plain))))
	require.NoError(t, err)
	assert.Equal(t, "everest", got.Name)
	assert.Equal(t, 3, got.Version)
	assert.Equal(t, "deployed", got.Info.Status)
	assert.Equal(t, "1.17.1", got.Chart.Metadata.Version)

	_, err = decodeRelease([]byte(base64.StdEncoding.EncodeToString([]byte("{"))))
	require.Error(t, err)
}

func TestCompareVersions(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		a, b string
		want int
	}{
		{a: "1.9.0", b: "1.10.0", want: -1},
		{a: "1.20.0", b: "1.20.0", want: 0},
		{a: "3.1.0", b: "1.23.1", want: 1},
		{a: "latest", b: "1.0.0", want: 1},
	}
	for _, tc := range testCases {
		assert.Equal(t, tc.want, compareVersions(tc.a, tc.b), "%s vs %s", tc.a, tc.b)
	}
}

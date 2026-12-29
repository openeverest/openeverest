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

package assess

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// objects are the objects of a v1 installation, which a test changes.
type objects []client.Object

// installation returns the objects of the fixtures' installation, with the
// memory of its PXC database raised to fit its buffer pool (fitBufferPool).
func installation(t *testing.T) objects {
	t.Helper()
	objs := v1test.Installation(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok {
			fitBufferPool(t, u)
		}
	}
	return objs
}

// fitBufferPool gives u, if a PerconaXtraDBCluster of the fixtures, the 2G
// memory limit its buffer pool fits. The fixtures' PXC database has 1G and
// the buffer pool v1 gives a cluster below 8G, which warns
// BufferPoolExceedsMemory: TestCheckBufferPool checks that, and the tests of
// the other checks don't see it. checkBufferPool reads the custom resource
// only, so the DatabaseCluster, which the inventory reports, keeps its 1G.
func fitBufferPool(t *testing.T, u *unstructured.Unstructured) {
	t.Helper()
	if u.GetKind() == "PerconaXtraDBCluster" {
		require.NoError(t, unstructured.SetNestedField(u.Object, "2G", "spec", "pxc", "resources", "limits", "memory"))
	}
}

// find returns the object of kind named name, the first of the namespaces.
func (o objects) find(t *testing.T, kind, name string) *unstructured.Unstructured {
	t.Helper()
	for _, obj := range o {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == kind && u.GetName() == name {
			return u
		}
	}
	require.Failf(t, "no such object", "%s %s", kind, name)
	return nil
}

// set sets the field at path of the object of kind named name to value.
func (o objects) set(t *testing.T, kind, name string, value any, path ...string) objects {
	t.Helper()
	require.NoError(t, unstructured.SetNestedField(o.find(t, kind, name).Object, value, path...))
	return o
}

// without leaves out the objects of kind, or of kind named name.
func (o objects) without(kind string, name ...string) objects {
	return slices.DeleteFunc(slices.Clone(o), func(obj client.Object) bool {
		k := obj.GetObjectKind().GroupVersionKind().Kind
		if _, isSecret := obj.(*corev1.Secret); isSecret {
			k = "Secret"
		}
		return k == kind && (len(name) == 0 || slices.Contains(name, obj.GetName()))
	})
}

func (o objects) with(objs ...client.Object) objects {
	return append(slices.Clone(o), objs...)
}

// withReleases replaces the revisions of the v1 Helm release.
func (o objects) withReleases(t *testing.T, releases ...*release.Release) objects {
	t.Helper()
	return o.without("Secret").with(v1test.ReleaseSecrets(t, releases...)...)
}

// copyOf returns a copy of the fixture file, named name in namespace.
func copyOf(t *testing.T, file, namespace, name string) *unstructured.Unstructured {
	t.Helper()
	u := v1test.Fixture(t, file)
	u.SetNamespace(namespace)
	u.SetName(name)
	u.SetOwnerReferences(nil)
	fitBufferPool(t, u)
	return u
}

func withState(t *testing.T, u *unstructured.Unstructured, state string) *unstructured.Unstructured {
	t.Helper()
	require.NoError(t, unstructured.SetNestedField(u.Object, state, "status", "state"))
	return u
}

func azureStorage(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	u := copyOf(t, "backupstorage-s3.yaml", v1test.DBNamespace, name)
	require.NoError(t, unstructured.SetNestedField(u.Object, "azure", "spec", "type"))
	return u
}

func schedule(name, storage string) map[string]any {
	return map[string]any{"name": name, "enabled": true, "schedule": "0 0 * * *", "retentionCopies": int64(7), "backupStorageName": storage}
}

func discover(t *testing.T, objs objects) *inventory.Inventory {
	t.Helper()
	inv, err := inventory.Discover(t.Context(), v1test.NewClient(t, nil, objs...), v1test.SystemNamespace, v1test.ReleaseName)
	require.NoError(t, err)
	return inv
}

func assessObjects(t *testing.T, objs objects) *Assessment {
	t.Helper()
	return Assess(&Input{Inventory: discover(t, objs), ReleaseName: v1test.ReleaseName})
}

// found is a finding, with where it was found: "installation",
// "engine <engine>" or "database <namespace>/<name>".
type found struct {
	where    string
	code     Code
	severity Severity
}

func findings(a *Assessment) []found {
	var out []found
	for _, f := range a.Findings {
		out = append(out, found{"installation", f.Code, f.Severity})
	}
	for _, e := range a.Engines {
		for _, f := range e.Findings {
			out = append(out, found{"engine " + string(e.Engine), f.Code, f.Severity})
		}
	}
	for _, d := range a.Databases {
		for _, f := range d.Findings {
			out = append(out, found{"database " + d.Key(), f.Code, f.Severity})
		}
	}
	return out
}

func allFindings(a *Assessment) []Finding {
	out := slices.Clone(a.Findings)
	for _, e := range a.Engines {
		out = append(out, e.Findings...)
	}
	for _, d := range a.Databases {
		out = append(out, d.Findings...)
	}
	return out
}

// backupOf returns a backup of database, in state, kept in storage.
func backupOf(t *testing.T, database, name, storage, state string) *unstructured.Unstructured {
	t.Helper()
	b := withState(t, copyOf(t, "dbb-pxc.yaml", v1test.DBNamespace, name), state)
	require.NoError(t, unstructured.SetNestedField(b.Object, database, "spec", "dbClusterName"))
	require.NoError(t, unstructured.SetNestedField(b.Object, storage, "spec", "backupStorageName"))
	return b
}

func TestAssessInstallation(t *testing.T) {
	t.Parallel()

	a := assessObjects(t, installation(t))
	assert.False(t, a.Blocked)
	assert.Empty(t, findings(a))
	wantEngines := []EngineResult{
		{Engine: inventory.EnginePostgreSQL, OperatorVersions: []string{"3.1.0"}, Findings: []Finding{}},
		{Engine: inventory.EnginePSMDB, OperatorVersions: []string{"1.23.1"}, Findings: []Finding{}},
		{Engine: inventory.EnginePXC, OperatorVersions: []string{"1.20.0"}, Findings: []Finding{}},
	}
	assert.Equal(t, wantEngines, a.Engines)
	wantDatabases := []DatabaseResult{
		{Namespace: "everest", Name: "mig-pg", Engine: inventory.EnginePostgreSQL, EngineVersion: "17.11.1-3", CRVersion: "3.1.0", Status: "ready", Findings: []Finding{}},
		{Namespace: "everest", Name: "mig-psmdb", Engine: inventory.EnginePSMDB, EngineVersion: "7.0.43-23", CRVersion: "1.23.1", Status: "ready", Findings: []Finding{}},
		{Namespace: "everest", Name: "mig-pxc", Engine: inventory.EnginePXC, EngineVersion: "8.4.8-8.1", CRVersion: "1.20.0", Status: "ready", Findings: []Finding{}},
	}
	assert.Equal(t, wantDatabases, a.Databases)
	require.NotNil(t, a.Inventory)
	assert.Equal(t, "1.17.1", a.Inventory.Release.ChartVersion)
}

func TestChecks(t *testing.T) {
	t.Parallel()

	const (
		installationScope = "installation"
		pxcEngine         = "engine pxc"
		pxc               = "database everest/mig-pxc"
		psmdb             = "database everest/mig-psmdb"
		pg                = "database everest/mig-pg"
	)
	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		want    []found
		// message, if set, is in the message of the first finding, and
		// remedy in its remedy.
		message string
		remedy  string
	}{
		{
			name: "no Helm release",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).without("Secret")
			},
			want:    []found{{installationScope, NoRelease, Blocker}},
			message: "There is no Helm release everest in everest-system",
		},
		{
			name: "a failed v1 upgrade",
			objects: func(t *testing.T) objects {
				t.Helper()
				deployed := v1test.NewHelmRelease(v1test.ReleaseName, 1, release.StatusDeployed, "1.17.0")
				failed := v1test.NewHelmRelease(v1test.ReleaseName, 2, release.StatusFailed, "1.17.1")
				return installation(t).withReleases(t, deployed, failed)
			},
			want:    []found{{installationScope, ReleaseNotDeployed, Blocker}},
			message: "revision 2, of v1 1.17.1, is failed, not deployed",
		},
		{
			name: "v1 older than 1.17.0",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).withReleases(t, v1test.NewHelmRelease(v1test.ReleaseName, 1, release.StatusDeployed, "1.16.2"))
			},
			want:    []found{{installationScope, V1TooOld, Blocker}},
			message: "OpenEverest v1 1.16.2 is older than 1.17.0",
		},
		{
			name: "a release candidate of 1.17.0",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).withReleases(t, v1test.NewHelmRelease(v1test.ReleaseName, 1, release.StatusDeployed, "1.17.0-rc2"))
			},
			want: []found{{installationScope, V1TooOld, Blocker}},
		},
		{
			name: "v1 older than 1.17.0 by appVersion, whatever the chart version",
			objects: func(t *testing.T) objects {
				t.Helper()
				r := v1test.NewHelmRelease(v1test.ReleaseName, 1, release.StatusDeployed, "1.18.0")
				r.Chart.Metadata.AppVersion = "1.16.2"
				return installation(t).withReleases(t, r)
			},
			want:    []found{{installationScope, V1TooOld, Blocker}},
			message: "OpenEverest v1 1.16.2 is older than 1.17.0",
		},
		{
			name: "a chart with no appVersion",
			objects: func(t *testing.T) objects {
				t.Helper()
				r := v1test.NewHelmRelease(v1test.ReleaseName, 1, release.StatusDeployed, "1.18.0")
				r.Chart.Metadata.AppVersion = ""
				return installation(t).withReleases(t, r)
			},
			want:    []found{{installationScope, V1VersionUnknown, Blocker}},
			message: "The chart of Helm release " + v1test.ReleaseName + ", everest 1.18.0, has no appVersion",
		},
		{
			name: "v1 1.18.0",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).withReleases(t, v1test.NewHelmRelease(v1test.ReleaseName, 1, release.StatusDeployed, "1.18.0"))
			},
		},
		{
			name: "a chart version that isn't a version",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).withReleases(t, v1test.NewHelmRelease(v1test.ReleaseName, 1, release.StatusDeployed, "main"))
			},
			want: []found{{installationScope, V1VersionUnknown, Blocker}},
		},
		{
			name: "no databases",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).without("DatabaseCluster")
			},
			want:    []found{{installationScope, NoDatabases, Warning}},
			message: "v1 manages no databases. Its DB namespaces: everest.",
		},
		{
			name: "databases outside the DB namespaces",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).with(
					v1test.NewNamespace("b-team", nil),
					copyOf(t, "dc-pxc.yaml", "b-team", "orders"),
					copyOf(t, "dc-pg.yaml", "b-team", "billing"),
					v1test.NewNamespace("c-team", map[string]string{inventory.DBNamespaceLabel: "helm"}),
					copyOf(t, "dc-psmdb.yaml", "c-team", "events"),
				)
			},
			want: []found{
				{installationScope, DatabaseOutsideDBNamespaces, Blocker},
				{installationScope, DatabaseOutsideDBNamespaces, Blocker},
			},
			message: "Namespace b-team has DatabaseClusters but isn't a DB namespace: it doesn't have the label " +
				"app.kubernetes.io/managed-by=everest. The tool upgrades only the databases of the DB namespaces, and removing v1 " +
				"would remove these: billing (postgresql), orders (pxc).",
		},
		{
			name: "an Azure BackupStorage no database uses",
			objects: func(t *testing.T) objects {
				t.Helper()
				// A failed backup keeps nothing in the storage.
				return installation(t).with(azureStorage(t, "mig-azure"), backupOf(t, "mig-pxc", "mig-pxc-failed", "mig-azure", "Failed"))
			},
			want:    []found{{installationScope, UnusedAzureBackupStorage, Warning}},
			message: "BackupStorage everest/mig-azure is Azure Blob Storage",
		},
		{
			name: "a PMM 2 MonitoringConfig no database uses",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "MonitoringConfig", "mig-pmm", "2.44.1", "status", "pmmServerVersion")
			},
			want:    []found{{installationScope, UnusedPMM2Monitoring, Warning}},
			message: "MonitoringConfig everest/mig-pmm is of PMM server https://pmm.example.com, version 2.44.1",
		},
		{
			name: "a backup in progress of a database that doesn't exist",
			objects: func(t *testing.T) objects {
				t.Helper()
				orphan := withState(t, copyOf(t, "dbb-pxc.yaml", v1test.DBNamespace, "gone-backup"), "Running")
				require.NoError(t, unstructured.SetNestedField(orphan.Object, "gone", "spec", "dbClusterName"))
				return installation(t).with(orphan)
			},
			want:    []found{{installationScope, BackupInProgress, Blocker}},
			message: "DatabaseClusterBackup everest/gone-backup of database gone, which doesn't exist, is in progress (Running).",
		},
		{
			name: "DB namespaces on different operator minors",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).with(pxcIn(t, "a-team", "1.19.0")...)
			},
			want:    []found{{pxcEngine, OperatorVersionsDiffer, Blocker}},
			message: "percona-xtradb-cluster-operator runs different minor versions in the DB namespaces: 1.19.0 in a-team, 1.20.0 in everest.",
		},
		{
			name: "DB namespaces on different operator patches",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).with(pxcIn(t, "a-team", "1.20.1")...)
			},
		},
		{
			name: "an operator on another minor in a namespace without databases of its engine",
			objects: func(t *testing.T) objects {
				t.Helper()
				csv := copyOf(t, "csv-pxc.yaml", "a-team", "percona-xtradb-cluster-operator.v1.19.0")
				require.NoError(t, unstructured.SetNestedField(csv.Object, "1.19.0", "spec", "version"))
				return installation(t).with(v1test.NewDBNamespace("a-team"), csv)
			},
		},
		{
			name: "an operator upgrade in progress",
			objects: func(t *testing.T) objects {
				t.Helper()
				next := copyOf(t, "csv-pxc.yaml", v1test.DBNamespace, "percona-xtradb-cluster-operator.v1.21.0")
				require.NoError(t, unstructured.SetNestedField(next.Object, "1.21.0", "spec", "version"))
				require.NoError(t, unstructured.SetNestedField(next.Object, "Installing", "status", "phase"))
				return installation(t).set(t, "ClusterServiceVersion", "percona-xtradb-cluster-operator.v1.20.0", "Replacing", "status", "phase").with(next)
			},
			want: []found{{pxcEngine, OperatorUpgradeInProgress, Blocker}},
			message: "OLM is upgrading percona-xtradb-cluster-operator in everest: it has the ClusterServiceVersions " +
				"percona-xtradb-cluster-operator.v1.20.0 (Replacing), percona-xtradb-cluster-operator.v1.21.0 (Installing).",
		},
		{
			name: "an operator that isn't Succeeded",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "ClusterServiceVersion", "percona-xtradb-cluster-operator.v1.20.0", "Failed", "status", "phase")
			},
			want:    []found{{pxcEngine, OperatorNotReady, Blocker}},
			message: "The ClusterServiceVersion percona-xtradb-cluster-operator.v1.20.0 of percona-xtradb-cluster-operator in everest is Failed",
		},
		{
			name: "no operator",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).without("ClusterServiceVersion", "percona-xtradb-cluster-operator.v1.20.0")
			},
			want:    []found{{pxcEngine, OperatorNotFound, Warning}},
			message: "everest has databases of pxc but no ClusterServiceVersion of percona-xtradb-cluster-operator",
		},
		{
			name: "an engine the tool doesn't know",
			objects: func(t *testing.T) objects {
				t.Helper()
				dc := copyOf(t, "dc-pxc.yaml", v1test.DBNamespace, "mig-ps")
				require.NoError(t, unstructured.SetNestedField(dc.Object, "mysql", "spec", "engine", "type"))
				return installation(t).with(dc)
			},
			want:    []found{{"database everest/mig-ps", UnknownEngine, Blocker}},
			message: `The database's engine, "mysql", isn't one of v1's`,
		},
		{
			name: "a Percona custom resource is missing",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).without("PerconaServerMongoDB")
			},
			want:    []found{{psmdb, PerconaClusterMissing, Blocker}},
			message: "The PerconaServerMongoDB v1 renders the database into doesn't exist",
		},
		{
			name: "a paused database",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).
					set(t, "DatabaseCluster", "mig-psmdb", true, "spec", "paused").
					set(t, "DatabaseCluster", "mig-psmdb", "paused", "status", "status").
					set(t, "PerconaServerMongoDB", "mig-psmdb", "paused", "status", "state")
			},
			want: []found{{psmdb, Paused, Blocker}},
		},
		{
			name: "a database that isn't ready",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).
					set(t, "DatabaseCluster", "mig-pg", "initializing", "status", "status").
					set(t, "PerconaPGCluster", "mig-pg", "initializing", "status", "state")
			},
			want:    []found{{pg, NotReady, Blocker}},
			message: "The database isn't ready: v1 reports it as initializing, and its PerconaPGCluster is initializing.",
		},
		{
			name: "a Percona custom resource that isn't ready",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "PerconaXtraDBCluster", "mig-pxc", "", "status", "state")
			},
			want:    []found{{pxc, NotReady, Blocker}},
			message: "The database isn't ready: its PerconaXtraDBCluster has no state.",
		},
		{
			name: "a PXC cluster in error over its binlog collector",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).
					set(t, "PerconaXtraDBCluster", "mig-pxc", "error", "status", "state").
					set(t, "PerconaXtraDBCluster", "mig-pxc",
						[]any{"Error: exec binlog collector pod mig-pxc-pitr-84b85db96d-2f9ql: failed to execute command in pod"},
						"status", "message",
					)
			},
			want:    []found{{pxc, NotReady, Blocker}},
			message: "The database isn't ready: its PerconaXtraDBCluster is error.",
			remedy: "Its binlog collector, the pod mig-pxc-pitr-…, keeps exiting, as " + inventory.PXCCollectorIssue +
				" has it do after a restart",
		},
		{
			name: "split-horizon DNS",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "DatabaseCluster", "mig-psmdb", "mig-dns", "spec", "engineFeatures", "psmdb", "splitHorizonDnsConfigName")
			},
			want:    []found{{psmdb, SplitHorizonDNS, Blocker}},
			message: "The database uses split-horizon DNS, with SplitHorizonDNSConfig mig-dns",
		},
		{
			name: "a backup schedule to Azure",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).
					set(t, "DatabaseCluster", "mig-pxc", []any{schedule("daily", "mig-azure"), schedule("weekly", "mig-s3")}, "spec", "backup", "schedules").
					with(azureStorage(t, "mig-azure"))
			},
			want:    []found{{pxc, AzureBackupStorage, Blocker}},
			message: "The database writes to BackupStorage mig-azure, which is Azure Blob Storage, with its backup schedule daily.",
		},
		{
			name: "a disabled backup schedule and point-in-time recovery to Azure, with a backup there",
			objects: func(t *testing.T) objects {
				t.Helper()
				nightly := schedule("nightly", "mig-azure")
				nightly["enabled"] = false
				return installation(t).
					set(t, "DatabaseCluster", "mig-pg", []any{nightly}, "spec", "backup", "schedules").
					set(t, "DatabaseCluster", "mig-pg", map[string]any{"enabled": true, "backupStorageName": "mig-azure"}, "spec", "backup", "pitr").
					with(azureStorage(t, "mig-azure"), backupOf(t, "mig-pg", "mig-pg-1", "mig-azure", "Succeeded"))
			},
			want:    []found{{pg, AzureBackupStorage, Blocker}, {pg, AzureBackups, Warning}},
			message: "with its backup schedule nightly (disabled) and point-in-time recovery.",
		},
		{
			name: "point-in-time recovery turned off, on Azure storage",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).
					set(t, "DatabaseCluster", "mig-pg", map[string]any{"enabled": false, "backupStorageName": "mig-azure"}, "spec", "backup", "pitr").
					with(azureStorage(t, "mig-azure"))
			},
			want: []found{{installationScope, UnusedAzureBackupStorage, Warning}},
		},
		{
			name: "backups in Azure",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := installation(t).with(azureStorage(t, "mig-azure"))
				for _, name := range []string{"mig-pg-1", "mig-pg-2", "mig-pg-3", "mig-pg-4", "mig-pg-5"} {
					objs = objs.with(backupOf(t, "mig-pg", name, "mig-azure", "Succeeded"))
				}
				// A failed backup keeps nothing, and S3 is fine.
				return objs.with(backupOf(t, "mig-pg", "mig-pg-6", "mig-azure", "Failed"), backupOf(t, "mig-pg", "mig-pg-7", "mig-s3", "Succeeded"))
			},
			want: []found{{pg, AzureBackups, Warning}},
			message: "5 backups of the database (mig-pg-1, mig-pg-2, mig-pg-3 and 2 more) are kept in BackupStorage mig-azure, " +
				"which is Azure Blob Storage. v2 won't list them or restore from them. Their data stays in the Azure container " +
				"mig-backups: the upgrade doesn't touch it.",
		},
		{
			name: "a backup in Azure",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).
					set(t, "DatabaseClusterBackup", "mig-pxc-backup", "mig-azure", "spec", "backupStorageName").
					with(azureStorage(t, "mig-azure"))
			},
			want: []found{{pxc, AzureBackups, Warning}},
			message: "1 backup of the database (mig-pxc-backup) is kept in BackupStorage mig-azure, which is Azure Blob Storage. " +
				"v2 won't list it or restore from it. Its data stays in the Azure container mig-backups: the upgrade doesn't touch it.",
		},
		{
			name: "monitoring with PMM 3 and backups to S3",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "pxc", "percona/pmm-client:3", "pmmservertoken").
					set(t, "DatabaseCluster", "mig-pxc", []any{schedule("daily", "mig-s3")}, "spec", "backup", "schedules").
					set(t, "DatabaseCluster", "mig-pxc", map[string]any{"enabled": true, "backupStorageName": "mig-s3"}, "spec", "backup", "pitr")
			},
		},
		{
			name: "monitoring with PMM 3, as v1 records it",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "pxc", "", "pmmservertoken").
					set(t, "MonitoringConfig", "mig-pmm", "3.4.1", "status", "pmmServerVersion")
			},
		},
		{
			name: "monitoring with PMM 3, PostgreSQL and MongoDB",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := monitored(t, installation(t), "postgresql", "percona/pmm-client:3", "PMM_SERVER_TOKEN")
				return monitored(t, objs, "psmdb", "percona/pmm-client:3", "PMM_SERVER_TOKEN", "PMM_SERVER_API_KEY")
			},
		},
		{
			name: "monitoring with PMM 2, as v1 records it",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "pxc", "percona/pmm-client:3", "pmmservertoken").
					set(t, "MonitoringConfig", "mig-pmm", "2.44.1", "status", "pmmServerVersion")
			},
			want:    []found{{pxc, PMM2Monitoring, Blocker}},
			message: "The database is monitored with MonitoringConfig mig-pmm, of PMM server https://pmm.example.com, version 2.44.1.",
		},
		{
			name: "monitoring with a PMM 2 client",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "pxc", "percona/pmm-client:2.44.1", "pmmservertoken")
			},
			want:    []found{{pxc, PMM2Monitoring, Blocker}},
			message: "of PMM server https://pmm.example.com, and v1 runs the PMM 2 client percona/pmm-client:2.44.1 for it.",
		},
		{
			name: "monitoring with a PMM 2 API key",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "psmdb", "", "PMM_SERVER_API_KEY")
			},
			want: []found{{psmdb, PMM2Monitoring, Blocker}},
			message: "and v1 gave its PMM client a PMM 2 API key (PMM_SERVER_API_KEY, in Secret everest-secrets-mig-psmdb), " +
				"not a PMM 3 token.",
		},
		{
			name: "monitoring with neither a token nor an API key",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "pxc", "percona/pmm-client:3", "root")
			},
			want: []found{{pxc, PMMVersionUnknown, Warning}},
			message: "but v1 didn't record the version of the PMM server, and the database's PMM client doesn't tell whether it " +
				"is PMM 3: Secret everest-secrets-mig-pxc has neither a PMM 3 token (pmmservertoken) nor a PMM 2 API key (pmmserverkey).",
		},
		{
			name: "monitoring without the client's Secret",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "DatabaseCluster", "mig-pxc", "mig-pmm", "spec", "monitoring", "monitoringConfigName")
			},
			want:    []found{{pxc, PMMVersionUnknown, Warning}},
			message: "Secret everest-secrets-mig-pxc, of the client's credentials, doesn't exist.",
		},
		{
			name: "monitoring without the Percona custom resource",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).without("PerconaXtraDBCluster").
					set(t, "DatabaseCluster", "mig-pxc", "mig-pmm", "spec", "monitoring", "monitoringConfigName")
			},
			want: []found{{pxc, PerconaClusterMissing, Blocker}, {pxc, PMMVersionUnknown, Warning}},
		},
		{
			name: "monitoring with a PMM client of no Secret",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "DatabaseCluster", "mig-pg", "mig-pmm", "spec", "monitoring", "monitoringConfigName")
			},
			want:    []found{{pg, PMMVersionUnknown, Warning}},
			message: "its Percona custom resource names no Secret for the client's credentials.",
		},
		{
			name: "backups in progress",
			objects: func(t *testing.T) objects {
				t.Helper()
				deleting := copyOf(t, "dbb-pxc.yaml", v1test.DBNamespace, "mig-pxc-old")
				deleting.SetFinalizers([]string{"everest.percona.com/dbb-storage-protection"})
				deleting.SetDeletionTimestamp(&metav1.Time{Time: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)})
				return installation(t).
					with(withState(t, copyOf(t, "dbb-pxc.yaml", v1test.DBNamespace, "mig-pxc-new"), ""), deleting)
			},
			want:    []found{{pxc, BackupInProgress, Blocker}, {pxc, BackupInProgress, Blocker}},
			message: "DatabaseClusterBackup mig-pxc-new is in progress (not started yet).",
		},
		{
			name: "a restore in progress",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "DatabaseClusterRestore", "mig-pxc-restore", "Restoring", "status", "state")
			},
			want:    []found{{pxc, RestoreInProgress, Blocker}},
			message: "DatabaseClusterRestore mig-pxc-restore is in progress (Restoring).",
		},
		{
			name: "a data import v1 retries",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "DataImportJob", "mig-pg-import", "Error", "status", "state")
			},
			want:    []found{{pg, DataImportInProgress, Blocker}},
			message: "DataImportJob mig-pg-import is in progress (Error).",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := assessObjects(t, tc.objects(t))
			got := findings(a)
			assert.Equal(t, tc.want, got)
			for _, f := range allFindings(a) {
				// In v1, deleting a backup deletes its data, and deleting a
				// database deletes its backups.
				assert.NotContains(t, strings.ToLower(f.Remedy), "delet", "%s: no remedy may delete data", f.Code)
			}
			assert.Equal(t, slices.ContainsFunc(tc.want, func(f found) bool { return f.severity == Blocker }), a.Blocked)
			if tc.message == "" {
				return
			}
			var first Finding
			switch {
			case len(a.Findings) > 0:
				first = a.Findings[0]
			case slices.ContainsFunc(a.Engines, func(e EngineResult) bool { return len(e.Findings) > 0 }):
				first = a.Engines[slices.IndexFunc(a.Engines, func(e EngineResult) bool { return len(e.Findings) > 0 })].Findings[0]
			default:
				first = a.Databases[slices.IndexFunc(a.Databases, func(d DatabaseResult) bool { return len(d.Findings) > 0 })].Findings[0]
			}
			assert.Contains(t, first.Message, tc.message)
			assert.NotEmpty(t, first.Remedy)
			assert.Contains(t, first.Remedy, tc.remedy)
		})
	}
}

// monitored monitors the database of engine of objs with MonitoringConfig
// mig-pmm, as v1 sets it up: its Percona custom resource runs the PMM
// client image, and the Secret of the client's credentials has keys.
func monitored(t *testing.T, objs objects, engine, image string, keys ...string) objects {
	t.Helper()
	name := map[string]string{"pxc": "mig-pxc", "psmdb": "mig-psmdb", "postgresql": "mig-pg"}[engine]
	gvk, ok := inventory.Engine(engine).PerconaGVK()
	require.True(t, ok)
	secret := "everest-secrets-" + name
	objs = objs.set(t, "DatabaseCluster", name, "mig-pmm", "spec", "monitoring", "monitoringConfigName").
		set(t, gvk.Kind, name, true, "spec", "pmm", "enabled").
		set(t, gvk.Kind, name, image, "spec", "pmm", "image")
	if engine == "postgresql" {
		secret = name + "-pmm-secret"
		objs = objs.set(t, gvk.Kind, name, secret, "spec", "pmm", "secret")
	}
	return objs.with(v1test.NewSecret(v1test.DBNamespace, secret, keys...))
}

// pxcIn returns a DB namespace with a copy of the PXC database, run by the
// PXC operator of version.
func pxcIn(t *testing.T, namespace, version string) []client.Object {
	t.Helper()
	csv := copyOf(t, "csv-pxc.yaml", namespace, "percona-xtradb-cluster-operator.v"+version)
	require.NoError(t, unstructured.SetNestedField(csv.Object, version, "spec", "version"))
	return []client.Object{
		v1test.NewDBNamespace(namespace),
		csv,
		copyOf(t, "dc-pxc.yaml", namespace, "mig-pxc"),
		copyOf(t, "cr-pxc.yaml", namespace, "mig-pxc"),
	}
}

func TestPMMClientMajor(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		image     string
		wantMajor int
		wantOK    bool
	}{
		{image: "percona/pmm-client:3", wantMajor: 3, wantOK: true},
		{image: "percona/pmm-client:2.44.1", wantMajor: 2, wantOK: true},
		{image: "registry.example.com:5000/percona/pmm-client:3.4.1@sha256:0123", wantMajor: 3, wantOK: true},
		{image: "registry.example.com:5000/percona/pmm-client"},
		{image: "perconalab/pmm-client:dev-latest"},
		{image: ""},
	}
	for _, tc := range testCases {
		t.Run(tc.image, func(t *testing.T) {
			t.Parallel()
			major, ok := pmmClientMajor(tc.image)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantMajor, major)
		})
	}
}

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/apihealth"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

const gcsEndpoint = "https://storage.googleapis.com"

// gcsStorage returns mig-gcs, an S3 BackupStorage whose endpoint is Google
// Cloud Storage's.
func gcsStorage(t *testing.T) *unstructured.Unstructured {
	t.Helper()
	u := copyOf(t, "backupstorage-s3.yaml", v1test.DBNamespace, "mig-gcs")
	require.NoError(t, unstructured.SetNestedField(u.Object, gcsEndpoint, "spec", "endpointURL"))
	return u
}

// firstOf returns the first finding of code, failing the test if there is
// none.
func firstOf(t *testing.T, a *Assessment, code Code) Finding {
	t.Helper()
	fs := allFindings(a)
	i := slices.IndexFunc(fs, func(f Finding) bool { return f.Code == code })
	require.GreaterOrEqual(t, i, 0, "no %s in %v", code, findings(a))
	return fs[i]
}

func TestCheckGCSStorage(t *testing.T) {
	t.Parallel()

	const (
		pxc   = "database everest/mig-pxc"
		psmdb = "database everest/mig-psmdb"
		pg    = "database everest/mig-pg"
	)
	toGCS := func(t *testing.T, objs objects, name string) objects {
		t.Helper()
		return objs.set(t, "DatabaseCluster", name, []any{schedule("daily", "mig-gcs")}, "spec", "backup", "schedules")
	}
	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		want    []found
		message string
	}{
		{
			name: "MongoDB and PostgreSQL databases that write to it",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := installation(t).with(gcsStorage(t))
				objs = toGCS(t, objs, "mig-psmdb")
				return toGCS(t, objs, "mig-pg").
					set(t, "DatabaseCluster", "mig-pg", map[string]any{"enabled": true, "backupStorageName": "mig-gcs"}, "spec", "backup", "pitr")
			},
			want: []found{{pg, GCSStorage, Blocker}, {psmdb, GCSStorage, Blocker}},
			message: "The database writes to BackupStorage mig-gcs, which is Google Cloud Storage (https://storage.googleapis.com), " +
				"with its backup schedule daily and point-in-time recovery. v2 doesn't back PostgreSQL databases up to Google " +
				"Cloud Storage yet.",
		},
		{
			name: "a disabled schedule",
			objects: func(t *testing.T) objects {
				t.Helper()
				disabled := schedule("daily", "mig-gcs")
				disabled["enabled"] = false
				return installation(t).with(gcsStorage(t)).
					set(t, "DatabaseCluster", "mig-psmdb", []any{disabled}, "spec", "backup", "schedules")
			},
			want:    []found{{psmdb, GCSStorage, Blocker}},
			message: "with its backup schedule daily (disabled).",
		},
		{
			name: "a PXC database that writes to it",
			objects: func(t *testing.T) objects {
				t.Helper()
				return toGCS(t, installation(t).with(gcsStorage(t)), "mig-pxc")
			},
		},
		{
			name: "one no database writes to",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).with(gcsStorage(t))
			},
		},
		{
			name: "PITR that is off",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).with(gcsStorage(t)).
					set(t, "DatabaseCluster", "mig-pg", map[string]any{"enabled": false, "backupStorageName": "mig-gcs"}, "spec", "backup", "pitr")
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := assessObjects(t, tc.objects(t))
			assert.Equal(t, tc.want, findings(a))
			assert.Equal(t, len(tc.want) > 0, a.Blocked)
			if tc.message == "" {
				return
			}
			f := firstOf(t, a, GCSStorage)
			assert.Contains(t, f.Message, tc.message)
			assert.Contains(t, f.Remedy, "Amazon S3 or another S3-compatible storage")
			assert.NotContains(t, strings.ToLower(f.Remedy), "delet")
		})
	}

	t.Run("can't be ignored", func(t *testing.T) {
		t.Parallel()
		assert.False(t, Ignorable(GCSStorage))
		_, err := ParseIgnored([]string{string(GCSStorage)})
		require.ErrorIs(t, err, ErrNotIgnorable)
	})
}

// sharding is the spec.sharding of a DatabaseCluster with two shards and
// configServers config servers.
func sharding(configServers int64) map[string]any {
	return map[string]any{"enabled": true, "shards": int64(2), "configServer": map[string]any{"replicas": configServers}}
}

func TestCheckProviderAdmission(t *testing.T) {
	t.Parallel()

	const psmdb = "database everest/mig-psmdb"
	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		want    []found
		message string
		remedy  string
	}{
		{
			name:    "as v1 left it",
			objects: providerReady,
		},
		{
			name: "an even number of members",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).set(t, "DatabaseCluster", "mig-psmdb", int64(2), "spec", "engine", "replicas")
			},
			want:    []found{{psmdb, NotAdmittedByProvider, Blocker}},
			message: "provider-percona-server-mongodb 0.7.0 admits an odd number of members, and the database has 2.",
			remedy:  "In v1, scale the database to 1 or 3 nodes. Then run assess again.",
		},
		{
			name: "a name too long",
			objects: func(t *testing.T) objects {
				t.Helper()
				const name = "a-mongodb-name-too-long"
				dc := copyOf(t, "dc-psmdb.yaml", v1test.DBNamespace, name)
				require.NoError(t, unstructured.SetNestedField(dc.Object, "600m", "spec", "engine", "resources", "cpu"))
				return providerReady(t).with(dc, copyOf(t, "cr-psmdb.yaml", v1test.DBNamespace, name))
			},
			want:    []found{{"database everest/a-mongodb-name-too-long", NotAdmittedByProvider, Blocker}},
			message: "provider-percona-server-mongodb 0.7.0 admits a name of at most 22 characters, and a-mongodb-name-too-long has 23.",
			remedy:  "restore a backup of it into a new database whose name has at most 22 characters",
		},
		{
			name: "one config server for shards of three members",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).
					set(t, "DatabaseCluster", "mig-psmdb", int64(3), "spec", "engine", "replicas").
					set(t, "DatabaseCluster", "mig-psmdb", sharding(1), "spec", "sharding")
			},
			want: []found{{psmdb, NotAdmittedByProvider, Blocker}},
			message: "provider-percona-server-mongodb 0.7.0 admits at least 3 config servers when the shards have more than one " +
				"member, and the database has 1.",
			remedy: "In v1, scale the config servers to 3.",
		},
		{
			name: "an even number of config servers",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).set(t, "DatabaseCluster", "mig-psmdb", sharding(2), "spec", "sharding")
			},
			want:    []found{{psmdb, NotAdmittedByProvider, Blocker}},
			message: "provider-percona-server-mongodb 0.7.0 admits an odd number of config servers, and the database has 2.",
			remedy:  "In v1, scale the config servers to 1 or 3.",
		},
		{
			name: "below the minimum CPU too",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).set(t, "DatabaseCluster", "mig-psmdb", int64(2), "spec", "engine", "replicas")
			},
			want: []found{
				{psmdb, ResourcesBelowProviderMinimum, Blocker},
				{psmdb, NotAdmittedByProvider, Blocker},
			},
			message: "admits an odd number of members",
		},
		{
			name: "a PXC database of an even number of members",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).set(t, "DatabaseCluster", "mig-pxc", int64(2), "spec", "engine", "replicas")
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := assessWithProviders(t, tc.objects(t), selection{})
			assert.Equal(t, tc.want, findings(a))
			if tc.message == "" {
				return
			}
			f := firstOf(t, a, NotAdmittedByProvider)
			assert.Contains(t, f.Message, tc.message)
			assert.Contains(t, f.Remedy, tc.remedy)
		})
	}
}

func TestCheckPMMServer(t *testing.T) {
	t.Parallel()

	const pxc = "database everest/mig-pxc"
	pmm3Client := func(t *testing.T) objects {
		t.Helper()
		return monitored(t, installation(t), "pxc", "percona/pmm-client:3", "pmmservertoken")
	}
	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		// servers is what the PMM servers answered; nil when assess
		// didn't ask.
		servers map[string]PMMServer
		want    []found
		message string
		remedy  string
	}{
		{
			name:    "PMM 2, with the PMM 3 credentials v1 1.17 and 1.18 write",
			objects: pmm3Client,
			servers: map[string]PMMServer{"everest/mig-pmm": {Version: "2.44.1"}},
			want:    []found{{pxc, PMM2Monitoring, Blocker}},
			message: "The database is monitored with MonitoringConfig mig-pmm, of PMM server https://pmm.example.com, which " +
				"answers that it is version 2.44.1. v2 supports PMM 3 only.",
			remedy: "Upgrade the PMM server to PMM 3, or turn monitoring off for the database in v1. Then run assess again.",
		},
		{
			name: "PMM 2, even when v1 recorded PMM 3",
			objects: func(t *testing.T) objects {
				t.Helper()
				return pmm3Client(t).set(t, "MonitoringConfig", "mig-pmm", "3.4.1", "status", "pmmServerVersion")
			},
			servers: map[string]PMMServer{"everest/mig-pmm": {Version: "2.44.1"}},
			want:    []found{{pxc, PMM2Monitoring, Blocker}},
		},
		{
			name:    "PMM 3",
			objects: pmm3Client,
			servers: map[string]PMMServer{"everest/mig-pmm": {Version: "3.4.1"}},
		},
		{
			name: "PMM 3, with a client v1 set up for PMM 2",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "psmdb", "", "PMM_SERVER_API_KEY")
			},
			servers: map[string]PMMServer{"everest/mig-pmm": {Version: "3.4.1"}},
			want:    []found{{"database everest/mig-psmdb", PMM2Monitoring, Blocker}},
			message: "and v1 gave its PMM client a PMM 2 API key",
		},
		{
			name: "PMM 3, with a client that tells nothing",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "pxc", "percona/pmm-client:3", "root")
			},
			servers: map[string]PMMServer{"everest/mig-pmm": {Version: "3.4.1"}},
		},
		{
			name:    "unreachable",
			objects: pmm3Client,
			servers: map[string]PMMServer{"everest/mig-pmm": {Error: "GET https://pmm.example.com/v1/version: i/o timeout"}},
			want:    []found{{pxc, PMMVersionUnknown, Warning}},
			message: "but v1 didn't record the version of the PMM server, and assess couldn't learn it from the server: GET " +
				"https://pmm.example.com/v1/version: i/o timeout.",
			remedy: "Run assess where it can reach the PMM server",
		},
		{
			name: "unreachable, with a PMM 2 client",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, installation(t), "pxc", "percona/pmm-client:2.44.1", "pmmservertoken")
			},
			servers: map[string]PMMServer{"everest/mig-pmm": {Error: "connection refused"}},
			want:    []found{{pxc, PMM2Monitoring, Blocker}, {pxc, PMMVersionUnknown, Warning}},
		},
		{
			name: "unreachable, with PMM 2 as v1 records it",
			objects: func(t *testing.T) objects {
				t.Helper()
				return pmm3Client(t).set(t, "MonitoringConfig", "mig-pmm", "2.44.1", "status", "pmmServerVersion")
			},
			servers: map[string]PMMServer{"everest/mig-pmm": {Error: "connection refused"}},
			want:    []found{{pxc, PMM2Monitoring, Blocker}},
		},
		{
			name:    "an answer that isn't a version",
			objects: pmm3Client,
			servers: map[string]PMMServer{"everest/mig-pmm": {Version: "next"}},
			want:    []found{{pxc, PMMVersionUnknown, Warning}},
			message: `assess couldn't learn it from the server: it answered the version "next", which isn't a version.`,
		},
		{
			name:    "not asked",
			objects: pmm3Client,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := Assess(&Input{Inventory: discover(t, tc.objects(t)), ReleaseName: v1test.ReleaseName, PMMServers: tc.servers})
			assert.Equal(t, tc.want, findings(a))
			assert.Equal(t, tc.servers, a.PMMServers)
			if tc.message == "" && tc.remedy == "" {
				return
			}
			f := firstOf(t, a, tc.want[0].code)
			assert.Contains(t, f.Message, tc.message)
			assert.Contains(t, f.Remedy, tc.remedy)
		})
	}
}

func TestCheckGitOps(t *testing.T) {
	t.Parallel()

	const installationScope = "installation"
	annotate := func(t *testing.T, objs objects, kind, name, key, value string) objects {
		t.Helper()
		u := objs.find(t, kind, name)
		a := u.GetAnnotations()
		if a == nil {
			a = make(map[string]string)
		}
		a[key] = value
		u.SetAnnotations(a)
		return objs
	}
	label := func(t *testing.T, objs objects, kind, name, key, value string) objects {
		t.Helper()
		u := objs.find(t, kind, name)
		l := u.GetLabels()
		if l == nil {
			l = make(map[string]string)
		}
		l[key] = value
		u.SetLabels(l)
		return objs
	}
	labelNamespace := func(objs objects, name, key, value string) objects {
		for _, o := range objs {
			if ns, ok := o.(*corev1.Namespace); ok && ns.Name == name {
				if ns.Labels == nil {
					ns.Labels = make(map[string]string)
				}
				ns.Labels[key] = value
			}
		}
		return objs
	}
	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		want    []found
		message string
		remedy  string
	}{
		{
			name: "Argo CD, by annotation and by label",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := annotate(t, installation(t), "DatabaseCluster", "mig-pxc", "argocd.argoproj.io/tracking-id", "dbs:everest.percona.com/DatabaseCluster:everest/mig-pxc")
				objs = label(t, objs, "MonitoringConfig", "mig-pmm", "app.kubernetes.io/instance", "dbs")
				return labelNamespace(objs, "everest", "argocd.argoproj.io/instance", "namespaces")
			},
			want: []found{{installationScope, GitOpsManaged, Warning}},
			message: "Argo CD manages v1 objects that the migration removes or changes: Namespace everest (label " +
				"argocd.argoproj.io/instance), DatabaseCluster everest/mig-pxc (annotation argocd.argoproj.io/tracking-id), " +
				"MonitoringConfig everest/mig-pmm (label app.kubernetes.io/instance=dbs, which Argo CD tracks by default and " +
				"other tools set too). While it runs, it will fight the migration",
			remedy: "turn automated sync off in the Applications that manage them",
		},
		{
			name: "Flux and Argo CD",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := label(t, installation(t), "BackupStorage", "mig-s3", "kustomize.toolkit.fluxcd.io/name", "storages")
				return annotate(t, objs, "DatabaseCluster", "mig-pg", "argocd.argoproj.io/sync-options", "Prune=false")
			},
			want: []found{{installationScope, GitOpsManaged, Warning}, {installationScope, GitOpsManaged, Warning}},
		},
		{
			name: "Flux",
			objects: func(t *testing.T) objects {
				t.Helper()
				return label(t, installation(t), "BackupStorage", "mig-s3", "helm.toolkit.fluxcd.io/name", "storages")
			},
			want:    []found{{installationScope, GitOpsManaged, Warning}},
			message: "Flux manages v1 objects that the migration removes or changes: BackupStorage everest/mig-s3 (label helm.toolkit.fluxcd.io/name).",
			remedy:  "suspend the Flux Kustomizations and HelmReleases that manage them",
		},
		{
			name: "Flux, by annotation",
			objects: func(t *testing.T) objects {
				t.Helper()
				return annotate(t, installation(t), "MonitoringConfig", "mig-pmm", "kustomize.toolkit.fluxcd.io/checksum", "x")
			},
			want:    []found{{installationScope, GitOpsManaged, Warning}},
			message: "Flux manages v1 objects that the migration removes or changes: MonitoringConfig everest/mig-pmm (annotation kustomize.toolkit.fluxcd.io/checksum).",
		},
		{
			name: "a Flux HelmRelease of v1",
			objects: func(t *testing.T) objects {
				t.Helper()
				rel := v1test.NewHelmRelease(v1test.ReleaseName, 2, release.StatusDeployed, v1test.Version)
				rel.Manifest = "---\n# Source: everest/templates/namespace.yaml\n---\napiVersion: apps/v1\nkind: Deployment\n" +
					"metadata:\n  name: everest-server\n  labels:\n    app.kubernetes.io/instance: everest\n" +
					"    helm.toolkit.fluxcd.io/name: everest\n    helm.toolkit.fluxcd.io/namespace: flux-system\n"
				return installation(t).withReleases(t, rel)
			},
			want: []found{{installationScope, GitOpsManaged, Warning}},
			message: "Flux manages v1 objects that the migration removes or changes: the Helm release everest-system/everest of " +
				"OpenEverest v1 (label helm.toolkit.fluxcd.io/name on its Deployment everest-server).",
			remedy: "flux suspend helmrelease <name>",
		},
		{
			name: "Rancher Fleet",
			objects: func(t *testing.T) objects {
				t.Helper()
				return labelNamespace(installation(t), v1test.SystemNamespace, "objectset.rio.cattle.io/hash", "0123")
			},
			want: []found{{installationScope, GitOpsManaged, Warning}},
			message: "Rancher Fleet manages v1 objects that the migration removes or changes: Namespace everest-system (label " +
				"objectset.rio.cattle.io/hash).",
			remedy: "pause the Fleet GitRepos that deploy them (spec.paused: true)",
		},
		{
			name: "more objects than a finding names",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := installation(t)
				for _, dc := range []string{"mig-pxc", "mig-psmdb", "mig-pg"} {
					objs = annotate(t, objs, "DatabaseCluster", dc, "argocd.argoproj.io/tracking-id", "dbs:"+dc)
				}
				objs = annotate(t, objs, "BackupStorage", "mig-s3", "argocd.argoproj.io/tracking-id", "dbs:s3")
				objs = annotate(t, objs, "MonitoringConfig", "mig-pmm", "argocd.argoproj.io/tracking-id", "dbs:pmm")
				return labelNamespace(objs, "everest", "argocd.argoproj.io/instance", "namespaces")
			},
			want: []found{{installationScope, GitOpsManaged, Warning}},
			message: "Argo CD manages v1 objects that the migration removes or changes: Namespace everest (label " +
				"argocd.argoproj.io/instance), DatabaseCluster everest/mig-pg (annotation argocd.argoproj.io/tracking-id), " +
				"DatabaseCluster everest/mig-psmdb (annotation argocd.argoproj.io/tracking-id), DatabaseCluster everest/mig-pxc " +
				"(annotation argocd.argoproj.io/tracking-id), BackupStorage everest/mig-s3 (annotation " +
				"argocd.argoproj.io/tracking-id) and 1 more.",
		},
		{
			name: "Helm, which applies once",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := label(t, installation(t), "MonitoringConfig", "mig-pmm", "app.kubernetes.io/instance", "everest")
				return annotate(t, objs, "MonitoringConfig", "mig-pmm", "meta.helm.sh/release-name", "everest")
			},
		},
		{
			name: "kubectl apply, which applies once",
			objects: func(t *testing.T) objects {
				t.Helper()
				return annotate(t, installation(t), "DatabaseCluster", "mig-pxc", corev1.LastAppliedConfigAnnotation, "{}")
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := assessObjects(t, tc.objects(t))
			assert.Equal(t, tc.want, findings(a))
			assert.False(t, a.Blocked, "GitOps controllers warn only")
			if tc.message == "" {
				return
			}
			f := firstOf(t, a, GitOpsManaged)
			assert.Contains(t, f.Message, tc.message)
			assert.Contains(t, f.Remedy, tc.remedy)
		})
	}
}

func TestCheckGCSBackups(t *testing.T) {
	t.Parallel()

	const pg = "database everest/mig-pg"
	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		want    []found
		message string
	}{
		{
			name: "backups of a PostgreSQL database",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).with(gcsStorage(t),
					backupOf(t, "mig-pg", "mig-pg-1", "mig-gcs", "Succeeded"),
					backupOf(t, "mig-pg", "mig-pg-2", "mig-gcs", "Succeeded"),
					// A failed backup keeps nothing.
					backupOf(t, "mig-pg", "mig-pg-3", "mig-gcs", "Failed"),
				)
			},
			want: []found{{pg, GCSBackups, Warning}},
			message: "2 backups of the database (mig-pg-1, mig-pg-2) are kept in BackupStorage mig-gcs, which is Google Cloud " +
				"Storage. v2 lists them, but can't restore a PostgreSQL database from Google Cloud Storage yet. Their data " +
				"stays in the bucket mig-backups: the upgrade doesn't touch it.",
		},
		{
			name: "a backup of a PXC database",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).
					set(t, "DatabaseClusterBackup", "mig-pxc-backup", "mig-gcs", "spec", "backupStorageName").
					with(gcsStorage(t))
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := assessObjects(t, tc.objects(t))
			assert.Equal(t, tc.want, findings(a))
			assert.False(t, a.Blocked)
			if tc.message == "" {
				return
			}
			f := firstOf(t, a, GCSBackups)
			assert.Equal(t, tc.message, f.Message)
			assert.Contains(t, f.Remedy, "take a new backup of the database to Amazon S3")
		})
	}
}

// TestPinWithAnUnknownAdoptionStatus warns about a pinned release that the
// Plugin Hub index gives a status this tool doesn't know.
func TestPinWithAnUnknownAdoptionStatus(t *testing.T) {
	t.Parallel()

	sel := &providers.Selection{
		Extension: providers.PXC, Name: "provider-percona-xtradb-cluster", Pin: "0.6.0",
		Chosen: &providers.Release{Version: "0.6.0"}, AdoptionStatus: "risky",
	}
	fs := belowFloor(sel)
	require.Len(t, fs, 1)
	assert.Equal(t, ProviderPinBelowFloor, fs[0].Code)
	assert.Equal(t, Warning, fs[0].Severity)
	assert.Equal(t, `provider-percona-xtradb-cluster 0.6.0, pinned with --provider pxc=0.6.0, has the adoption status "risky" `+
		"in the Plugin Hub index, which this version of the tool doesn't know.", fs[0].Message,
	)
	assert.Equal(t, remedyProviderPinBelowFloor, fs[0].Remedy)

	sel.BelowFloor, sel.Floor = true, providers.Floor{Version: "0.7.0", PinRisk: "Mind X."}
	fs = belowFloor(sel)
	require.Len(t, fs, 1)
	assert.Equal(t, "provider-percona-xtradb-cluster 0.6.0, pinned with --provider pxc=0.6.0, is below the adoption-ready "+
		"floor: 0.7.0 is the oldest release adoption is known to work with, and has the adoption status \"risky\" in the "+
		"Plugin Hub index, which this version of the tool doesn't know.", fs[0].Message,
	)
	assert.Equal(t, remedyProviderPinBelowFloor+" Mind X.", fs[0].Remedy)

	assert.Empty(t, belowFloor(&providers.Selection{Chosen: &providers.Release{Version: "0.6.0"}}))
}

func TestCheckAPIHealth(t *testing.T) {
	t.Parallel()

	const installationScope = "installation"
	health := &apihealth.Report{
		Groups: []apihealth.Group{{GroupVersion: "stale.example.com/v1", Error: "stale GroupVersion discovery"}},
		APIServices: []apihealth.APIService{
			{Name: "v1beta1.metrics.k8s.io", Service: "kube-system/metrics-server", Reason: "MissingEndpoints", Message: "no endpoints"},
		},
		Webhooks: []apihealth.Webhook{
			{
				Kind: "ValidatingWebhookConfiguration", Configuration: "leftover", Name: "v.leftover.example.com",
				Service: "leftover/leftover-webhook", ServiceMissing: true, FailurePolicy: "Fail",
			},
			{
				Kind: "MutatingWebhookConfiguration", Configuration: "injector", Name: "m.injector.example.com",
				Service: "injector/injector", FailurePolicy: "Ignore",
			},
		},
	}
	in := &Input{Inventory: discover(t, installation(t)), ReleaseName: v1test.ReleaseName, APIHealth: health}
	a := Assess(in)
	assert.Equal(t, []found{
		{installationScope, APIGroupDiscoveryFailed, Warning},
		{installationScope, APIServiceUnavailable, Warning},
		{installationScope, WebhookServiceUnavailable, Warning},
		{installationScope, WebhookServiceUnavailable, Warning},
	}, findings(a),
	)
	assert.False(t, a.Blocked, "warnings only")
	assert.Equal(t, health, a.APIHealth)

	fs := checkAPIHealth(in)
	require.Len(t, fs, 4)
	const pre = " The migration's switch works around it, as it was broken before switch started, but the cluster has this " +
		"problem already, migration or not."
	assert.Equal(t, "Discovery of the API group version stale.example.com/v1 fails: stale GroupVersion discovery. Tools that "+
		"read every API of the cluster, such as kubectl api-resources, Helm and the deletion of namespaces, fail or stall on "+
		"it too."+pre, fs[0].Message,
	)
	assert.Equal(t, "APIService v1beta1.metrics.k8s.io, served by Service kube-system/metrics-server, isn't Available "+
		"(MissingEndpoints: no endpoints), so the API it registers doesn't answer."+pre, fs[1].Message,
	)
	assert.Contains(t, fs[1].Remedy, "kubectl describe apiservice v1beta1.metrics.k8s.io")
	assert.Equal(t, "The webhook v.leftover.example.com of ValidatingWebhookConfiguration leftover calls Service "+
		"leftover/leftover-webhook, which doesn't exist. Its failure policy is Fail, so it refuses every request it "+
		"matches."+pre, fs[2].Message,
	)
	assert.Equal(t, "The webhook m.injector.example.com of MutatingWebhookConfiguration injector calls Service "+
		"injector/injector, which has no ready endpoints. Its failure policy is Ignore, so the requests it matches go "+
		"through unchecked."+pre, fs[3].Message,
	)
	for _, f := range fs {
		assert.True(t, strings.HasPrefix(f.Remedy, "Nothing blocks the migration."), f.Code)
	}

	assert.Empty(t, checkAPIHealth(&Input{APIHealth: &apihealth.Report{}}))
	assert.Empty(t, checkAPIHealth(&Input{}))

	unchecked := checkAPIHealth(&Input{APIHealth: &apihealth.Report{Error: "list APIServices: forbidden"}})
	require.Len(t, unchecked, 1, "a check that can't be made says so")
	assert.Equal(t, APIHealthUnchecked, unchecked[0].Code)
	assert.Equal(t, Warning, unchecked[0].Severity)
	assert.Equal(t, "The cluster's API couldn't be checked for what is broken already (API group versions whose discovery "+
		"fails, APIServices that aren't Available, admission webhooks whose Service is missing), so none is reported: "+
		"list APIServices: forbidden.", unchecked[0].Message,
	)
	assert.True(t, strings.HasPrefix(unchecked[0].Remedy, "Nothing blocks the migration."))
}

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

package planfile

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

func TestLockRoundTrip(t *testing.T) {
	t.Parallel()

	workdir := t.TempDir()
	_, _, err := ReadLock(workdir)
	require.ErrorIs(t, err, fs.ErrNotExist)

	want := &Lock{
		Cluster:   report.Cluster{UID: "u1", Namespace: "everest-system", Release: "everest-system"},
		CreatedAt: time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC),
		Core:      ChartLock{Release: "everest-system", Chart: "https://openeverest.github.io/helm-charts/openeverest", Version: "2.0.0", File: ChartFile("openeverest", "2.0.0")},
		Extensions: []ChartLock{{
			Extension: "pxc", Release: "provider-percona-xtradb-cluster", Chart: "oci://ghcr.io/openeverest/charts/provider-percona-xtradb-cluster",
			Version: "0.6.0", File: ChartFile("provider-percona-xtradb-cluster", "0.6.0"), OperatorVersion: "1.19.0",
		}},
		V1: V1Lock{
			Version: "1.18.0",
			Releases: []V1Release{{
				Name: "everest-system", Namespace: "everest-system", Revision: 1, Chart: "openeverest", Version: "1.18.0",
				Record: kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "everest-system", Name: "sh.helm.release.v1.everest-system.v1", UID: "r1"},
			}},
			DBNamespaces: []string{"db-a"},
		},
	}
	require.NoError(t, WriteLock(workdir, want))
	got, sum, err := ReadLock(workdir)
	require.NoError(t, err)
	assert.Equal(t, LockSchemaVersion, got.SchemaVersion)
	assert.Equal(t, want, got)
	assert.Len(t, sum, 64)
	assert.Equal(t, "charts/openeverest-2.0.0.tgz", got.Core.File)
	assert.Len(t, got.Charts(), 2)

	fi, err := os.Stat(filepath.Join(workdir, LockFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	require.NoError(t, os.WriteFile(filepath.Join(workdir, LockFile), []byte(`{"schemaVersion":7}`), 0o600))
	_, _, err = ReadLock(workdir)
	require.ErrorIs(t, err, report.ErrPrecondition)
}

func TestVerifyChart(t *testing.T) {
	t.Parallel()

	workdir := t.TempDir()
	c := ChartLock{Chart: "openeverest", Version: "2.0.0", File: ChartFile("openeverest", "2.0.0")}
	require.ErrorIs(t, VerifyChart(workdir, c), fs.ErrNotExist)

	require.NoError(t, os.MkdirAll(filepath.Join(workdir, ChartsDir), 0o700))
	require.NoError(t, os.WriteFile(c.Path(workdir), []byte("chart"), 0o600))
	sum, err := FileSHA256(c.Path(workdir))
	require.NoError(t, err)
	c.ArchiveSHA256 = sum
	require.NoError(t, VerifyChart(workdir, c))

	require.NoError(t, os.WriteFile(c.Path(workdir), []byte("tampered"), 0o600))
	require.ErrorIs(t, VerifyChart(workdir, c), ErrChartDigest)
}

func object(apiVersion, kind, namespace, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	u.SetNamespace(namespace)
	u.SetName(name)
	return u
}

func TestPlanRoundTrip(t *testing.T) {
	t.Parallel()

	workdir := t.TempDir()
	_, _, err := ReadPlan(workdir)
	require.ErrorIs(t, err, fs.ErrNotExist)

	inst := object("core.openeverest.io/v1alpha1", "Instance", "db-a", "orders")
	require.NoError(t, unstructured.SetNestedField(inst.Object, "percona-xtradb-cluster", "spec", "provider"))
	p := &Plan{
		Instances:              []*unstructured.Unstructured{inst},
		BackupStorages:         []*unstructured.Unstructured{object("backup.openeverest.io/v1alpha1", "BackupStorage", "db-a", "s3")},
		MonitoringDestinations: []*unstructured.Unstructured{object("monitoring.openeverest.io/v1alpha1", "MonitoringDestination", "db-a", "pmm")},
		PlatformConfigMaps:     []*unstructured.Unstructured{object("v1", "ConfigMap", "everest-system", "everest-rbac")},
		Secrets: Secrets{
			Changes: []SecretChange{{
				Namespace: "db-a", Name: "s3-creds", Labels: map[string]string{"a": "b"},
				RemoveOwnerReferences: []metav1.OwnerReference{{APIVersion: "everest.percona.com/v1alpha1", Kind: "BackupStorage", Name: "bs1", UID: "uid-bs1"}},
				Storages:              []string{"bs1"},
			}},
		},
		Databases: []DatabasePlan{
			{Namespace: "db-b", Name: "users", Engine: "psmdb", Instance: InstancePath("db-b", "users")},
			{
				Namespace: "db-a", Name: "orders", Engine: "pxc", Instance: InstancePath("db-a", "orders"),
				Handover:   []kube.ObjRef{{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster", Namespace: "db-a", Name: "orders", UID: "cr1"}},
				StripPaths: []string{"/spec/backup/storages"},
				SecretCopies: []SecretCopy{{
					SecretCopy: instance.SecretCopy{
						Namespace: "db-a", Source: "everest-secrets-orders", Target: "orders-credentials", Holds: "the users' credentials",
					},
					SourceSHA256: "9c1e",
				}},
				InitImagePin: &PinPlan{Field: "/spec/initContainer/image", Image: "percona/pxc-operator:1.19.0"},
				Restarts:     RestartImpact{Replicas: 3, Pods: 5, Reasons: []string{"pod labels change"}},
				Dropped:      []Note{{Object: "DatabaseCluster db-a/orders", Field: "spec.proxy.expose", Message: "dropped"}},
			},
		},
		Actions: []Action{{Phase: "switch", Step: "remove-olm", Verb: VerbDelete, Object: kube.ObjRef{Kind: "Subscription", Namespace: "db-a", Name: "pxc"}, Why: "OLM"}},
	}
	sum, err := WritePlan(workdir, p)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(workdir, PlanDir, "instances", "db-a", "orders.yaml"))
	assert.FileExists(t, filepath.Join(workdir, PlanDir, "platform", "configmaps", "everest-rbac.yaml"))
	assert.FileExists(t, filepath.Join(workdir, PlanDir, "databases", "db-a", "orders.json"))

	got, gotSum, err := ReadPlan(workdir)
	require.NoError(t, err)
	assert.Equal(t, sum, gotSum)
	assert.Equal(t, "db-a/orders", got.Databases[0].Key(), "sorted")
	assert.Equal(t, p.Databases[1], got.Databases[0])
	assert.Equal(t, p.Secrets, got.Secrets)
	assert.Equal(t, p.Actions, got.Actions)
	require.Len(t, got.Instances, 1)
	assert.Equal(t, inst.Object, got.Instances[0].Object)
	assert.Len(t, got.BackupStorages, 1)
	assert.Len(t, got.MonitoringDestinations, 1)
	assert.Len(t, got.PlatformConfigMaps, 1)

	hash, err := HashPlan(workdir)
	require.NoError(t, err)
	assert.Equal(t, sum, hash)

	// A plan written again replaces the directory: no stale file stays,
	// and the hash follows the content.
	p.Instances = nil
	sum2, err := WritePlan(workdir, p)
	require.NoError(t, err)
	assert.NotEqual(t, sum, sum2)
	assert.NoFileExists(t, filepath.Join(workdir, PlanDir, "instances", "db-a", "orders.yaml"))
	entries, err := os.ReadDir(workdir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary directory is left")

	require.NoError(t, os.WriteFile(filepath.Join(workdir, PlanDir, ActionsFile), []byte("[]\n"), 0o600))
	hash, err = HashPlan(workdir)
	require.NoError(t, err)
	assert.NotEqual(t, sum2, hash, "an edit changes the hash")
}

// TestPlanWithImportsRefused: a plan an older version of the tool wrote,
// whose databases list the storages adopt imported v1's backups from, is
// refused rather than read without the backups to convert.
func TestPlanWithImportsRefused(t *testing.T) {
	t.Parallel()

	workdir := t.TempDir()
	p := &Plan{Databases: []DatabasePlan{{
		Namespace: "db-a", Name: "orders", Engine: "pxc", Instance: InstancePath("db-a", "orders"),
		Backup: &BackupPlan{Storages: []string{"s3"}, Converts: []string{"s3"}},
	}}}
	_, err := WritePlan(workdir, p)
	require.NoError(t, err)
	_, _, err = ReadPlan(workdir)
	require.NoError(t, err)

	file := filepath.Join(workdir, PlanDir, DatabasesDir, "db-a", "orders.json")
	old := `{"namespace":"db-a","name":"orders","engine":"pxc","instance":"instances/db-a/orders.yaml",` +
		`"backup":{"storages":["s3"],"imports":["s3"]}}`
	require.NoError(t, os.WriteFile(file, []byte(old), 0o600))
	_, _, err = ReadPlan(workdir)
	require.ErrorIs(t, err, report.ErrPrecondition)
	require.ErrorContains(t, err, "databases/db-a/orders.json")
	require.ErrorContains(t, err, "run plan again")
}

func TestPlanDuplicate(t *testing.T) {
	t.Parallel()

	o := object("core.openeverest.io/v1alpha1", "Instance", "db-a", "orders")
	_, err := WritePlan(t.TempDir(), &Plan{Instances: []*unstructured.Unstructured{o, o}})
	require.ErrorContains(t, err, "two objects of the plan are instances/db-a/orders.yaml")
}

func TestPITRWindow(t *testing.T) {
	t.Parallel()

	roll := "until v2's first full backup completes, after the adoption has rolled the database's pods (a few minutes, up to about 20 for PXC)"
	assert.Equal(t, roll, (&PITRPlan{Storage: "s3"}).Window())
	want := roll + " and the backup has run, about 2m35s as v1's last one did"
	assert.Equal(t, want, (&PITRPlan{Storage: "s3", LastBackupSeconds: 155}).Window())
}

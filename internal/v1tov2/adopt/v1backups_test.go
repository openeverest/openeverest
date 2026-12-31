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
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// importerPath returns the path the provider's importer records for the
// backup it finds by the object key, relative to the storage's prefix,
// with the backup set label for PostgreSQL. Each case is the importer's
// own, in internal/provider/backup_import.go of the release the tool
// selects:
//
//   - provider-percona-xtradb-cluster 0.6: <backup>.md5, minus .md5;
//   - provider-percona-server-mongodb 0.6.2 and 0.7: <backup>.pbm.json,
//     minus .pbm.json;
//   - provider-percona-postgresql 0.8: <repository>/backup/db/backup.info,
//     the repository joined with the label of each backup set it lists.
func importerPath(engine inventory.Engine, key, label string) string {
	switch engine {
	case inventory.EnginePXC:
		return strings.TrimSuffix(key, ".md5")
	case inventory.EnginePSMDB:
		return strings.TrimSuffix(key, ".pbm.json")
	case inventory.EnginePostgreSQL:
		return path.Join(strings.TrimSuffix(strings.TrimSuffix(key, "backup/db/backup.info"), "/"), label)
	}
	return ""
}

// TestV1BackupPath checks, for each engine, that the path the tool
// computes from what v1 records of a backup is the path the provider's
// importer records for the same data. Each case lays the backup out as v1
// and its operator do: v1 has the operator write under
// <cluster>/<cluster UID> of the bucket (BackupStoragePrefix in v1's
// operator), and the operator records the destination.
func TestV1BackupPath(t *testing.T) {
	t.Parallel()

	const uid = "8c5ee3a8-5e2e-4bb8-9ea4-6a4f4b0d1b51"
	root := backupv1.ObjectStoreLocation{Bucket: "bucket-1"}
	// A v1 bucket with a path, "bucket-2/team", is the bucket with that
	// prefix in v2: the importer's keys are relative to it.
	prefixed := backupv1.ObjectStoreLocation{Bucket: "bucket-2", Prefix: "team"}
	for _, tc := range []struct {
		name   string
		engine inventory.Engine
		loc    backupv1.ObjectStoreLocation
		// destination is the DatabaseClusterBackup's status.destination,
		// label the PerconaPGBackup's status.backupName, and key the
		// object the importer finds the backup by.
		destination, label, key string
	}{
		{
			// The PXC operator's SetS3Destination of its storage's bucket,
			// <bucket>/<cluster>/<UID>, and of <cluster>-<time>-full.
			name: "PXC", engine: inventory.EnginePXC, loc: root,
			destination: "s3://bucket-1/pxc-haproxy/" + uid + "/pxc-haproxy-2026-12-21-13:56:00-full",
			key:         "pxc-haproxy/" + uid + "/pxc-haproxy-2026-12-21-13:56:00-full.md5",
		},
		{
			name: "PXC under a prefix", engine: inventory.EnginePXC, loc: prefixed,
			destination: "s3://bucket-2/team/pxc-proxysql/" + uid + "/pxc-proxysql-2026-12-21-13:56:00-full",
			key:         "pxc-proxysql/" + uid + "/pxc-proxysql-2026-12-21-13:56:00-full.md5",
		},
		{
			// The PSMDB operator's s3://<bucket>/<prefix>/<PBM name>.
			name: "PSMDB replica set", engine: inventory.EnginePSMDB, loc: root,
			destination: "s3://bucket-1/psmdb-rs/" + uid + "/2026-12-21T13:56:00Z",
			key:         "psmdb-rs/" + uid + "/2026-12-21T13:56:00Z.pbm.json",
		},
		{
			// PBM writes one metadata file for a sharded backup too, next
			// to the data of each replica set.
			name: "PSMDB sharded", engine: inventory.EnginePSMDB, loc: prefixed,
			destination: "s3://bucket-2/team/psmdb-sharded/" + uid + "/2026-12-21T13:58:11Z",
			key:         "psmdb-sharded/" + uid + "/2026-12-21T13:58:11Z.pbm.json",
		},
		{
			// v1's getLastPGBackupDestination: the repository,
			// /<cluster>/<UID>, then backup/db/<label>.
			name: "PostgreSQL", engine: inventory.EnginePostgreSQL, loc: root,
			destination: "s3://bucket-1/pg-pgbouncer/" + uid + "/backup/db/20261221-135600F",
			label:       "20261221-135600F",
			key:         "pg-pgbouncer/" + uid + "/backup/db/backup.info",
		},
		{
			name: "PostgreSQL, the label from the operator only", engine: inventory.EnginePostgreSQL, loc: prefixed,
			destination: "s3://bucket-2/team/pg/" + uid + "/backup/db/",
			label:       "20261221-135600F_20261221-140000I",
			key:         "pg/" + uid + "/backup/db/backup.info",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := v1BackupPath(tc.engine, tc.loc, tc.destination, tc.label)
			require.NoError(t, err)
			assert.Equal(t, importerPath(tc.engine, tc.key, tc.label), got)
		})
	}
}

func TestV1BackupPathRefusesWhatIsntInTheStorage(t *testing.T) {
	t.Parallel()

	loc := backupv1.ObjectStoreLocation{Bucket: "bucket-1", Prefix: "team"}
	for _, tc := range []struct {
		name, destination, want string
		engine                  inventory.Engine
	}{
		{name: "Azure", engine: inventory.EnginePXC, destination: "azure://bucket-1/team/pxc/u/b", want: "isn't in an S3 bucket"},
		{name: "none", engine: inventory.EnginePSMDB, want: "isn't in an S3 bucket"},
		{name: "another bucket", engine: inventory.EnginePSMDB, destination: "s3://bucket-2/team/psmdb/u/b", want: "isn't under the storage's location bucket-1/team"},
		{name: "another prefix", engine: inventory.EnginePSMDB, destination: "s3://bucket-1/psmdb/u/b", want: "isn't under the storage's location"},
		{name: "the storage itself", engine: inventory.EnginePXC, destination: "s3://bucket-1/team/", want: "isn't under the storage's location"},
		{name: "no pgBackRest stanza", engine: inventory.EnginePostgreSQL, destination: "s3://bucket-1/team/pg/u/F", want: "isn't a backup set"},
		{name: "no label", engine: inventory.EnginePostgreSQL, destination: "s3://bucket-1/team/pg/u/backup/db", want: "nor the operator names its backup set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := v1BackupPath(tc.engine, loc, tc.destination, "")
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// v1BackupObject returns the v1 backup name of the database db to storage
// in the state s, at destination.
func v1BackupObject(name, db, storage, s, destination string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"dbClusterName": db, "backupStorageName": storage},
		"status": map[string]any{
			"state": s, "destination": destination,
			"created": "2026-12-21T13:56:00Z", "completed": "2026-12-21T13:58:30Z",
		},
	}}
	u.SetGroupVersionKind(v1BackupGVK)
	u.SetNamespace(testNS)
	u.SetName(name)
	u.SetUID(types.UID("uid-" + name))
	return u
}

// v2Storage returns the v2 BackupStorage name at bucket.
func v2Storage(name, bucket string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"location": map[string]any{"objectStore": map[string]any{"bucket": bucket}},
	}}}
	u.SetGroupVersionKind(backupStorageGVK)
	u.SetNamespace(testNS)
	u.SetName(name)
	return u
}

// v1Cluster returns the DatabaseCluster name at the engine version.
func v1Cluster(name, version string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"engine": map[string]any{"type": "psmdb", "version": version},
	}}}
	u.SetGroupVersionKind(inventory.DatabaseClusterGVK())
	u.SetNamespace(testNS)
	u.SetName(name)
	return u
}

// psmdbBackup returns the PSMDB operator's backup name of the type t.
func psmdbBackup(name, t string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"type": t}}}
	gvk, _ := operatorBackupGVK(inventory.EnginePSMDB)
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(testNS)
	u.SetName(name)
	return u
}

// TestConvertBackups converts each v1 backup of the database that
// succeeded, and only those: not one that failed or is running, not one
// of another database, and none in a storage adopt doesn't convert. It
// creates no BackupImport, and a re-run changes nothing.
func TestConvertBackups(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	require.NoError(t, unstructured.SetNestedField(d.Instance.Object, "replicaSet", "spec", "topology", "type"))
	objs := adoptionClusterObjects(d)
	for _, o := range []*unstructured.Unstructured{
		v2Storage("s3-main", "bucket-1"), v2Storage("s3-other", "bucket-2"), v1Cluster("orders", "8.0.12-4"),
		v1BackupObject("orders-b1", "orders", "s3-main", "Succeeded", "s3://bucket-1/orders/dc/2026-12-21T13:56:00Z"),
		v1BackupObject("cron-orders-b2", "orders", "s3-main", "Succeeded", "s3://bucket-1/orders/dc/2026-12-21T14:56:00Z"),
		v1BackupObject("orders-failed", "orders", "s3-main", "Failed", "s3://bucket-1/orders/dc/2026-12-21T15:56:00Z"),
		v1BackupObject("orders-running", "orders", "s3-main", "Running", "s3://bucket-1/orders/dc/2026-12-21T16:56:00Z"),
		v1BackupObject("orders-new", "orders", "s3-main", "", ""),
		v1BackupObject("billing-b1", "billing", "s3-main", "Succeeded", "s3://bucket-1/billing/dc/2026-12-21T13:56:00Z"),
		v1BackupObject("orders-other", "orders", "s3-other", "Succeeded", "s3://bucket-2/orders/dc/2026-12-21T13:56:00Z"),
		psmdbBackup("orders-b1", "physical"), psmdbBackup("cron-orders-b2", ""),
	} {
		objs = append(objs, o)
	}
	c := v1test.NewClient(t, nil, objs...)
	sc, out := newContext(t, c)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go complete(t, c, done)

	res := &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepConvertBackups))
	assert.Equal(t, []ConvertResult{{Storage: "s3-main", Succeeded: 2, Converted: []string{"cron-orders-b2", "orders-b1"}}}, res.V1Backups)
	assert.Empty(t, res.Notes)
	assert.Contains(t, out.String(), "converted 2 of the 2 v1 backups of db-a/orders in s3-main that succeeded; 3 others failed or didn't finish")

	b, err := kube.Get(t.Context(), c, backupGVK, testNS, "orders-b1")
	require.NoError(t, err)
	spec, _, _ := unstructured.NestedMap(b.Object, "spec")
	assert.Equal(t, map[string]any{
		"origin": map[string]any{"type": "External", "external": map[string]any{
			"path":      "orders/dc/2026-12-21T13:56:00Z",
			"startedAt": "2026-12-21T13:56:00Z", "completedAt": "2026-12-21T13:58:30Z",
			"sourceMetadata": map[string]any{"engineVersion": "8.0.12-4", "backupType": "physical", "topology": "replicaSet"},
		}},
		"classRef":       map[string]any{"name": "psmdb"},
		"storageRef":     map[string]any{"name": "s3-main"},
		"deletionPolicy": "Retain",
	}, spec,
	)
	assert.Equal(t, "orders-b1", b.GetLabels()[state.V1BackupLabel])
	assert.Equal(t, "uid-orders-b1", b.GetAnnotations()[state.V1BackupUIDAnnotation])
	assert.True(t, createdByTool(b))
	cron, err := kube.Get(t.Context(), c, backupGVK, testNS, "cron-orders-b2")
	require.NoError(t, err)
	bt, _, _ := unstructured.NestedString(cron.Object, "spec", "origin", "external", "sourceMetadata", "backupType")
	assert.Equal(t, "logical", bt, "the operator's default")

	all, err := kube.List(t.Context(), c, backupGVK, testNS)
	require.NoError(t, err)
	assert.Len(t, all, 2, "nothing but the database's backups that succeeded in s3-main")
	imports, err := kube.List(t.Context(), c, backupv1.GroupVersion.WithKind("BackupImport"), "")
	require.NoError(t, err)
	assert.Empty(t, imports, "adopt imports nothing")

	// A re-run finds them converted.
	res = &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepConvertBackups))
	assert.Equal(t, []string{"cron-orders-b2", "orders-b1"}, res.V1Backups[0].Converted)
	again, err := kube.Get(t.Context(), c, backupGVK, testNS, "orders-b1")
	require.NoError(t, err)
	assert.Equal(t, b.GetResourceVersion(), again.GetResourceVersion(), "a re-run changes nothing")
}

// TestConvertBackupsNeverTakesAnotherBackup: a Backup of the name of a v1
// backup that the tool didn't convert from it stops adopt, and is kept.
func TestConvertBackupsNeverTakesAnotherBackup(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	theirs := backupObject("orders-b1", "Succeeded", false)
	stale := backupObject("orders-b2", "Succeeded", true)
	stale.SetAnnotations(map[string]string{state.CreatedByAnnotation: migration, state.V1BackupUIDAnnotation: "an earlier one"})
	for _, tc := range []struct {
		name string
		obj  *unstructured.Unstructured
	}{{"the user's", theirs}, {"the tool's, of another v1 backup of that name", stale}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := append(adoptionClusterObjects(d), v2Storage("s3-main", "bucket-1"), tc.obj.DeepCopy(),
				v1BackupObject(tc.obj.GetName(), "orders", "s3-main", "Succeeded", "s3://bucket-1/orders/dc/2026-12-21T13:56:00Z"),
			)
			c := v1test.NewClient(t, nil, objs...)
			sc, _ := newContext(t, c)
			err := runSteps(t, sc, d, &Result{}, StepConvertBackups)
			require.ErrorContains(t, err, "that the tool didn't convert from the v1 backup of that name")
			got, err := kube.Get(t.Context(), c, backupGVK, testNS, tc.obj.GetName())
			require.NoError(t, err)
			_, has, _ := unstructured.NestedMap(got.Object, "spec", "origin")
			assert.False(t, has, "the Backup is kept as it was")
		})
	}
}

// TestConvertBackupsReportsWhatItCant: a v1 backup that succeeded but
// can't be converted is reported, and the count says so.
func TestConvertBackupsReportsWhatItCant(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	d.Plan.Engine = string(inventory.EnginePostgreSQL)
	pg := &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"backupName": "20261221-135600F", "backupType": "full"}}}
	gvk, _ := operatorBackupGVK(inventory.EnginePostgreSQL)
	pg.SetGroupVersionKind(gvk)
	pg.SetNamespace(testNS)
	pg.SetName("orders-b1")
	noTimes := v1BackupObject("orders-b3", "orders", "s3-main", "Succeeded", "s3://bucket-1/orders/dc/backup/db/20261221-145600F")
	unstructured.RemoveNestedField(noTimes.Object, "status", "completed")
	objs := append(adoptionClusterObjects(d), v2Storage("s3-main", "bucket-1"), pg, noTimes,
		v1BackupObject("orders-b1", "orders", "s3-main", "Succeeded", "s3://bucket-1/orders/dc/backup/db/"),
		// The operator deleted its backup: pgBackRest expired the set.
		v1BackupObject("orders-b2", "orders", "s3-main", "Succeeded", "s3://bucket-1/orders/dc/backup/db/20261220-135600F"),
	)
	c := v1test.NewClient(t, nil, objs...)
	sc, _ := newContext(t, c)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go complete(t, c, done)

	res := &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepConvertBackups))
	assert.Equal(t, []ConvertResult{{Storage: "s3-main", Succeeded: 3, Converted: []string{"orders-b1"}}}, res.V1Backups)
	notes := strings.Join(res.Notes, "\n")
	assert.Contains(t, notes, "orders-b2 of db-a/orders in s3-main isn't converted: the PostgreSQL operator no longer has its PerconaPGBackup")
	assert.Contains(t, notes, "orders-b3 of db-a/orders in s3-main isn't converted: v1 doesn't say when it started and completed")
	assert.Contains(t, notes, "1 of the 3 v1 backups of db-a/orders in s3-main that succeeded are converted")

	b, err := kube.Get(t.Context(), c, backupGVK, testNS, "orders-b1")
	require.NoError(t, err)
	external, _, _ := unstructured.NestedMap(b.Object, "spec", "origin", "external")
	assert.Equal(t, "orders/dc/20261221-135600F", external["path"])
	assert.Equal(t, map[string]any{"backupType": "full"}, external["sourceMetadata"])
	_, err = kube.Get(t.Context(), c, backupGVK, testNS, "orders-b2")
	assert.True(t, apierrors.IsNotFound(err))
}

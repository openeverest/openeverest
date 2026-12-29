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

//go:build e2e

package v1tov2_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	pkgcommon "github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// leftovers is the data v1 keeps in a storage but no longer lists, which
// the migration must not bring over (#4068): that of a backup deleted
// while keeping its data, and that of a database deleted while keeping
// its backups.
type leftovers struct {
	namespace, storage string
	// dropped is the status.destination the deleted backup had.
	dropped string
	// gone is <name>/<UID>, where the deleted database's backups are.
	gone string
	// scheduled is a backup v1 took, which carries the mark of the
	// backups the operator's schedule takes, and its status.destination:
	// adopt converts it, the test deletes the converted Backup, and v2's
	// provider must not mirror the operator's backup to one again.
	scheduled, scheduledAt string
}

// scheduledAncestor is the schedule the lane makes a v1 backup look taken
// by: the PSMDB provider mirrors an operator backup with this label.
const scheduledAncestor = "e2e-daily"

// goneDatabase is the database the engines lane deletes before the
// migration, keeping its backups.
func goneDatabase() *framework.Database {
	return &framework.Database{
		Namespace: framework.MainNamespace, Name: "pg-gone", Engine: framework.PostgreSQL, Version: framework.PGVersion,
		Proxy: "pgbouncer", BackupStorage: framework.MainStorage, PITR: true,
	}
}

// createLeftovers makes, through v1's API as v1's UI does, a backup of the
// main namespace's PSMDB database that it then deletes keeping its data,
// and a PostgreSQL database that it backs up, then deletes keeping its
// backups.
func createLeftovers(ctx context.Context, t *testing.T) *leftovers {
	t.Helper()
	api, err := framework.LoginV1(ctx, cluster, "admin", framework.AdminPassword)
	require.NoError(t, err)
	defer api.Close()
	psmdb := installation.Database(framework.MainNamespace + "/psmdb-rs")
	require.NotNil(t, psmdb)
	gone := goneDatabase()
	left := &leftovers{namespace: framework.MainNamespace, storage: framework.MainStorage}

	require.NoError(t, api.Create(ctx, "/v1/namespaces/"+gone.Namespace+"/database-clusters", gone.Object()), "create %s", gone.Key())
	dropped := psmdb.Name + "-dropped"
	require.NoError(t, framework.BackUp(ctx, cluster, api, psmdb, dropped))
	b, err := framework.Get(ctx, cluster.Client, framework.DatabaseClusterBackupGVK, psmdb.Namespace, dropped)
	require.NoError(t, err)
	left.dropped, _, _ = unstructured.NestedString(b.Object, "status", "destination")
	require.NotEmpty(t, left.dropped, "the backup %s has no destination", dropped)
	deleteKeepingData(ctx, t, api, "database-cluster-backups", framework.DatabaseClusterBackupGVK.Kind, psmdb.Namespace, dropped)

	// A backup that looks taken by a schedule of the operator: v1 mirrors
	// those to a DatabaseClusterBackup of the same name, as this one is.
	left.scheduled = psmdb.Name + "-scheduled"
	require.NoError(t, framework.BackUp(ctx, cluster, api, psmdb, left.scheduled))
	b, err = framework.Get(ctx, cluster.Client, framework.DatabaseClusterBackupGVK, psmdb.Namespace, left.scheduled)
	require.NoError(t, err)
	left.scheduledAt, _, _ = unstructured.NestedString(b.Object, "status", "destination")
	require.NotEmpty(t, left.scheduledAt, "the backup %s has no destination", left.scheduled)
	_, err = cluster.Kubectl(ctx, "label", "-n", psmdb.Namespace, "perconaservermongodbbackups.psmdb.percona.com", left.scheduled,
		"percona.com/backup-ancestor="+scheduledAncestor)
	require.NoError(t, err)

	err = framework.Eventually(ctx, 20*time.Minute, 10*time.Second, gone.Key()+" ready", func() error {
		dc, err := framework.Get(ctx, cluster.Client, framework.DatabaseClusterGVK, gone.Namespace, gone.Name)
		if err != nil {
			return err
		}
		if s, _, _ := unstructured.NestedString(dc.Object, "status", "status"); s != "ready" {
			return fmt.Errorf("%s is %q", gone.Key(), s)
		}
		left.gone = gone.Name + "/" + string(dc.GetUID())
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, framework.BackUp(ctx, cluster, api, gone, framework.BackupName(gone)))
	deleteKeepingData(ctx, t, api, "database-clusters", framework.DatabaseClusterGVK.Kind, gone.Namespace, gone.Name)
	t.Logf("v1 keeps the data of the deleted backup %s, at %s, and of the deleted database %s, under %s",
		dropped, left.dropped, gone.Key(), left.gone,
	)
	return left
}

// deleteKeepingData deletes the v1 object name of kind, which v1's API
// serves as resource, as v1's UI does when told to keep the backups'
// data, and waits for it to be gone.
func deleteKeepingData(ctx context.Context, t *testing.T, api *framework.V1API, resource, kind, ns, name string) {
	t.Helper()
	p := "/v1/namespaces/" + ns + "/" + resource + "/" + name + "?cleanupBackupStorage=false"
	require.NoError(t, api.Do(ctx, http.MethodDelete, p, nil, nil), "delete %s %s/%s", kind, ns, name)
	gvk := framework.DatabaseClusterBackupGVK.GroupVersion().WithKind(kind)
	err := framework.Eventually(ctx, 20*time.Minute, 10*time.Second, kind+" "+ns+"/"+name+" deleted", func() error {
		_, err := framework.Get(ctx, cluster.Client, gvk, ns, name)
		if apierrors.IsNotFound(err) {
			return nil
		}
		return errors.Join(err, errors.New("still there"))
	})
	require.NoError(t, err)
}

// of returns whether the Backup b lists the data of the deleted backup,
// and whether that of the deleted database.
func (left *leftovers) of(b *unstructured.Unstructured) (bool, bool) {
	p, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "external", "path")
	storage, _, _ := unstructured.NestedString(b.Object, "spec", "storageRef", "name")
	if p == "" || storage != left.storage || b.GetNamespace() != left.namespace {
		return false, false
	}
	return strings.HasSuffix(p, "/"+path.Base(left.dropped)), strings.HasPrefix(p, left.gone+"/")
}

// checkLeftoversNotConverted checks that adopt brought over none of the
// data v1 no longer listed, and made no BackupImport.
func checkLeftoversNotConverted(ctx context.Context, t *testing.T, left *leftovers) {
	t.Helper()
	assert.Empty(t, listOf(ctx, t, backupImportGVK, left.namespace), "adopt makes no BackupImport")
	for _, b := range listOf(ctx, t, backupGVK, left.namespace) {
		dropped, gone := left.of(&b)
		assert.False(t, dropped, "the Backup %s lists the data of a v1 backup deleted before the migration", b.GetName())
		assert.False(t, gone, "the Backup %s lists the data of a database deleted before the migration", b.GetName())
	}
}

// checkDeletedStaysDeleted checks that adopt removed the schedule's mark
// from the operator's backup of left.scheduled, then deletes the Backup
// adopt converted it to, as a user would, makes the operator's backup
// change, which v2's provider mirrors on, and checks that no Backup of
// that name comes back: one would have origin Instance and delete v1's
// data with it.
func checkDeletedStaysDeleted(ctx context.Context, t *testing.T, left *leftovers) {
	t.Helper()
	gvk := schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: engineBackupKinds[framework.PSMDB]}
	native, err := framework.Get(ctx, cluster.Client, gvk, left.namespace, left.scheduled)
	require.NoError(t, err)
	assert.NotContains(t, native.GetLabels(), "percona.com/backup-ancestor", "adopt removed the mark the provider mirrors by")

	converted, err := framework.Get(ctx, cluster.Client, backupGVK, left.namespace, left.scheduled)
	require.NoError(t, err, "adopt converted %s", left.scheduled)
	origin, _, _ := unstructured.NestedString(converted.Object, "spec", "origin", "type")
	require.Equal(t, "External", origin)
	require.NoError(t, cluster.Client.Delete(ctx, converted))
	require.NoError(t, framework.Eventually(ctx, 2*time.Minute, 2*time.Second, "the Backup "+left.scheduled+" deleted", func() error {
		_, err := framework.Get(ctx, cluster.Client, backupGVK, left.namespace, left.scheduled)
		if apierrors.IsNotFound(err) {
			return nil
		}
		return errors.Join(err, errors.New("still there"))
	}))
	_, err = cluster.Kubectl(ctx, "annotate", "--overwrite", "-n", left.namespace, "perconaservermongodbbackups.psmdb.percona.com", left.scheduled,
		"e2e.openeverest.io/poke="+time.Now().UTC().Format(time.RFC3339))
	require.NoError(t, err)

	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		_, err := framework.Get(ctx, cluster.Client, backupGVK, left.namespace, left.scheduled)
		require.True(t, apierrors.IsNotFound(err), "a Backup %s is back, which the provider mirrored from v1's backup: %v", left.scheduled, err)
		time.Sleep(5 * time.Second)
	}
	native, err = framework.Get(ctx, cluster.Client, gvk, left.namespace, left.scheduled)
	require.NoError(t, err, "the operator's backup of v1's data is kept")
	assert.NotContains(t, native.GetFinalizers(), "percona.com/delete-backup")
	assert.Empty(t, native.GetOwnerReferences())
}

// checkImportListsOnce imports every storage of the adopted databases
// with each of their backup classes, as a user would, and checks that the
// import lists none of the backups adopt converted again: the path adopt
// gives a converted backup is the importer's. It also finds the data v1
// kept but no longer listed, left, and that of the converted backup
// deleted since: the migration left it in the storage.
func checkImportListsOnce(ctx context.Context, t *testing.T, dbs []*framework.Database, left *leftovers) {
	t.Helper()
	type target struct{ namespace, storage, class string }
	var targets []target
	for _, d := range dbs {
		if d.BackupStorage == "" {
			continue
		}
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		require.NoError(t, err)
		class, _, _ := unstructured.NestedString(in.Object, "spec", "backup", "classRef", "name")
		if tg := (target{d.Namespace, d.BackupStorage, class}); class != "" && !slices.Contains(targets, tg) {
			targets = append(targets, tg)
		}
	}
	for _, tg := range targets {
		imp := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
			"classRef": map[string]any{"name": tg.class}, "storageRef": map[string]any{"name": tg.storage},
		}}}
		imp.SetGroupVersionKind(backupImportGVK)
		imp.SetNamespace(tg.namespace)
		imp.SetName("e2e-" + tg.class + "-" + tg.storage)
		require.NoError(t, cluster.Client.Create(ctx, imp), "create the BackupImport %s", imp.GetName())
		t.Cleanup(func() { _ = cluster.Client.Delete(context.WithoutCancel(ctx), imp) })
		err := framework.Eventually(ctx, 10*time.Minute, 5*time.Second, "the BackupImport "+imp.GetName(), func() error {
			got, err := framework.Get(ctx, cluster.Client, backupImportGVK, tg.namespace, imp.GetName())
			if err != nil {
				return err
			}
			switch s, _, _ := unstructured.NestedString(got.Object, "status", "state"); s {
			case "Succeeded":
				return nil
			case "Failed":
				msg, _, _ := unstructured.NestedString(got.Object, "status", "message")
				return framework.Permanent(fmt.Errorf("it failed: %s", msg))
			default:
				return fmt.Errorf("it is %q", s)
			}
		})
		require.NoError(t, err)
	}

	var dropped, gone, scheduled bool
	for _, ns := range namespacesOf(dbs) {
		backups := listOf(ctx, t, backupGVK, ns)
		byPath := make(map[string][]string)
		for _, b := range backups {
			p, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "external", "path")
			storage, _, _ := unstructured.NestedString(b.Object, "spec", "storageRef", "name")
			if p != "" {
				byPath[storage+":"+p] = append(byPath[storage+":"+p], b.GetName())
			}
		}
		for _, b := range backups {
			if b.GetLabels()[pkgcommon.BackupImportNameLabel] != "" {
				d, g := left.of(&b)
				dropped, gone = dropped || d, gone || g
				p, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "external", "path")
				scheduled = scheduled || (ns == left.namespace && strings.HasSuffix(p, "/"+path.Base(left.scheduledAt)))
				t.Cleanup(func() { _ = cluster.Client.Delete(context.WithoutCancel(ctx), &b) })
				continue
			}
			if b.GetLabels()[state.V1BackupLabel] == "" {
				continue
			}
			p, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "external", "path")
			storage, _, _ := unstructured.NestedString(b.Object, "spec", "storageRef", "name")
			assert.Len(t, byPath[storage+":"+p], 1, "%s/%s: the import listed the converted backup again, at %s: %v",
				ns, b.GetName(), p, byPath[storage+":"+p],
			)
		}
	}
	assert.True(t, dropped, "the import finds the data of the deleted backup, which the migration kept")
	assert.True(t, gone, "the import finds the data of the deleted database, which the migration kept")
	assert.True(t, scheduled, "the import finds the data of the converted backup deleted after the migration")
}

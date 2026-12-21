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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	pkgcommon "github.com/openeverest/openeverest/v2/pkg/common"
)

// backupObject returns the Backup name in the state s, created by the tool
// when ours is set.
func backupObject(name, s string, ours bool) *unstructured.Unstructured {
	b := &unstructured.Unstructured{Object: map[string]any{
		"spec":   map[string]any{"storageRef": map[string]any{"name": "s3-main"}},
		"status": map[string]any{"state": s},
	}}
	b.SetGroupVersionKind(backupGVK)
	b.SetNamespace(testNS)
	b.SetName(name)
	if ours {
		b.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
		b.SetAnnotations(map[string]string{state.CreatedByAnnotation: migration})
	}
	return b
}

func TestBackupFailureStopsTheWait(t *testing.T) {
	t.Parallel()

	for _, s := range []string{"Failed", "Error"} {
		t.Run(s, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			c := adoptionCluster(t, d)
			sc, _ := newContext(t, c)
			a := &adoption{db: d, opts: testOptions(), res: &Result{}}
			// Long enough that only the state can end the wait in time.
			a.opts.BackupTimeout = time.Hour
			require.NoError(t, c.Create(t.Context(), backupObject("b", s, true)))

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err := a.waitSucceeded(ctx, sc, backupGVK, "b", "the backup b")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "the backup b is "+s)
			assert.NoError(t, ctx.Err(), "the wait ended by the state, not the deadline")
		})
	}
}

func TestBackupRerunReplacesItsFailedBackup(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	name := BackupName("orders", "s3-main")

	// A first run, whose backup the provider fails.
	failing := make(chan struct{})
	go settle(t, c, failing, "Failed")
	err := runSteps(t, sc, d, &Result{}, StepBackup)
	close(failing)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the backup "+name+" is Failed")

	// The re-run deletes the failed Backup and takes another.
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go settle(t, c, done, "Succeeded")
	res := &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepBackup))
	assert.Equal(t, []string{name + "-2"}, res.Backups)
	b, err := kube.Get(t.Context(), c, backupGVK, testNS, name+"-2")
	require.NoError(t, err)
	s, _, _ := unstructured.NestedString(b.Object, "status", "state")
	assert.Equal(t, "Succeeded", s)
	_, err = kube.Get(t.Context(), c, backupGVK, testNS, name)
	assert.True(t, apierrors.IsNotFound(err), "the failed Backup is deleted")

	// A third run keeps the Backup that succeeded.
	res = &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepBackup))
	assert.Equal(t, []string{name + "-2"}, res.Backups)
}

func TestBackupRerunSkipsABackupBeingDeleted(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, out := newContext(t, c)
	name := BackupName("orders", "s3-main")
	// A failed Backup whose provider holds it with a finalizer while it
	// cleans up.
	failedBackup := backupObject(name, "Failed", true)
	failedBackup.SetFinalizers([]string{"example.com/cleanup"})
	require.NoError(t, c.Create(t.Context(), failedBackup))

	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go complete(t, c, done)
	res := &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepBackup))
	assert.Equal(t, []string{name + "-2"}, res.Backups)
	assert.Contains(t, out.String(), "deleted the failed Backup "+name)

	old, err := kube.Get(t.Context(), c, backupGVK, testNS, name)
	require.NoError(t, err)
	assert.NotNil(t, old.GetDeletionTimestamp())
}

func TestBackupNeverDeletesAnotherBackup(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		obj  func(name string) *unstructured.Unstructured
	}{
		{"failed, no label", func(name string) *unstructured.Unstructured { return backupObject(name, "Failed", false) }},
		{"failed, label but no annotation", func(name string) *unstructured.Unstructured {
			b := backupObject(name, "Failed", false)
			b.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
			return b
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			c := adoptionCluster(t, d)
			sc, _ := newContext(t, c)
			name := BackupName("orders", "s3-main")
			require.NoError(t, c.Create(t.Context(), tc.obj(name)))

			err := runSteps(t, sc, d, &Result{}, StepBackup)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "that the tool didn't create")
			_, err = kube.Get(t.Context(), c, backupGVK, testNS, name)
			require.NoError(t, err, "the Backup is kept")
			_, err = kube.Get(t.Context(), c, backupGVK, testNS, name+"-2")
			assert.True(t, apierrors.IsNotFound(err), "no other Backup is made")
		})
	}
}

func TestImportRerunReplacesItsFailedImport(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	name := ImportName("psmdb", "s3-main")
	failedImport := backupObject(name, "Failed", true)
	failedImport.SetGroupVersionKind(backupImportGVK)
	failedImport.SetFinalizers([]string{"example.com/cleanup"})
	require.NoError(t, c.Create(t.Context(), failedImport))

	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go complete(t, c, done)
	res := &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepImport))
	require.Len(t, res.Imports, 1)
	assert.Equal(t, name+"-2", res.Imports[0].Name)
}

func TestV2Owner(t *testing.T) {
	t.Parallel()

	in := &unstructured.Unstructured{}
	in.SetGroupVersionKind(InstanceGVK())
	in.SetNamespace(testNS)
	in.SetName("orders")
	in.SetUID("uid-1")
	located := &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"backup": map[string]any{
		"storages": []any{map[string]any{"name": "s3-main", "location": "elsewhere/billing/s3-main"}},
	}}}}
	located.SetGroupVersionKind(InstanceGVK())
	located.SetNamespace(testNS)
	located.SetName("billing")
	located.SetUID("uid-3")
	instances := []unstructured.Unstructured{*in, *located}
	for _, tc := range []struct {
		name, storage, path, want string
	}{
		{name: "v2's own", storage: "s3-main", path: "backups/" + testNS + "/orders/uid-1/s3-main/2026-12-21T13:56:00Z", want: "orders"},
		{name: "under a prefix", storage: "s3-main", path: "/team/backups/" + testNS + "/orders/uid-1/s3-main/backup/db/F", want: "orders"},
		{name: "flat", storage: "s3-main", path: "team_backups_" + testNS + "_orders_uid-1_s3-main/F", want: "orders"},
		{name: "where the provider says", storage: "s3-main", path: "elsewhere/billing/s3-main/F", want: "billing"},
		{name: "v1's", storage: "s3-main", path: "orders/v1-uid/2026-12-21T13:40:00Z"},
		{name: "another Instance", storage: "s3-main", path: "backups/" + testNS + "/orders/uid-2/s3-main/F"},
		{name: "another storage", storage: "s3-other", path: "backups/" + testNS + "/orders/uid-1/s3-main/F"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := importedBackup("b", tc.path, "imp")
			assert.Equal(t, tc.want, v2Owner(b, tc.storage, instances))
		})
	}
}

// importedBackup returns the External Backup name of the data at path in
// s3-main, made by the BackupImport imp.
func importedBackup(name, path, imp string) *unstructured.Unstructured {
	b := backupObject(name, "Succeeded", false)
	b.Object["spec"] = map[string]any{
		"storageRef": map[string]any{"name": "s3-main"},
		"origin":     map[string]any{"type": "External", "external": map[string]any{"path": path}},
	}
	b.SetLabels(map[string]string{pkgcommon.BackupImportNameLabel: imp})
	return b
}

func TestImportDropsV2Backups(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, out := newContext(t, c)
	a := &adoption{db: d, opts: testOptions(), res: &Result{}}
	in := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
	in.SetGroupVersionKind(InstanceGVK())
	in.SetNamespace(testNS)
	in.SetName("billing")
	require.NoError(t, c.Create(t.Context(), in))
	in, err := kube.Get(t.Context(), c, InstanceGVK(), testNS, "billing")
	require.NoError(t, err)
	v2 := "backups/" + testNS + "/billing/" + string(in.GetUID()) + "/s3-main/F"

	ours := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
	ours.SetGroupVersionKind(backupImportGVK)
	ours.SetNamespace(testNS)
	ours.SetName("ours")
	ours.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
	ours.SetAnnotations(map[string]string{state.CreatedByAnnotation: migration})
	theirs := ours.DeepCopy()
	theirs.SetName("theirs")
	theirs.SetLabels(nil)
	theirs.SetAnnotations(nil)
	for _, o := range []*unstructured.Unstructured{
		ours, theirs,
		importedBackup("dup", v2, "ours"),
		importedBackup("v1", "billing/v1-uid/F", "ours"),
		importedBackup("users", v2, "theirs"),
	} {
		require.NoError(t, c.Create(t.Context(), o))
	}

	require.NoError(t, a.dropV2Imports(t.Context(), sc, "s3-main"))
	_, err = kube.Get(t.Context(), c, backupGVK, testNS, "dup")
	assert.True(t, apierrors.IsNotFound(err), "the import of v2's own backup is deleted")
	for _, kept := range []string{"v1", "users"} {
		_, err := kube.Get(t.Context(), c, backupGVK, testNS, kept)
		require.NoError(t, err, "%s is kept", kept)
	}
	assert.Contains(t, out.String(), "deleted the imported Backup dup: it is a backup of the Instance billing")
}

func TestImportReplacesAStaleImport(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	a := &adoption{db: d, opts: testOptions(), res: &Result{}}
	base := ImportName("psmdb", "s3-main")
	newImport := func() *unstructured.Unstructured {
		bi := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
		bi.SetGroupVersionKind(backupImportGVK)
		bi.SetNamespace(testNS)
		return bi
	}

	name, err := a.createOrReplace(t.Context(), sc, newImport(), base, nil)
	require.NoError(t, err)
	assert.Equal(t, base, name)
	require.NoError(t, setState(t, c, backupImportGVK, name, "Succeeded"))

	// Up to date: kept.
	name, err = a.createOrReplace(t.Context(), sc, newImport(), base, func(*unstructured.Unstructured) bool { return false })
	require.NoError(t, err)
	assert.Equal(t, base, name)

	// Out of date: kept, and a new one made.
	name, err = a.createOrReplace(t.Context(), sc, newImport(), base, func(*unstructured.Unstructured) bool { return true })
	require.NoError(t, err)
	assert.Equal(t, base+"-2", name)
	_, err = kube.Get(t.Context(), c, backupImportGVK, testNS, base)
	assert.NoError(t, err, "the out-of-date import is kept: its Backups stay listed")
}

// setState sets the state of the object name of kind gvk.
func setState(t *testing.T, c client.Client, gvk schema.GroupVersionKind, name, s string) error {
	t.Helper()
	o, err := kube.Get(t.Context(), c, gvk, testNS, name)
	if err != nil {
		return err
	}
	if err := unstructured.SetNestedField(o.Object, s, "status", "state"); err != nil {
		return err
	}
	return c.Update(t.Context(), o)
}

func TestBackupPostgreSQLWaitsForItsPITRWindow(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	d.Plan.Engine = string(inventory.EnginePostgreSQL)
	storages := []any{map[string]any{
		"storageRef": map[string]any{"name": "s3-main"},
		"pitr":       map[string]any{"enabled": true},
	}}
	require.NoError(t, unstructured.SetNestedSlice(d.Instance.Object, storages, "spec", "backup", "storages"))
	c := adoptionCluster(t, d)
	sc, out := newContext(t, c)
	handover := time.Date(2026, 12, 21, 13, 55, 39, 0, time.UTC)
	require.NoError(t, updateDatabase(t.Context(), sc, d, func(dp *state.DatabaseProgress, _ *state.Progress) {
		at := metav1.NewTime(handover)
		dp.HandoverAt = &at
	}))
	in := d.Instance.DeepCopy()
	window := func(earliest time.Time) {
		t.Helper()
		in.Object["status"] = map[string]any{"backup": map[string]any{"storages": []any{map[string]any{
			"name": "s3-main",
			"pitr": map[string]any{"state": "Available", "earliestRestorableTime": earliest.Format(time.RFC3339)},
		}}}}
		if in.GetResourceVersion() == "" {
			require.NoError(t, c.Create(t.Context(), in))
		} else {
			require.NoError(t, c.Update(t.Context(), in))
		}
	}

	// v1's window, from before the handover, isn't v2's.
	window(handover.Add(-time.Hour))
	res := &Result{}
	err := runSteps(t, sc, d, res, StepBackup)
	require.Error(t, err)
	assert.Contains(t, out.String(), "the earliest point is from v1's stream")

	first := handover.Add(42 * time.Second)
	window(first)
	res = &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepBackup))
	assert.Empty(t, res.Backups, "PostgreSQL takes no backup of the tool's")
	require.NotNil(t, res.HandoverAt)
	require.NotNil(t, res.FirstV2BackupAt)
	assert.True(t, handover.Equal(res.HandoverAt.Time))
	assert.True(t, first.Equal(res.FirstV2BackupAt.Time))
	p, err := sc.Progress.Load(t.Context())
	require.NoError(t, err)
	dp := p.Database(testNS, "orders")
	require.NotNil(t, dp.FirstV2BackupAt)
	assert.True(t, first.Equal(dp.FirstV2BackupAt.Time))
	assert.Contains(t, out.String(), "to none between its handover at 2026-12-21T13:55:39Z and then")
}

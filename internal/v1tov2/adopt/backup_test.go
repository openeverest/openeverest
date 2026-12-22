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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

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
	name := ImportName("orders", "s3-main")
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
		"storageRef":     map[string]any{"name": "s3-main"},
		"deletionPolicy": "Retain",
		"origin":         map[string]any{"type": "External", "external": map[string]any{"path": path}},
	}
	b.Object["status"] = map[string]any{"state": "Succeeded", "completedAt": "2026-12-21T14:00:00Z"}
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
	// The Instance's own Backup of the data dup lists, 20s apart.
	own := backupObject("billing-1", "Succeeded", false)
	own.Object["spec"] = map[string]any{
		"storageRef": map[string]any{"name": "s3-main"},
		"origin":     map[string]any{"type": "Instance", "instanceRef": map[string]any{"name": "billing"}},
	}
	own.Object["status"] = map[string]any{"state": "Succeeded", "completedAt": "2026-12-21T14:00:20Z"}
	// Another backup of the Instance that it doesn't list, as PG's first
	// backup of repo1: the import is its only record.
	only := importedBackup("only", strings.TrimSuffix(v2, "F")+"G", "ours")
	only.Object["status"] = map[string]any{"state": "Succeeded", "completedAt": "2026-12-21T13:50:00Z"}
	// One that would lose its data.
	deleting := importedBackup("deleting", v2, "ours")
	require.NoError(t, unstructured.SetNestedField(deleting.Object, "Delete", "spec", "deletionPolicy"))
	for _, o := range []*unstructured.Unstructured{
		ours, theirs, own, only, deleting,
		importedBackup("dup", v2, "ours"),
		importedBackup("v1", "billing/v1-uid/F", "ours"),
		importedBackup("users", v2, "theirs"),
	} {
		require.NoError(t, c.Create(t.Context(), o))
	}

	require.NoError(t, a.dropV2Imports(t.Context(), sc, "s3-main"))
	_, err = kube.Get(t.Context(), c, backupGVK, testNS, "dup")
	assert.True(t, apierrors.IsNotFound(err), "the import of v2's own backup is deleted")
	assert.Contains(t, out.String(), "kept the imported Backup only of the Instance billing")
	for _, kept := range []string{"v1", "users", "only", "deleting", "billing-1"} {
		_, err := kube.Get(t.Context(), c, backupGVK, testNS, kept)
		require.NoError(t, err, "%s is kept", kept)
	}
	assert.Contains(t, out.String(), "deleted the imported Backup dup: it is a backup of the Instance billing")
}

func TestBackupPostgreSQLWaitsForItsPITRWindow(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	d.Plan.Engine = string(inventory.EnginePostgreSQL)
	// s3-main is repo1, where the operator takes its full backup itself;
	// s3-other is repo2, which the tool backs up.
	storages := []any{
		map[string]any{"storageRef": map[string]any{"name": "s3-other"}, "pitr": map[string]any{"enabled": true}},
		map[string]any{"storageRef": map[string]any{"name": "s3-main"}, "pitr": map[string]any{"enabled": true}},
	}
	require.NoError(t, unstructured.SetNestedSlice(d.Instance.Object, storages, "spec", "backup", "storages"))
	d.Plan.Backup.Storages = []string{"s3-other", "s3-main"}
	c := adoptionCluster(t, d)
	pg := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
	gvk, _ := inventory.EnginePostgreSQL.PerconaGVK()
	pg.SetGroupVersionKind(gvk)
	pg.SetNamespace(testNS)
	pg.SetName("orders")
	pg.SetAnnotations(map[string]string{pgRepoSlotMapAnnotation: `{"s3-main":0,"s3-other":1}`})
	require.NoError(t, c.Create(t.Context(), pg))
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

	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go complete(t, c, done)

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
	assert.Equal(t, []string{BackupName("orders", "s3-other")}, res.Backups, "a backup of repo2 only: the operator backs repo1 up")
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

func TestBackupPostgreSQLTakesTheFullBackupOfAnIdleDatabase(t *testing.T) {
	t.Parallel()

	handover := time.Now().Add(-time.Hour).Truncate(time.Second).UTC()
	pgBackup := func(name, repo, state string, completed time.Time) *unstructured.Unstructured {
		b := &unstructured.Unstructured{Object: map[string]any{
			"spec":   map[string]any{"pgCluster": "orders", "repoName": repo},
			"status": map[string]any{"state": state, "completedAt": completed.Format(time.RFC3339)},
		}}
		b.SetGroupVersionKind(pgBackupGVK())
		b.SetNamespace(testNS)
		b.SetName(name)
		return b
	}
	first := handover.Add(3 * time.Minute)
	for _, tc := range []struct {
		name    string
		backups []*unstructured.Unstructured
		want    time.Time
	}{
		{
			name: "idle: the first full backup after the handover",
			backups: []*unstructured.Unstructured{
				pgBackup("v1", pgRepo1, "Succeeded", handover.Add(-time.Hour)),
				pgBackup("later", pgRepo1, "Succeeded", first.Add(time.Minute)),
				pgBackup("first", pgRepo1, "Succeeded", first),
				pgBackup("repo2", "repo2", "Succeeded", first.Add(-time.Minute)),
				pgBackup("failed", pgRepo1, "Failed", first.Add(-time.Minute)),
			},
			want: first,
		},
		{
			name: "a backup that completed within the grace waits for the window",
			backups: []*unstructured.Unstructured{
				pgBackup("recent", pgRepo1, "Succeeded", time.Now().Add(-10*time.Second)),
			},
		},
		{
			name: "no backup after the handover",
			backups: []*unstructured.Unstructured{
				pgBackup("v1", pgRepo1, "Succeeded", handover.Add(-time.Minute)),
				pgBackup("running", pgRepo1, "Running", first),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			d.Plan.Engine = string(inventory.EnginePostgreSQL)
			storages := []any{map[string]any{"storageRef": map[string]any{"name": "s3-main"}, "pitr": map[string]any{"enabled": true}}}
			require.NoError(t, unstructured.SetNestedSlice(d.Instance.Object, storages, "spec", "backup", "storages"))
			d.Plan.Backup.Storages = []string{"s3-main"}
			c := adoptionCluster(t, d)
			pg := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
			gvk, _ := inventory.EnginePostgreSQL.PerconaGVK()
			pg.SetGroupVersionKind(gvk)
			pg.SetNamespace(testNS)
			pg.SetName("orders")
			pg.SetAnnotations(map[string]string{pgRepoSlotMapAnnotation: `{"s3-main":0}`})
			require.NoError(t, c.Create(t.Context(), pg))
			for _, b := range tc.backups {
				require.NoError(t, c.Create(t.Context(), b))
			}
			sc, out := newContext(t, c)
			require.NoError(t, updateDatabase(t.Context(), sc, d, func(dp *state.DatabaseProgress, _ *state.Progress) {
				at := metav1.NewTime(handover)
				dp.HandoverAt = &at
			}))
			// The provider reports no window: the operator has no restorable
			// time, the time of a commit after the backup.
			in := d.Instance.DeepCopy()
			in.Object["status"] = map[string]any{"backup": map[string]any{"storages": []any{map[string]any{
				"name": "s3-main",
				"pitr": map[string]any{"state": "Unavailable", "message": "Waiting for the operator to report a restorable time"},
			}}}}
			require.NoError(t, c.Create(t.Context(), in))

			res := &Result{}
			err := runSteps(t, sc, d, res, StepBackup)
			if tc.want.IsZero() {
				require.Error(t, err)
				assert.Contains(t, out.String(), "Waiting for the operator to report a restorable time")
				return
			}
			require.NoError(t, err)
			assert.Empty(t, res.Backups, "the operator backs repo1 up: the tool takes no backup")
			require.NotNil(t, res.FirstV2BackupAt)
			assert.True(t, tc.want.Equal(res.FirstV2BackupAt.Time), "%s, not %s", res.FirstV2BackupAt, tc.want)
			assert.Contains(t, out.String(), "committed no transaction since its first v2 full backup, first: "+
				"its point-in-time recovery from s3-main opens with the next one")
		})
	}
}

func TestRepo1Storage(t *testing.T) {
	t.Parallel()

	in := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"backup": map[string]any{"storages": []any{
		map[string]any{"storageRef": map[string]any{"name": "a"}},
		map[string]any{"storageRef": map[string]any{"name": "b"}},
	}}}}}
	cr := &unstructured.Unstructured{Object: make(map[string]any)}
	assert.Equal(t, "a", repo1Storage(cr, in), "before the provider records its slots: the first storage")
	cr.SetAnnotations(map[string]string{pgRepoSlotMapAnnotation: `{"a":1,"b":0}`})
	assert.Equal(t, "b", repo1Storage(cr, in))
}

func TestManagedAt(t *testing.T) {
	t.Parallel()

	early, late := metav1.NewTime(time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)), metav1.NewTime(time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC))
	obj := &unstructured.Unstructured{Object: make(map[string]any)}
	assert.True(t, managedAt(obj).IsZero())
	obj.SetManagedFields([]metav1.ManagedFieldsEntry{
		{Manager: "provider", Time: &late},
		{Manager: handoverFieldManager, Time: &early},
	})
	assert.True(t, early.Time.Equal(managedAt(obj)), "the handover patch's time, not another manager's")
}

func TestRecordHandoverUsesTheServersTime(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	a := &adoption{db: d, opts: testOptions(), res: &Result{}}
	in := d.Instance.DeepCopy()
	created := metav1.NewTime(time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC))
	in.SetCreationTimestamp(created)

	// No patch time, as when the provider took the cluster over first:
	// the Instance's creation, which is no later.
	require.NoError(t, a.recordHandover(t.Context(), sc, in, time.Time{}))
	require.NotNil(t, a.res.HandoverAt)
	assert.True(t, created.Equal(a.res.HandoverAt))

	// A resumed handover keeps the time recorded first.
	require.NoError(t, a.recordHandover(t.Context(), sc, in, created.Add(time.Hour)))
	assert.True(t, created.Equal(a.res.HandoverAt))
	p, err := sc.Progress.Load(t.Context())
	require.NoError(t, err)
	assert.True(t, created.Equal(p.Database(testNS, "orders").HandoverAt))
}

// TestStepOrder pins P1's order: the import before the Instance, so that
// it can't list the Instance's backups and the handover follows the
// Instance at once (#3903); the backup straight after wait-ready; verify
// last.
func TestStepOrder(t *testing.T) {
	t.Parallel()

	ids := make([]string, 0, 8)
	for _, s := range Steps(newDatabase("orders"), testOptions(), &Result{}) {
		ids = append(ids, s.ID)
	}
	want := []string{
		StepCopySecrets, StepSnapshot, StepImport, StepCreateInstance, StepHandover, StepWaitReady, StepBackup, StepVerify,
	}
	assert.Equal(t, want, ids)
}

func TestImportStepDropsV2Backups(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, out := newContext(t, c)
	billing := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
	billing.SetGroupVersionKind(InstanceGVK())
	billing.SetNamespace(testNS)
	billing.SetName("billing")
	require.NoError(t, c.Create(t.Context(), billing))
	billing, err := kube.Get(t.Context(), c, InstanceGVK(), testNS, "billing")
	require.NoError(t, err)

	// What the import made for billing, adopted before: a copy of
	// billing's own backup.
	earlier := backupObject("v1-billing-s3-main", "Succeeded", true)
	earlier.SetGroupVersionKind(backupImportGVK)
	own := backupObject("billing-post-adoption-s3-main", "Succeeded", false)
	own.Object["spec"] = map[string]any{
		"storageRef": map[string]any{"name": "s3-main"},
		"origin":     map[string]any{"type": "Instance", "instanceRef": map[string]any{"name": "billing"}},
	}
	own.Object["status"] = map[string]any{"state": "Succeeded", "completedAt": "2026-12-21T14:00:00Z"}
	dup := importedBackup("dup", "backups/"+testNS+"/billing/"+string(billing.GetUID())+"/s3-main/F", "v1-billing-s3-main")
	for _, o := range []*unstructured.Unstructured{earlier, own, dup} {
		require.NoError(t, c.Create(t.Context(), o))
	}

	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go complete(t, c, done)
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepImport))
	_, err = kube.Get(t.Context(), c, backupGVK, testNS, "dup")
	assert.True(t, apierrors.IsNotFound(err), "the import step deletes the copy of billing's backup")
	assert.Contains(t, out.String(), "deleted the imported Backup dup")
}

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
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
			err := a.waitSucceeded(ctx, sc, backupGVK, "b", "the backup b", "run adopt again to take it again")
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

// pitrDatabase returns a database of engine with the storages s3-main,
// the Instance's first, and s3-other, both with point-in-time recovery
// when pitr is set. The plan lists them the other way round: the
// Instance's order is the one that counts.
func pitrDatabase(engine inventory.Engine, pitr bool) *Database {
	d := newDatabase("orders")
	d.Plan.Engine = string(engine)
	storages := []any{
		map[string]any{"storageRef": map[string]any{"name": "s3-main"}, "pitr": map[string]any{"enabled": pitr}},
		map[string]any{"storageRef": map[string]any{"name": "s3-other"}, "pitr": map[string]any{"enabled": pitr}},
	}
	if err := unstructured.SetNestedSlice(d.Instance.Object, storages, "spec", "backup", "storages"); err != nil {
		panic(err)
	}
	d.Plan.Backup.Storages = []string{"s3-other", "s3-main"}
	return d
}

// pitrStatus sets the point-in-time recovery status the provider reports
// for s3-main on the Instance in.
func pitrStatus(in *unstructured.Unstructured, pitr map[string]any) {
	in.Object["status"] = map[string]any{"backup": map[string]any{"storages": []any{map[string]any{"name": "s3-main", "pitr": pitr}}}}
}

func TestBackupPostgreSQLWaitsForThePITRWindowOfItsFirstStorage(t *testing.T) {
	t.Parallel()

	handover := time.Date(2026, 12, 21, 13, 55, 39, 0, time.UTC)
	first := handover.Add(42 * time.Second)
	available := func(earliest time.Time) map[string]any {
		return map[string]any{"state": "Available", "earliestRestorableTime": earliest.Format(time.RFC3339)}
	}
	const note = "point-in-time recovery of db-a/orders from s3-main hasn't opened yet: it opens once a transaction commits " +
		"after v2's first full backup; check the Instance's status.backup before you finalize"
	for _, tc := range []struct {
		name string
		// pitr is the status the provider reports at first, and then,
		// when set, after a moment.
		pitr, then map[string]any
		// status is a status of the wait it prints.
		status string
		opens  bool
	}{
		{name: "the window is open", pitr: available(first), opens: true},
		{
			name: "the window opens during the wait", pitr: available(handover.Add(-time.Hour)), then: available(first),
			status: "the earliest point is from v1's stream, waiting for v2's first full backup", opens: true,
		},
		{
			name: "only v1's window, from before the handover", pitr: available(handover.Add(-time.Hour)),
			status: "the earliest point is from v1's stream, waiting for v2's first full backup",
		},
		{
			name:   "no window: an idle database, or a backup that failed",
			pitr:   map[string]any{"state": "Unavailable", "message": "Waiting for the operator to report a restorable time"},
			status: "Unavailable Waiting for the operator to report a restorable time",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := pitrDatabase(inventory.EnginePostgreSQL, true)
			c := adoptionCluster(t, d)
			sc, out := newContext(t, c)
			require.NoError(t, updateDatabase(t.Context(), sc, d, func(dp *state.DatabaseProgress, _ *state.Progress) {
				at := metav1.NewTime(handover)
				dp.HandoverAt = &at
			}))
			in := d.Instance.DeepCopy()
			pitrStatus(in, tc.pitr)
			require.NoError(t, c.Create(t.Context(), in))
			done := make(chan struct{})
			t.Cleanup(func() { close(done) })
			go complete(t, c, done)
			if tc.then != nil {
				go func() {
					// Once the tool's backup of s3-other is done, and the
					// wait has begun.
					for range 1000 {
						b, err := kube.Get(context.Background(), c, backupGVK, testNS, BackupName("orders", "s3-other"))
						if err == nil && b.Object["status"] != nil {
							break
						}
						time.Sleep(5 * time.Millisecond)
					}
					time.Sleep(100 * time.Millisecond)
					pitrStatus(in, tc.then)
					assert.NoError(t, c.Update(context.Background(), in))
				}()
			}

			res := &Result{}
			require.NoError(t, runSteps(t, sc, d, res, StepBackup))
			assert.Equal(t, []string{BackupName("orders", "s3-other")}, res.Backups,
				"a backup of the other storage only: the operator backs the first up on its own")
			assert.Contains(t, out.String(), tc.status)
			require.NotNil(t, res.HandoverAt)
			assert.True(t, handover.Equal(res.HandoverAt.Time))
			p, err := sc.Progress.Load(t.Context())
			require.NoError(t, err)
			dp := p.Database(testNS, "orders")
			if !tc.opens {
				assert.Equal(t, []string{note}, res.Notes)
				assert.Contains(t, out.String(), note)
				assert.Nil(t, res.FirstV2BackupAt, "v2's first point in time to recover to isn't known")
				assert.Nil(t, dp.FirstV2BackupAt)
				assert.NotContains(t, out.String(), "v2 recovers")
				return
			}
			assert.Empty(t, res.Notes)
			require.NotNil(t, res.FirstV2BackupAt)
			assert.True(t, first.Equal(res.FirstV2BackupAt.Time), "%s, not %s", res.FirstV2BackupAt, first)
			require.NotNil(t, dp.FirstV2BackupAt)
			assert.True(t, first.Equal(dp.FirstV2BackupAt.Time))
			assert.Contains(t, out.String(), "v2 recovers db-a/orders to any point from 2026-12-21T13:56:21Z on; "+
				"to none between its handover at 2026-12-21T13:55:39Z and then")
		})
	}
}

// TestBackupPITRWindowReadsThatFail checks how reads of the Instance
// that fail end the wait for its point-in-time recovery window. The last
// read may run when the grace ends and fail for that deadline alone, so a
// read that succeeded earlier ends the wait with the note, as when every
// read succeeds; only reads that all failed are an error.
func TestBackupPITRWindowReadsThatFail(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// reads is how many reads of the Instance succeed before every
		// read after them fails.
		reads   int64
		wantErr bool
	}{
		{name: "the last reads fail", reads: 1},
		{name: "every read fails", reads: 0, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := pitrDatabase(inventory.EnginePostgreSQL, true)
			var reads atomic.Int64
			c := interceptor.NewClient(adoptionCluster(t, d), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if u, ok := obj.(*unstructured.Unstructured); ok && u.GroupVersionKind() == InstanceGVK() &&
						reads.Add(1) > tc.reads {
						return context.DeadlineExceeded
					}
					return c.Get(ctx, key, obj, opts...)
				},
			})
			sc, out := newContext(t, c)
			require.NoError(t, updateDatabase(t.Context(), sc, d, func(dp *state.DatabaseProgress, _ *state.Progress) {
				at := metav1.NewTime(time.Date(2026, 12, 21, 13, 55, 39, 0, time.UTC))
				dp.HandoverAt = &at
			}))
			in := d.Instance.DeepCopy()
			pitrStatus(in, map[string]any{"state": "Unavailable", "message": "Waiting for the operator to report a restorable time"})
			require.NoError(t, c.Create(t.Context(), in))
			done := make(chan struct{})
			t.Cleanup(func() { close(done) })
			go complete(t, c, done)

			res := &Result{}
			err := runSteps(t, sc, d, res, StepBackup)
			if tc.wantErr {
				require.Error(t, err)
				assert.Empty(t, res.Notes)
				return
			}
			require.NoError(t, err, out.String())
			assert.Len(t, res.Notes, 1)
			assert.Contains(t, out.String(), "hasn't opened yet")
			assert.Nil(t, res.FirstV2BackupAt)
		})
	}
}

func TestBackupTakesABackupOfEveryOtherStorage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		engine inventory.Engine
		pitr   bool
	}{
		{"PXC", inventory.EnginePXC, true},
		{"PSMDB", inventory.EnginePSMDB, true},
		{"PostgreSQL without PITR", inventory.EnginePostgreSQL, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := pitrDatabase(tc.engine, tc.pitr)
			c := adoptionCluster(t, d)
			sc, out := newContext(t, c)
			done := make(chan struct{})
			t.Cleanup(func() { close(done) })
			go complete(t, c, done)

			res := &Result{}
			require.NoError(t, runSteps(t, sc, d, res, StepBackup))
			assert.Equal(t, []string{BackupName("orders", "s3-other"), BackupName("orders", "s3-main")}, res.Backups)
			assert.Empty(t, res.Notes)
			assert.NotContains(t, out.String(), "point-in-time recovery of")
		})
	}
}

func TestOperatorBackedUp(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "s3-main", operatorBackedUp(pitrDatabase(inventory.EnginePostgreSQL, true)), "PostgreSQL: the Instance's first storage")
	assert.Empty(t, operatorBackedUp(pitrDatabase(inventory.EnginePXC, true)))
	assert.Empty(t, operatorBackedUp(pitrDatabase(inventory.EnginePSMDB, true)))
	d := newDatabase("orders")
	d.Plan.Engine = string(inventory.EnginePostgreSQL)
	assert.Empty(t, operatorBackedUp(d), "no storage")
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

// TestStepOrder pins P1's order: the conversion of v1's backups, and the
// unmarking of the operator's, before the Instance, so that the handover
// follows the Instance at once (#3903); the backup straight after
// wait-ready; verify last.
func TestStepOrder(t *testing.T) {
	t.Parallel()

	ids := make([]string, 0, 9)
	for _, s := range Steps(newDatabase("orders"), testOptions(), &Result{}) {
		ids = append(ids, s.ID)
	}
	want := []string{
		StepCopySecrets, StepSnapshot, StepConvertBackups, StepUnmarkBackups, StepCreateInstance, StepHandover, StepWaitReady, StepBackup, StepVerify,
	}
	assert.Equal(t, want, ids)
}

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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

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

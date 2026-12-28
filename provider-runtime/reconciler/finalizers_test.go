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

package reconciler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// The finalizers follow <group>/<kind>-<purpose>, and none is a legacy
// name.
func TestRuntimeFinalizerNames(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "core.openeverest.io/instance-cleanup", instanceFinalizer.name())
	assert.Equal(t, "backup.openeverest.io/backup-cleanup", backupFinalizer.name())
	assert.Equal(t, "backup.openeverest.io/restore-cleanup", restoreFinalizer.name())
	assert.Equal(t, contract.LegacyProviderFinalizer, instanceFinalizer.legacy())
	assert.Equal(t, contract.LegacyBackupFinalizer, backupFinalizer.legacy())
	assert.Equal(t, contract.LegacyRestoreFinalizer, restoreFinalizer.legacy())
}

func TestRuntimeFinalizer(t *testing.T) {
	t.Parallel()

	f := backupFinalizer
	testCases := []struct {
		name        string
		finalizers  []string
		wantHeld    bool
		wantChanged bool
		wantEnsured []string
		wantRelease []string
	}{
		{
			name:        "none",
			finalizers:  []string{"example.com/keep"},
			wantChanged: true,
			wantEnsured: []string{"example.com/keep", f.name()},
			wantRelease: []string{"example.com/keep"},
		},
		{
			name:        "current",
			finalizers:  []string{f.name(), "example.com/keep"},
			wantHeld:    true,
			wantEnsured: []string{f.name(), "example.com/keep"},
			wantRelease: []string{"example.com/keep"},
		},
		{
			name:        "legacy",
			finalizers:  []string{f.legacy(), "example.com/keep"},
			wantHeld:    true,
			wantChanged: true,
			wantEnsured: []string{"example.com/keep", f.name()},
			wantRelease: []string{"example.com/keep"},
		},
		{
			name:        "both",
			finalizers:  []string{f.legacy(), f.name()},
			wantHeld:    true,
			wantChanged: true,
			wantEnsured: []string{f.name()},
			wantRelease: []string{},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			obj := func() *corev1.ConfigMap {
				return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Finalizers: append([]string(nil), tc.finalizers...)}}
			}
			assert.Equal(t, tc.wantHeld, f.held(obj()))

			ensured := obj()
			assert.Equal(t, tc.wantChanged, f.ensure(ensured))
			assert.Equal(t, tc.wantEnsured, ensured.Finalizers)

			released := obj()
			f.release(released)
			assert.Equal(t, tc.wantRelease, released.Finalizers)
		})
	}
}

// An Instance a runtime from before the rename picked up carries the
// legacy finalizer: the runtime replaces it, and runs the cleanup and lets
// the deletion finish when the Instance is deleted with it.
func TestReconcile_LegacyInstanceFinalizer(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		in       *v1alpha1.Instance
		want     []string
		wantGone bool
	}{
		{
			name: "replaces the legacy finalizer",
			in: readyTestInstance(func(in *v1alpha1.Instance) {
				in.Finalizers = []string{contract.LegacyProviderFinalizer, "example.com/keep"}
			}),
			want: []string{"example.com/keep", instanceFinalizer.name()},
		},
		{
			name: "removes the legacy finalizer once cleanup is done",
			in: readyTestInstance(func(in *v1alpha1.Instance) {
				in.Finalizers = []string{contract.LegacyProviderFinalizer}
				in.DeletionTimestamp = &metav1.Time{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
				in.Status.Phase = v1alpha1.InstancePhaseTerminating
			}),
			wantGone: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := readyTestClient(tc.in).Build()
			r := &ProviderReconciler{provider: &readyTestProvider{}, Client: c}

			key := client.ObjectKeyFromObject(tc.in)
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			got := &v1alpha1.Instance{}
			err = c.Get(t.Context(), key, got)
			if tc.wantGone {
				assert.True(t, apierrors.IsNotFound(err), "the deletion finishes: %v", err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Finalizers)
		})
	}
}

// A Backup or Restore an older runtime ran carries the legacy finalizer,
// which never holds its deletion after cleanup.
func TestReconcile_LegacyOperationFinalizers(t *testing.T) {
	t.Parallel()

	deleted := &metav1.Time{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}

	t.Run("Backup", func(t *testing.T) {
		t.Parallel()
		backup := testBackup(backupv1alpha1.BackupStateSucceeded)
		backup.Finalizers = []string{contract.LegacyBackupFinalizer}
		backup.DeletionTimestamp = deleted
		c := newOperationTestClient(
			testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, "test-provider"), testOperationInstance(), backup,
		)
		r := &backupRuntimeReconciler{client: c, reader: c, provider: &countingBackupProvider{}, providerName: "test-provider"}

		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(backup)})
		require.NoError(t, err)

		err = c.Get(t.Context(), client.ObjectKeyFromObject(backup), &backupv1alpha1.Backup{})
		assert.True(t, apierrors.IsNotFound(err), "the deletion finishes: %v", err)
	})

	t.Run("Restore", func(t *testing.T) {
		t.Parallel()
		restore := &backupv1alpha1.Restore{
			ObjectMeta: metav1.ObjectMeta{
				Name: "rollback", Namespace: "team-a",
				Finalizers:        []string{contract.LegacyRestoreFinalizer},
				DeletionTimestamp: deleted,
			},
			Spec: backupv1alpha1.RestoreSpec{InstanceRef: common.ObjectRef{Name: "orders"}},
		}
		c := newOperationTestClient(restore)
		r := &restoreRuntimeReconciler{client: c, reader: c, provider: &countingBackupProvider{}, providerName: "test-provider"}

		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(restore)})
		require.NoError(t, err)

		err = c.Get(t.Context(), client.ObjectKeyFromObject(restore), &backupv1alpha1.Restore{})
		assert.True(t, apierrors.IsNotFound(err), "the deletion finishes: %v", err)
	})
}

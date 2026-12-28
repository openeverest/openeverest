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

package backup

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	"github.com/openeverest/openeverest/api/v2/contract"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// A BackupStorage an older release protected carries the finalizer under
// its legacy name. The controller replaces it, holds a deletion under it
// while the storage is referenced, and never lets it hang a deletion.
func TestBackupStorageReconcile_LegacyFinalizer(t *testing.T) {
	t.Parallel()

	deleted := &metav1.Time{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	referrer := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "ns"},
		Spec: corev1alpha1.InstanceSpec{Backup: &corev1alpha1.InstanceBackupSpec{
			Storages: []corev1alpha1.InstanceBackupStorage{{StorageRef: apicommon.ObjectRef{Name: "store"}}},
		}},
	}
	testCases := []struct {
		name       string
		finalizers []string
		deleting   bool
		referrers  []client.Object
		want       []string
		wantGone   bool
	}{
		{
			name:       "replaces the legacy finalizer",
			finalizers: []string{contract.LegacyBackupStorageFinalizer, "example.com/keep"},
			want:       []string{"example.com/keep", backupStorageFinalizer},
		},
		{
			name:       "holds a deletion under the legacy finalizer while the storage is referenced",
			finalizers: []string{contract.LegacyBackupStorageFinalizer},
			deleting:   true,
			referrers:  []client.Object{referrer},
			want:       []string{contract.LegacyBackupStorageFinalizer},
		},
		{
			name:       "lets the deletion finish once nothing references the storage",
			finalizers: []string{contract.LegacyBackupStorageFinalizer},
			deleting:   true,
			wantGone:   true,
		},
		{
			name:       "removes both names",
			finalizers: []string{contract.LegacyBackupStorageFinalizer, backupStorageFinalizer},
			deleting:   true,
			wantGone:   true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			storage := verdictStorage(`{}`, nil)
			storage.Finalizers = tc.finalizers
			if tc.deleting {
				storage.DeletionTimestamp = deleted
			}
			c := newFinalizerTestClient(t, append([]client.Object{storage}, tc.referrers...)...)
			r := &BackupStorageReconciler{Client: c}

			_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(storage)})
			require.NoError(t, err)

			got := &backupv1alpha1.BackupStorage{}
			err = c.Get(t.Context(), client.ObjectKeyFromObject(storage), got)
			if tc.wantGone {
				assert.True(t, apierrors.IsNotFound(err), "the deletion finishes: %v", err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Finalizers)
		})
	}
}

// newFinalizerTestClient is newVerdictTestClient with the indexes the
// referrer lookup of a deleted storage lists by.
func newFinalizerTestClient(t *testing.T, objs ...client.Object) client.Client { //nolint:ireturn
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, backupv1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1alpha1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithTypeConverters(backupTypeConverter(t), managedfields.NewDeducedTypeConverter()).
		WithObjects(objs...).
		WithStatusSubresource(&backupv1alpha1.BackupStorage{}).
		WithIndex(&corev1alpha1.Instance{}, instanceBackupStorageRefField, instanceStorageNames).
		WithIndex(&backupv1alpha1.Backup{}, backupStorageNameField, backupStorageNames).
		WithIndex(&backupv1alpha1.Restore{}, restoreStorageRefField, restoreStorageNames).
		WithIndex(&backupv1alpha1.BackupImport{}, backupImportStorageRefField, backupImportStorageNames).
		Build()
}

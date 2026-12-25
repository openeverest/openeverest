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
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
)

func TestBackupReconcile_DeletesOrphanedBackup(t *testing.T) {
	t.Parallel()

	for _, otherFinalizer := range []string{"", "example.com/cleanup"} {
		t.Run("other finalizer="+otherFinalizer, func(t *testing.T) {
			t.Parallel()
			backup := testBackup(backupv1alpha1.BackupStateSucceeded)
			now := metav1.Now()
			backup.DeletionTimestamp = &now
			if otherFinalizer != "" {
				backup.Finalizers = append(backup.Finalizers, otherFinalizer)
			}
			c := newOperationTestClient(backup, testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, "test-provider"))
			// No provider is needed once the source Instance is confirmed absent.
			r := &backupRuntimeReconciler{client: c, reader: c, providerName: "test-provider"}
			key := client.ObjectKeyFromObject(backup)
			result, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Zero(t, result)

			got := &backupv1alpha1.Backup{}
			err = c.Get(t.Context(), key, got)
			if otherFinalizer == "" {
				require.True(t, apierrors.IsNotFound(err), "the terminating backup must be deleted, got %v", err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{otherFinalizer}, got.Finalizers)
			assert.NotNil(t, got.DeletionTimestamp)
		})
	}
}

func TestBackupReconcile_OrphanDeletionGuards(t *testing.T) {
	t.Parallel()
	readErr := errors.New("instance read failed")
	tests := []struct {
		name           string
		instanceExists bool
		readErr        error
		finalizer      string
		providerName   string
		wantRead       bool
		wantRequeue    bool
	}{
		{
			name:           "instance missing only from cache",
			instanceExists: true,
			finalizer:      backupRuntimeFinalizer,
			providerName:   "test-provider",
			wantRead:       true,
			wantRequeue:    true,
		},
		{
			name:         "uncached read fails",
			readErr:      readErr,
			finalizer:    backupRuntimeFinalizer,
			providerName: "test-provider",
			wantRead:     true,
			wantRequeue:  true,
		},
		{name: "runtime finalizer already absent", finalizer: "example.com/cleanup", providerName: "test-provider"},
		{name: "another provider owns the class", finalizer: backupRuntimeFinalizer, providerName: "other-provider"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			backup := testBackup(backupv1alpha1.BackupStateSucceeded)
			now := metav1.Now()
			backup.DeletionTimestamp = &now
			backup.Finalizers = []string{tc.finalizer}
			c := newOperationTestClient(backup, testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, tc.providerName))
			uncached := fake.NewClientBuilder().WithScheme(newTestScheme()).Build()
			if tc.instanceExists {
				require.NoError(t, uncached.Create(t.Context(), testOperationInstance()))
			}
			reads := 0
			reader := interceptor.NewClient(uncached, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					reads++
					if tc.readErr != nil {
						return tc.readErr
					}
					return c.Get(ctx, key, obj, opts...)
				},
			})
			r := &backupRuntimeReconciler{client: c, reader: reader, providerName: "test-provider"}
			key := client.ObjectKeyFromObject(backup)
			result, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			if tc.readErr != nil {
				require.ErrorIs(t, err, tc.readErr)
			} else {
				require.NoError(t, err)
			}
			if tc.wantRequeue {
				assert.Equal(t, defaultBackupRequeue, result.RequeueAfter)
			} else {
				assert.Zero(t, result)
			}
			assert.Equal(t, tc.wantRead, reads > 0)
			got := &backupv1alpha1.Backup{}
			require.NoError(t, c.Get(t.Context(), key, got))
			assert.Equal(t, []string{tc.finalizer}, got.Finalizers)
		})
	}
}

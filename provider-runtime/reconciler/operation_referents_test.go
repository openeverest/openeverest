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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
)

type countingBackupProvider struct {
	backupTestProvider

	backups  int
	restores int
	cleanups int
}

func (p *countingBackupProvider) CleanupRestore(*controller.Context, *backupv1alpha1.Restore) (bool, error) {
	p.cleanups++
	return true, nil
}

func (p *countingBackupProvider) SyncBackup(*controller.Context, *backupv1alpha1.Backup) (controller.BackupExecutionStatus, error) {
	p.backups++
	return controller.BackupExecutionStatus{}, nil
}

func (p *countingBackupProvider) SyncRestore(*controller.Context, *backupv1alpha1.Restore) (controller.RestoreExecutionStatus, error) {
	p.restores++
	return controller.RestoreExecutionStatus{}, nil
}

func newOperationTestClient(objs ...client.Object) client.Client { //nolint:ireturn
	scheme := newTestScheme()
	_ = corev1.AddToScheme(scheme)
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&backupv1alpha1.Backup{}, &backupv1alpha1.Restore{}, &backupv1alpha1.BackupImport{}).
		WithIndex(&backupv1alpha1.Restore{}, controller.IndexRestoreInstanceName, func(obj client.Object) []string {
			rs, ok := obj.(*backupv1alpha1.Restore)
			if !ok {
				return nil
			}
			return []string{rs.Spec.InstanceRef.Name}
		}).
		Build()
}

func testOperationInstance() *v1alpha1.Instance {
	return &v1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "team-a", UID: "orders-uid"},
		Spec:       v1alpha1.InstanceSpec{ProviderRef: common.ObjectRef{Name: "test-provider"}},
	}
}

func testStoppedOperationInstance() *v1alpha1.Instance {
	in := testOperationInstance()
	in.Spec.Lifecycle = &v1alpha1.InstanceLifecycleSpec{RunPolicy: v1alpha1.InstanceLifecycleRunPolicyStopped}
	return in
}

func testBackup(state backupv1alpha1.BackupState) *backupv1alpha1.Backup {
	return &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "nightly",
			Namespace:  "team-a",
			Finalizers: []string{backupRuntimeFinalizer},
		},
		Spec: backupv1alpha1.BackupSpec{
			Origin: backupv1alpha1.BackupOrigin{
				Type:        backupv1alpha1.BackupOriginTypeInstance,
				InstanceRef: &common.ObjectRef{Name: "orders"},
			},
			ClassRef:   common.ObjectRef{Name: "pbm"},
			StorageRef: common.ObjectRef{Name: "s3-prod"},
		},
		Status: backupv1alpha1.BackupStatus{State: state},
	}
}

func TestBackupReconcile_WaitsForReferents(t *testing.T) {
	t.Parallel()

	class := func() client.Object {
		return testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, "test-provider")
	}
	tests := []struct {
		name        string
		state       backupv1alpha1.BackupState
		schedule    string
		operatorRef bool
		objs        func() []client.Object
		wantState   backupv1alpha1.BackupState
		wantMessage string
		wantSynced  bool
	}{
		{
			name:        "missing instance before the backup starts",
			objs:        func() []client.Object { return []client.Object{class()} },
			wantState:   backupv1alpha1.BackupStatePending,
			wantMessage: "instance orders not found in team-a",
		},
		{
			name:        "instance deleted while the backup runs",
			state:       backupv1alpha1.BackupStateRunning,
			objs:        func() []client.Object { return []client.Object{class()} },
			wantState:   backupv1alpha1.BackupStateFailed,
			wantMessage: "instance orders was deleted while the backup was running",
		},
		{
			name:      "a finished backup never fails for losing its instance",
			state:     backupv1alpha1.BackupStateSucceeded,
			objs:      func() []client.Object { return []client.Object{class()} },
			wantState: backupv1alpha1.BackupStateSucceeded,
		},
		{
			name:        "missing storage",
			objs:        func() []client.Object { return []client.Object{class(), testOperationInstance()} },
			wantState:   backupv1alpha1.BackupStatePending,
			wantMessage: "backup storage s3-prod not found in team-a",
		},
		{
			name: "storage not accepted",
			objs: func() []client.Object {
				return []client.Object{class(), testOperationInstance(), testBackupStorage("s3-prod", "s3-keys", metav1.ConditionFalse)}
			},
			wantState:   backupv1alpha1.BackupStatePending,
			wantMessage: "backup storage s3-prod is not accepted: CredentialsNotFound: ",
		},
		{
			name:        "stopped instance holds a backup that has not started",
			objs:        func() []client.Object { return []client.Object{class(), testStoppedOperationInstance()} },
			wantState:   backupv1alpha1.BackupStatePending,
			wantMessage: "instance is stopped: 'orders'",
		},
		{
			name:        "stopped instance holds a backup retrying an error",
			state:       backupv1alpha1.BackupStateError,
			objs:        func() []client.Object { return []client.Object{class(), testStoppedOperationInstance()} },
			wantState:   backupv1alpha1.BackupStatePending,
			wantMessage: "instance is stopped: 'orders'",
		},
		{
			name:        "stopped instance leaves an operator-created backup to finish",
			operatorRef: true,
			objs: func() []client.Object {
				return []client.Object{
					class(), testStoppedOperationInstance(), testBackupStorage("s3-prod", "s3-keys", metav1.ConditionTrue), testSecret("s3-keys"),
				}
			},
			wantSynced: true,
		},
		{
			name:     "a scheduled backup is adopted while its instance is stopped",
			schedule: "daily",
			objs: func() []client.Object {
				return []client.Object{
					class(), testStoppedOperationInstance(), testBackupStorage("s3-prod", "s3-keys", metav1.ConditionTrue), testSecret("s3-keys"),
				}
			},
			wantSynced: true,
		},
		{
			name:  "a running backup is left to finish after its instance is stopped",
			state: backupv1alpha1.BackupStateRunning,
			objs: func() []client.Object {
				return []client.Object{
					class(), testStoppedOperationInstance(), testBackupStorage("s3-prod", "s3-keys", metav1.ConditionTrue), testSecret("s3-keys"),
				}
			},
			wantSynced: true,
		},
		{
			name: "every referent present",
			objs: func() []client.Object {
				return []client.Object{
					class(), testOperationInstance(), testBackupStorage("s3-prod", "s3-keys", metav1.ConditionTrue), testSecret("s3-keys"),
				}
			},
			wantSynced: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			backup := testBackup(tc.state)
			backup.Spec.ScheduleName = tc.schedule
			if tc.operatorRef {
				backup.Status.OperatorBackupRef = &common.TypedObjectRef{
					Kind: "OperatorBackup",
					Name: "nightly-operator",
				}
			}
			c := newOperationTestClient(append(tc.objs(), backup)...)
			p := &countingBackupProvider{}
			r := &backupRuntimeReconciler{client: c, reader: c, provider: p, providerName: "test-provider"}

			key := client.ObjectKey{Namespace: "team-a", Name: "nightly"}
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			got := &backupv1alpha1.Backup{}
			require.NoError(t, c.Get(t.Context(), key, got))
			if tc.wantSynced {
				assert.Equal(t, 1, p.backups)
				assert.Equal(t, "prod/backups/team-a/orders/orders-uid/s3-prod", got.Status.Path)
				return
			}
			assert.Zero(t, p.backups, "the provider must not be called")
			assert.Equal(t, tc.wantState, got.Status.State)
			assert.Equal(t, tc.wantMessage, got.Status.Message)
		})
	}
}

func TestRestoreReconcile_WaitsForInstance(t *testing.T) {
	t.Parallel()

	source := testBackup(backupv1alpha1.BackupStateSucceeded)
	source.Name = "nightly-1"
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "rollback", Namespace: "team-a"},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: common.ObjectRef{Name: "orders"},
			DataSource: backupv1alpha1.DataSource{
				Type:   backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: common.ObjectRef{Name: "nightly-1"}},
			},
		},
	}
	c := newOperationTestClient(
		testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, "test-provider"), source, restore,
	)
	p := &countingBackupProvider{}
	r := &restoreRuntimeReconciler{client: c, reader: c, provider: p, providerName: "test-provider"}

	key := client.ObjectKeyFromObject(restore)
	_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
	require.NoError(t, err)

	got := &backupv1alpha1.Restore{}
	require.NoError(t, c.Get(t.Context(), key, got))
	assert.Equal(t, backupv1alpha1.RestoreStatePending, got.Status.State)
	assert.Equal(t, "instance orders not found in team-a", got.Status.Message)
	assert.Zero(t, p.restores, "the provider must not be called")

	reqs := r.restoresForInstance(t.Context(), testOperationInstance())
	require.Len(t, reqs, 1)
	assert.Equal(t, "rollback", reqs[0].Name)
}

func TestRestoreReconcile_StoppedInstance(t *testing.T) {
	t.Parallel()

	source := testBackup(backupv1alpha1.BackupStateSucceeded)
	source.Name = "nightly-1"
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "rollback", Namespace: "team-a"},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: common.ObjectRef{Name: "orders"},
			DataSource: backupv1alpha1.DataSource{
				Type:   backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: common.ObjectRef{Name: "nightly-1"}},
			},
		},
	}
	instance := testStoppedOperationInstance()
	instance.Status.Conditions = []metav1.Condition{{
		Type:   v1alpha1.ConditionStopped,
		Status: metav1.ConditionTrue,
		Reason: v1alpha1.ReasonRequested,
	}}
	c := newOperationTestClient(
		testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, "test-provider"), source, restore,
		instance,
	)
	p := &countingBackupProvider{}
	r := &restoreRuntimeReconciler{client: c, reader: c, provider: p, providerName: "test-provider"}

	key := client.ObjectKeyFromObject(restore)
	for range 2 { // the first pass adds the finalizer
		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
	}

	got := &backupv1alpha1.Restore{}
	require.NoError(t, c.Get(t.Context(), key, got))
	assert.Equal(t, backupv1alpha1.RestoreStateFailed, got.Status.State)
	assert.Equal(t, "InstanceStopped: instance is stopped: 'orders'", got.Status.Message)
	assert.Zero(t, p.restores, "the provider must not be called while the instance is stopped")
}

func TestRestoreReconcile_StoppingInstance(t *testing.T) {
	t.Parallel()

	source := testBackup(backupv1alpha1.BackupStateSucceeded)
	source.Name = "nightly-1"
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "rollback", Namespace: "team-a"},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: common.ObjectRef{Name: "orders"},
			DataSource: backupv1alpha1.DataSource{
				Type:   backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: common.ObjectRef{Name: "nightly-1"}},
			},
		},
	}
	c := newOperationTestClient(
		testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, "test-provider"),
		source,
		restore,
		testStoppedOperationInstance(),
	)
	p := &countingBackupProvider{}
	r := &restoreRuntimeReconciler{client: c, reader: c, provider: p, providerName: "test-provider"}
	key := client.ObjectKeyFromObject(restore)

	for range 2 {
		_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
	}
	assert.Equal(t, 1, p.restores, "a stop request waits for a pending restore to finish")
}

func TestStopBlockedByOperation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		operation client.Object
		want      string
	}{
		{
			name: "pending restore",
			operation: &backupv1alpha1.Restore{
				ObjectMeta: metav1.ObjectMeta{Name: "rollback", Namespace: "team-a"},
				Spec:       backupv1alpha1.RestoreSpec{InstanceRef: common.ObjectRef{Name: "orders"}},
				Status:     backupv1alpha1.RestoreStatus{State: backupv1alpha1.RestoreStatePending},
			},
			want: "Waiting for restore rollback to finish before stopping",
		},
		{
			name:      "running backup",
			operation: testBackup(backupv1alpha1.BackupStateRunning),
			want:      "Waiting for backup nightly to finish before stopping",
		},
		{
			name:      "held pending backup",
			operation: testBackup(backupv1alpha1.BackupStatePending),
		},
		{
			name: "operator-created pending backup",
			operation: func() *backupv1alpha1.Backup {
				backup := testBackup(backupv1alpha1.BackupStatePending)
				backup.Status.OperatorBackupRef = &common.TypedObjectRef{
					Kind: "OperatorBackup",
					Name: "nightly-operator",
				}
				return backup
			}(),
			want: "Waiting for backup nightly to finish before stopping",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newReadyTestReconciler(&backupTestProvider{}, tc.operation)
			got, err := r.stopBlockedByOperation(t.Context(), testStoppedOperationInstance())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestBackupsForReferents(t *testing.T) {
	t.Parallel()

	finished := testBackup(backupv1alpha1.BackupStateSucceeded)
	finished.Name = "finished"
	otherStorage := testBackup("")
	otherStorage.Name = "other-storage"
	otherStorage.Spec.StorageRef.Name = "s3-dev"
	c := newOperationTestClient(
		testBackup(""), finished, otherStorage,
		testBackupStorage("s3-prod", "prod-keys", metav1.ConditionTrue), testBackupStorage("s3-dev", "dev-keys", metav1.ConditionTrue),
	)
	r := &backupRuntimeReconciler{client: c, reader: c, providerName: "test-provider"}

	names := func(reqs []reconcile.Request) []string {
		out := make([]string, 0, len(reqs))
		for _, req := range reqs {
			out = append(out, req.Name)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"nightly", "other-storage"},
		names(r.backupsForInstance(t.Context(), testOperationInstance())),
	)
	assert.ElementsMatch(t, []string{"nightly"},
		names(r.backupsForStorage(t.Context(), testBackupStorage("s3-prod", "", ""))),
	)
	assert.ElementsMatch(t, []string{"other-storage"},
		names(r.backupsForSecret(t.Context(), testSecret("dev-keys"))),
	)
}

func TestBackupReconcile_Target(t *testing.T) {
	t.Parallel()

	storageClass := func() *backupv1alpha1.BackupClass {
		return testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, "test-provider")
	}
	snapshotClass := func() *backupv1alpha1.BackupClass {
		bc := storageClass()
		bc.Spec.BackupStorageClasses = nil
		bc.Spec.VolumeSnapshot = &backupv1alpha1.BackupClassVolumeSnapshot{}
		return bc
	}
	snapshot := func(b *backupv1alpha1.Backup) {
		b.Spec.StorageRef.Name = ""
		b.Spec.VolumeSnapshot = &backupv1alpha1.BackupVolumeSnapshot{}
	}
	tests := []struct {
		name        string
		class       *backupv1alpha1.BackupClass
		mutate      func(*backupv1alpha1.Backup)
		wantMessage string
	}{
		{name: "class with volume snapshots syncs a volume snapshot backup", class: snapshotClass(), mutate: snapshot},
		{
			name: "class without storage fails a backup that names one", class: snapshotClass(),
			wantMessage: `BackupClass "pbm" writes to no BackupStorage`,
		},
		{
			name: "class without volume snapshots fails a volume snapshot backup", class: storageClass(), mutate: snapshot,
			wantMessage: `BackupClass "pbm" does not take volume snapshots`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBackup("")
			if tc.mutate != nil {
				tc.mutate(b)
			}
			c := newOperationTestClient(tc.class, testOperationInstance(), b)
			p := &countingBackupProvider{}
			r := &backupRuntimeReconciler{client: c, reader: c, provider: p, providerName: "test-provider"}

			key := client.ObjectKey{Namespace: "team-a", Name: "nightly"}
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			got := &backupv1alpha1.Backup{}
			require.NoError(t, c.Get(t.Context(), key, got))
			if tc.wantMessage == "" {
				assert.Equal(t, 1, p.backups)
				assert.Empty(t, got.Status.Path, "a volume snapshot backup has no path in a storage")
				return
			}
			assert.Zero(t, p.backups, "the provider must not be called")
			assert.Equal(t, backupv1alpha1.BackupStateFailed, got.Status.State)
			assert.Contains(t, got.Status.Message, tc.wantMessage)
		})
	}
}

// With several providers installed, every runtime sees the deletion of a
// Restore and the finalizer has one name. Only the runtime that executes the
// Restore's class may clean it up and remove the finalizer.
func TestRestoreReconcile_DeletionIsCleanedUpByItsExecutor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		executor     string
		wantCleanups int
		wantRemoved  bool
	}{
		{name: "the executor of the class", executor: "test-provider", wantCleanups: 1, wantRemoved: true},
		{name: "another provider", executor: "other-provider"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := testBackup(backupv1alpha1.BackupStateSucceeded)
			source.Name = "nightly-1"
			deleted := metav1.Now()
			restore := &backupv1alpha1.Restore{
				ObjectMeta: metav1.ObjectMeta{
					Name: "rollback", Namespace: "team-a",
					Finalizers: []string{restoreRuntimeFinalizer}, DeletionTimestamp: &deleted,
				},
				Spec: backupv1alpha1.RestoreSpec{
					InstanceRef: common.ObjectRef{Name: "orders"},
					DataSource: backupv1alpha1.DataSource{
						Type:   backupv1alpha1.DataSourceTypeBackup,
						Backup: &backupv1alpha1.DataSourceBackup{BackupRef: common.ObjectRef{Name: "nightly-1"}},
					},
				},
			}
			c := newOperationTestClient(
				testBackupClass(backupv1alpha1.BackupExecutionModeProviderManaged, tc.executor),
				testOperationInstance(), source, restore,
			)
			p := &countingBackupProvider{}
			r := &restoreRuntimeReconciler{client: c, reader: c, provider: p, providerName: "test-provider"}

			key := client.ObjectKeyFromObject(restore)
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
			require.NoError(t, err)

			assert.Equal(t, tc.wantCleanups, p.cleanups)
			got := &backupv1alpha1.Restore{}
			err = c.Get(t.Context(), key, got)
			if tc.wantRemoved {
				assert.True(t, apierrors.IsNotFound(err), "the finalizer must be removed so the Restore goes away")
				return
			}
			require.NoError(t, err)
			assert.Contains(t, got.Finalizers, restoreRuntimeFinalizer)
		})
	}
}

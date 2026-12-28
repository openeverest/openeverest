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

package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	"github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// seedingInstance returns an Instance seeded from a Backup that no longer
// exists, as after its source Instance was deleted with the Cascade policy.
func seedingInstance(conditions ...metav1.Condition) *v1alpha1.Instance {
	return &v1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "clone", Namespace: "ns"},
		Spec: v1alpha1.InstanceSpec{
			DataSource: &backupv1alpha1.DataSource{
				Type: backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{
					BackupRef: common.ObjectRef{Name: "deleted-with-its-instance"},
				},
			},
		},
		Status: v1alpha1.InstanceStatus{Conditions: conditions},
	}
}

func seededCondition() metav1.Condition {
	return metav1.Condition{
		Type:    v1alpha1.ConditionDataSourceReady,
		Status:  metav1.ConditionTrue,
		Reason:  v1alpha1.ReasonDataSourceSucceeded,
		Message: `Instance seeded from Backup "deleted-with-its-instance"`,
	}
}

// seededStatus is what a seeded Instance reports, whatever the source's state.
func seededStatus() DataSourceStatus {
	return DataSourceStatus{
		Done:    true,
		State:   DataSourceStateSucceeded,
		Reason:  v1alpha1.ReasonDataSourceSucceeded,
		Message: seededCondition().Message,
	}
}

func newDataSourceTestContext(t *testing.T, in *v1alpha1.Instance) *Context {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(s))
	require.NoError(t, backupv1alpha1.AddToScheme(s))
	cl := fake.NewClientBuilder().WithScheme(s).WithObjects(in).Build()

	return NewContext(context.Background(), cl, in, "test-provider")
}

func TestReconcileDataSource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		conditions []metav1.Condition
		expected   DataSourceStatus
	}{
		{
			name: "waits for a missing source until seeded, and says it cannot go on",
			expected: DataSourceStatus{
				Done:    false,
				State:   DataSourceStateWaiting,
				Blocked: true,
				Reason:  v1alpha1.ReasonDataSourceSourceBackupNotFound,
				Message: `source Backup "deleted-with-its-instance" not found in namespace "ns"`,
			},
		},
		{
			name:       "stays seeded after the source is deleted",
			conditions: []metav1.Condition{seededCondition()},
			expected:   seededStatus(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := newDataSourceTestContext(t, seedingInstance(tc.conditions...))

			got, err := c.ReconcileDataSource()
			require.NoError(t, err)
			assert.Equal(t, tc.expected, got)
			assert.Equal(t, &tc.expected, c.GetDataSourceStatus())

			restores := &backupv1alpha1.RestoreList{}
			require.NoError(t, c.Client().List(context.Background(), restores))
			assert.Empty(t, restores.Items)
		})
	}
}

// A source Backup that is not finished may still finish, so seeding is in
// progress. One that failed or is being deleted never will: seeding cannot
// go on.
func TestReconcileDataSource_SourceBackupNotSucceeded(t *testing.T) {
	t.Parallel()

	tests := []struct {
		state       backupv1alpha1.BackupState
		wantBlocked bool
	}{
		{state: "", wantBlocked: false},
		{state: backupv1alpha1.BackupStatePending, wantBlocked: false},
		{state: backupv1alpha1.BackupStateRunning, wantBlocked: false},
		{state: backupv1alpha1.BackupStateError, wantBlocked: false},
		{state: backupv1alpha1.BackupStateFailed, wantBlocked: true},
		{state: backupv1alpha1.BackupStateDeleting, wantBlocked: true},
	}

	for _, tc := range tests {
		t.Run(string(tc.state), func(t *testing.T) {
			t.Parallel()

			c := newDataSourceTestContext(t, seedingInstance())
			require.NoError(t, c.Client().Create(context.Background(), &backupv1alpha1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "deleted-with-its-instance", Namespace: "ns"},
				Status:     backupv1alpha1.BackupStatus{State: tc.state},
			}))

			got, err := c.ReconcileDataSource()

			require.NoError(t, err)
			assert.Equal(t, DataSourceStateWaiting, got.State)
			assert.Equal(t, v1alpha1.ReasonDataSourceSourceBackupNotSucceeded, got.Reason)
			assert.Equal(t, tc.wantBlocked, got.Blocked)
		})
	}
}

func TestSetDataSourceStatus(t *testing.T) {
	t.Parallel()

	waitingForCluster := DataSourceStatus{
		Done:    false,
		State:   DataSourceStateWaiting,
		Reason:  v1alpha1.ReasonDataSourceWaitingForCluster,
		Message: "waiting for the cluster to be Ready",
	}

	tests := []struct {
		name       string
		conditions []metav1.Condition
		expected   DataSourceStatus
	}{
		{
			name:     "stages the provider status until seeded",
			expected: waitingForCluster,
		},
		{
			name:       "keeps a seeded instance seeded",
			conditions: []metav1.Condition{seededCondition()},
			expected:   seededStatus(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := newDataSourceTestContext(t, seedingInstance(tc.conditions...))

			c.SetDataSourceStatus(waitingForCluster)
			assert.Equal(t, &tc.expected, c.GetDataSourceStatus())
		})
	}
}

// TestReconcileDataSource_ClassVerdict checks that the source's class is
// judged by the compatibility core publishes for the Instance's provider,
// whatever its execution mode.
func TestReconcileDataSource_ClassVerdict(t *testing.T) {
	t.Parallel()

	class := func(mode backupv1alpha1.BackupExecutionMode, providers ...backupv1alpha1.BackupClassProviderCompatibility) *backupv1alpha1.BackupClass {
		return &backupv1alpha1.BackupClass{
			ObjectMeta: metav1.ObjectMeta{Name: "pbm", Generation: 2},
			Spec:       backupv1alpha1.BackupClassSpec{ExecutionMode: mode},
			Status:     backupv1alpha1.BackupClassStatus{Providers: providers},
		}
	}
	entry := func(c backupv1alpha1.Compatibility, reason string, generation int64) backupv1alpha1.BackupClassProviderCompatibility {
		return backupv1alpha1.BackupClassProviderCompatibility{Name: "test-provider", Compatibility: c, Reason: reason, ClassGeneration: generation}
	}

	tests := []struct {
		name     string
		class    *backupv1alpha1.BackupClass
		expected DataSourceStatus
	}{
		{
			name:  "incompatible class fails",
			class: class(backupv1alpha1.BackupExecutionModeProviderManaged, entry(backupv1alpha1.CompatibilityIncompatible, backupv1alpha1.ReasonSpecDrift, 2)),
			expected: DataSourceStatus{
				Done:    true,
				State:   DataSourceStateFailed,
				Reason:  v1alpha1.ReasonDataSourceClassUnsupported,
				Message: `BackupClass "pbm" is incompatible with provider "test-provider": SpecDrift`,
			},
		},
		{
			name:  "pending class waits",
			class: class(backupv1alpha1.BackupExecutionModeProviderManaged, entry(backupv1alpha1.CompatibilityCompatible, "", 1)),
			expected: DataSourceStatus{
				Done:   false,
				State:  DataSourceStateWaiting,
				Reason: v1alpha1.ReasonDataSourceClassPending,
				Message: `BackupClass "pbm" is pending for provider "test-provider": VerdictPending: ` +
					`the verdict on BackupClass "pbm" for Provider "test-provider" predates generation 2 of the class`,
			},
		},
		{
			name:  "compatible class of a mode the runtime does not know is not rejected",
			class: class("Other", entry(backupv1alpha1.CompatibilityCompatible, "", 2)),
			expected: DataSourceStatus{
				Done:    false,
				State:   DataSourceStateWaiting,
				Blocked: true,
				Reason:  v1alpha1.ReasonDataSourceStorageMismatch,
				Message: `Instance.spec.backup.storages does not include storage "s3-prod" used by Backup "deleted-with-its-instance"`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := runtime.NewScheme()
			require.NoError(t, v1alpha1.AddToScheme(s))
			require.NoError(t, backupv1alpha1.AddToScheme(s))
			in := seedingInstance()
			source := &backupv1alpha1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "deleted-with-its-instance", Namespace: "ns"},
				Spec: backupv1alpha1.BackupSpec{
					ClassRef:   common.ObjectRef{Name: "pbm"},
					StorageRef: common.ObjectRef{Name: "s3-prod"},
				},
				Status: backupv1alpha1.BackupStatus{State: backupv1alpha1.BackupStateSucceeded},
			}
			cl := fake.NewClientBuilder().WithScheme(s).WithObjects(in, source, tc.class).Build()
			c := NewContext(context.Background(), cl, in, "test-provider")

			got, err := c.ReconcileDataSource()
			require.NoError(t, err)
			assert.Equal(t, tc.expected, got)
		})
	}
}

// The seeding Restore carries the runtime's Instance label, never
// app.kubernetes.io/instance, which Helm and Argo CD own.
func TestReconcileDataSource_RestoreLabels(t *testing.T) {
	t.Parallel()

	s := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(s))
	require.NoError(t, backupv1alpha1.AddToScheme(s))
	in := seedingInstance()
	// A volume snapshot Backup names no storage, so the Instance needs none.
	source := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "deleted-with-its-instance", Namespace: "ns"},
		Spec:       backupv1alpha1.BackupSpec{ClassRef: common.ObjectRef{Name: "snap"}},
		Status:     backupv1alpha1.BackupStatus{State: backupv1alpha1.BackupStateSucceeded},
	}
	class := &backupv1alpha1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: "snap", Generation: 1},
		Spec:       backupv1alpha1.BackupClassSpec{ExecutionMode: backupv1alpha1.BackupExecutionModeProviderManaged},
		Status: backupv1alpha1.BackupClassStatus{Providers: []backupv1alpha1.BackupClassProviderCompatibility{{
			Name: "test-provider", Compatibility: backupv1alpha1.CompatibilityCompatible, ClassGeneration: 1,
		}}},
	}
	cl := fake.NewClientBuilder().WithScheme(s).WithObjects(in, source, class).Build()
	c := NewContext(context.Background(), cl, in, "test-provider")

	_, err := c.ReconcileDataSource()
	require.NoError(t, err)

	restore := &backupv1alpha1.Restore{}
	require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "clone" + DataSourceRestoreNameSuffix}, restore))
	assert.Equal(t, "clone", restore.Labels[InstanceLabel])
	assert.NotContains(t, restore.Labels, "app.kubernetes.io/instance")
}

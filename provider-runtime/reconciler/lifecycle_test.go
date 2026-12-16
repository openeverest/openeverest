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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
)

func TestStopAwareStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		stop       bool
		wasStopped bool
		reported   controller.Status
		wantReason string
		wantMsg    string
		converged  bool
	}{
		{
			name:     "running instance is untouched",
			reported: controller.Progressing("scaling"),
			wantMsg:  "scaling",
		},
		{
			name:       "stop requested, operator not stopped yet",
			stop:       true,
			reported:   controller.Ready(),
			wantReason: v1alpha1.ReasonStopping,
			wantMsg:    stoppingMessage,
		},
		{
			name:       "provider's own stopping message is kept",
			stop:       true,
			reported:   controller.Progressing("2 of 3 pods stopped"),
			wantReason: v1alpha1.ReasonStopping,
			wantMsg:    "2 of 3 pods stopped",
		},
		{
			name:       "stopped",
			stop:       true,
			reported:   controller.Stopped(),
			wantReason: v1alpha1.ReasonStopped,
			wantMsg:    "the engine is stopped",
			converged:  true,
		},
		{
			name:       "failure while stopping is reported",
			stop:       true,
			reported:   controller.Failed("operator error"),
			wantReason: v1alpha1.ReasonStopping,
			wantMsg:    "operator error",
		},
		{
			name:       "start requested, operator still stopped",
			wasStopped: true,
			reported:   controller.Stopped(),
			wantReason: v1alpha1.ReasonStarting,
			wantMsg:    startingMessage,
		},
		{
			name:       "starting after a suspension",
			wasStopped: true,
			reported:   controller.Progressing("1 of 3 pods ready"),
			wantReason: v1alpha1.ReasonStarting,
			wantMsg:    "1 of 3 pods ready",
		},
		{
			name:       "startd",
			wasStopped: true,
			reported:   controller.Ready(),
			converged:  true,
		},
		{
			name:     "start-up of a new instance is not starting",
			reported: controller.Progressing("initializing"),
			wantMsg:  "initializing",
		},
		{
			name:     "stopped outside OpenEverest is a problem",
			reported: controller.Stopped(),
			wantMsg:  "the engine is stopped",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := &v1alpha1.Instance{}
			if tc.stop {
				in.Spec.Lifecycle = &v1alpha1.InstanceLifecycleSpec{RunPolicy: v1alpha1.InstanceLifecycleRunPolicyStopped}
			}
			if tc.wasStopped {
				in.Status.Conditions = []metav1.Condition{{
					Type:   v1alpha1.ConditionStopped,
					Status: metav1.ConditionTrue,
					Reason: v1alpha1.ReasonRequested,
				}}
			}

			status, reason := stopAwareStatus(in, tc.reported)

			assert.Equal(t, tc.wantReason, reason)
			assert.Equal(t, tc.wantMsg, status.Message)
			assert.Equal(t, tc.converged, status.Converged)
			if tc.name == "stopped outside OpenEverest is a problem" {
				require.Len(t, status.Problems, 1)
				assert.Equal(t, "StoppedOutsideOpenEverest", status.Problems[0].Reason)
			}
		})
	}
}

// maintenanceRequestingProvider asks for one approved disruptive action on
// every Sync.
type maintenanceRequestingProvider struct{ readyTestProvider }

func (p *maintenanceRequestingProvider) Sync(c *controller.Context) error {
	c.RequestMaintenance("upgrade-to-0.3", "converge", controller.MaintenanceRollingRestart)
	return nil
}

func TestReconcile_StopKeepsExhaustedRetries(t *testing.T) {
	t.Parallel()
	p := &maintenanceRequestingProvider{readyTestProvider{status: controller.Stopped()}}
	provider := &v1alpha1.Provider{
		ObjectMeta: metav1.ObjectMeta{Name: "test-provider"},
		Spec:       v1alpha1.ProviderSpec{Lifecycle: &v1alpha1.ProviderLifecycle{Stop: &v1alpha1.ProviderLifecycleStop{}}},
	}
	in := readyTestInstance(func(in *v1alpha1.Instance) {
		in.Spec.Maintenance = &v1alpha1.MaintenanceSpec{Approved: "upgrade-to-0.3"}
		in.Spec.Lifecycle = &v1alpha1.InstanceLifecycleSpec{RunPolicy: v1alpha1.InstanceLifecycleRunPolicyStopped}
	})
	r := newReadyTestReconciler(p, provider, in)
	nn := client.ObjectKeyFromObject(in)
	for range maintenanceBreakerThreshold {
		r.breaker.recordFailure(nn, "upgrade-to-0.3", []string{"upgrade-to-0.3"})
	}

	got, err := reconcileAndGet(t, r)
	require.NoError(t, err)

	ready := meta.FindStatusCondition(got.Status.Conditions, v1alpha1.ConditionReady)
	require.NotNil(t, ready)
	assert.Equal(t, metav1.ConditionTrue, ready.Status)
	assert.Equal(t, v1alpha1.ReasonStopped, ready.Reason)
	requireCondition(t, got, v1alpha1.ConditionStopped, metav1.ConditionTrue, v1alpha1.ReasonRequested)
	assert.Equal(t, []string{"upgrade-to-0.3"}, r.breaker.blockedTokens(nn, "upgrade-to-0.3"),
		"a stopped pass must not re-arm the retries of an exhausted action",
	)
}

func TestReconcile_StopWaitsForRestore(t *testing.T) {
	t.Parallel()

	p := &backupTestProvider{readyTestProvider: readyTestProvider{
		status: controller.Ready().WithDesiredReplicas("engine", 3),
	}}
	provider := &v1alpha1.Provider{
		ObjectMeta: metav1.ObjectMeta{Name: "test-provider"},
		Spec: v1alpha1.ProviderSpec{
			Lifecycle: &v1alpha1.ProviderLifecycle{Stop: &v1alpha1.ProviderLifecycleStop{}},
			Components: map[string]v1alpha1.Component{
				"engine": {},
			},
		},
	}
	in := readyTestInstance(instanceWith(
		withStopped,
		withBackup(true, "s3-prod"),
		func(in *v1alpha1.Instance) {
			in.UID = "orders-uid"
			in.Spec.Components = map[string]v1alpha1.ComponentSpec{"engine": {}}
			in.Status.ObservedGeneration = in.Generation
			desired := int32(3)
			replicas := int32(1)
			in.Status.Components = []v1alpha1.ComponentStatus{{
				Name: "engine", Replicas: &replicas, DesiredReplicas: &desired,
			}}
			in.Status.Backup = &v1alpha1.InstanceBackupStatus{
				Storages: []v1alpha1.InstanceBackupStorageStatus{{
					Name: "s3-prod", Location: "old/location",
				}},
			}
		},
	))
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "rollback", Namespace: "team-a"},
		Spec:       backupv1alpha1.RestoreSpec{InstanceRef: common.ObjectRef{Name: "orders"}},
		Status:     backupv1alpha1.RestoreStatus{State: backupv1alpha1.RestoreStatePending},
	}
	r := newReadyTestReconciler(
		p,
		provider,
		in,
		restore,
		compatibleBackupClass(),
		testBackupStorageClass(),
		testBackupStorage("s3-prod", "s3-keys", metav1.ConditionTrue),
		testSecret("s3-keys"),
	)
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	r.pods.Store(client.Reader(fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		componentPod("orders-rs0-0", "orders", "engine", true, func(pod *corev1.Pod) {
			pod.Namespace = "team-a"
		}),
	).Build()))

	got, err := reconcileAndGet(t, r)
	require.NoError(t, err)
	assert.Zero(t, p.syncs, "the provider must not render the stop while a restore needs the engine")
	assert.Equal(t, 1, p.statuses, "the provider must still report what it observes while the restore runs")
	requireReady(t, got, metav1.ConditionFalse, v1alpha1.ReasonStopping)
	stopped := requireCondition(t, got, v1alpha1.ConditionStopped, metav1.ConditionFalse, v1alpha1.ReasonStopping)
	assert.Equal(t, "Waiting for restore rollback to finish before stopping", stopped.Message)
	require.Len(t, got.Status.Components, 1)
	assert.Equal(t, "engine", got.Status.Components[0].Name)
	require.NotNil(t, got.Status.Components[0].Replicas)
	assert.EqualValues(t, 1, *got.Status.Components[0].Replicas)
	require.NotNil(t, got.Status.Backup)
	require.Len(t, got.Status.Backup.Storages, 1)
	assert.Equal(t, "s3-prod", got.Status.Backup.Storages[0].Name)
	assert.NotEmpty(t, got.Status.Backup.Storages[0].Location)
}

func TestReconcile_WaitKeepsLifecycleTransition(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mutate func(*v1alpha1.Instance)
		reason string
	}{
		{
			name:   "stopping",
			mutate: withStopped,
			reason: v1alpha1.ReasonStopping,
		},
		{
			name: "starting",
			mutate: func(in *v1alpha1.Instance) {
				in.Status.Conditions = []metav1.Condition{{
					Type: v1alpha1.ConditionStopped, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonRequested,
				}}
			},
			reason: v1alpha1.ReasonStarting,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &readyTestProvider{syncErr: controller.WaitFor("operator is working")}
			provider := &v1alpha1.Provider{
				ObjectMeta: metav1.ObjectMeta{Name: "test-provider"},
				Spec: v1alpha1.ProviderSpec{
					Lifecycle: &v1alpha1.ProviderLifecycle{Stop: &v1alpha1.ProviderLifecycleStop{}},
				},
			}
			r := newReadyTestReconciler(p, provider, readyTestInstance(tc.mutate))

			got, err := reconcileAndGet(t, r)
			require.NoError(t, err)
			requireReady(t, got, metav1.ConditionFalse, tc.reason)
			requireCondition(t, got, v1alpha1.ConditionStopped, metav1.ConditionFalse, tc.reason)
		})
	}
}

func TestReconcile_StoppedStatusKeepsConnectionAndZerosTarget(t *testing.T) {
	t.Parallel()

	p := &readyTestProvider{status: controller.Stopped()}
	provider := &v1alpha1.Provider{
		ObjectMeta: metav1.ObjectMeta{Name: "test-provider"},
		Spec: v1alpha1.ProviderSpec{
			Lifecycle:  &v1alpha1.ProviderLifecycle{Stop: &v1alpha1.ProviderLifecycleStop{}},
			Components: map[string]v1alpha1.Component{"engine": {Type: "db"}},
		},
	}
	in := readyTestInstance(func(in *v1alpha1.Instance) {
		withStopped(in)
		in.Spec.Components = map[string]v1alpha1.ComponentSpec{"engine": {}}
		desired := int32(3)
		in.Status.Components = []v1alpha1.ComponentStatus{{Name: "engine", DesiredReplicas: &desired}}
		in.Status.Conditions = []metav1.Condition{{
			Type:   v1alpha1.ConditionConnectionDetailsReady,
			Status: metav1.ConditionTrue,
			Reason: "Available",
		}}
	})
	r := newReadyTestReconciler(p, provider, in)

	got, err := reconcileAndGet(t, r)
	require.NoError(t, err)
	requireCondition(t, got, v1alpha1.ConditionConnectionDetailsReady, metav1.ConditionTrue, "Available")
	require.Len(t, got.Status.Components, 1)
	require.NotNil(t, got.Status.Components[0].DesiredReplicas)
	assert.Zero(t, *got.Status.Components[0].DesiredReplicas)
}

func TestStopChanged(t *testing.T) {
	t.Parallel()

	running := readyTestInstance(nil)
	stopped := readyTestInstance(func(in *v1alpha1.Instance) {
		in.Spec.Lifecycle = &v1alpha1.InstanceLifecycleSpec{RunPolicy: v1alpha1.InstanceLifecycleRunPolicyStopped}
	})
	relabelled := stopped.DeepCopy()
	relabelled.Labels["team"] = "a"
	p := lifecycleChanged()

	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: running, ObjectNew: stopped}), "stop")
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: stopped, ObjectNew: running}), "start")
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: stopped, ObjectNew: relabelled}), "other changes")
}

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
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	"github.com/openeverest/openeverest/api/v2/contract"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func TestStatusHelpers(t *testing.T) {
	t.Parallel()

	details := ConnectionDetails{Type: "mongodb", Host: "db.example", Port: "27017"}
	tests := []struct {
		name string
		got  Status
		want Status
	}{
		{name: "Ready is converged", got: Ready(), want: Status{Converged: true}},
		{
			name: "ReadyWithConnectionDetails is converged, with how to connect",
			got:  ReadyWithConnectionDetails(details),
			want: Status{Converged: true, ConnectionDetails: details},
		},
		{
			name: "Progressing says what it waits for and nothing about availability",
			got:  Progressing("waiting for cluster..."),
			want: Status{Message: "waiting for cluster..."},
		},
		{
			name: "Failed reports a problem that may clear by itself",
			got:  Failed("replica set has no primary"),
			want: Status{
				Message:  "replica set has no primary",
				Problems: []Problem{{Reason: oecorev1.ReasonEngineError, Message: "replica set has no primary"}},
			},
		},
		{
			name: "the With methods add facts",
			got: Progressing("rolling out").
				WithAvailable(Available).
				WithOperation(oecorev1.ConditionUpgrading, "MinorVersionRolling", "1 of 3 pods updated").
				WithProblem("ReplicaLagging", "rs0-2 is 40s behind").
				WithTerminalProblem("TopologyChangeUnsupported", "a replica set cannot become sharded"),
			want: Status{
				Message:   "rolling out",
				Available: Available,
				Operations: []Operation{{
					Type: oecorev1.ConditionUpgrading, Reason: "MinorVersionRolling", Message: "1 of 3 pods updated",
				}},
				Problems: []Problem{
					{Reason: "ReplicaLagging", Message: "rs0-2 is 40s behind"},
					{Reason: "TopologyChangeUnsupported", Message: "a replica set cannot become sharded", Terminal: true},
				},
			},
		},
		{
			name: "WithUnavailable says why clients cannot connect",
			got:  Progressing("electing").WithUnavailable("NoPrimary", "rs0 has no primary"),
			want: Status{
				Message: "electing", Available: Unavailable,
				AvailableReason: "NoPrimary", AvailableMessage: "rs0 has no primary",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.got)
		})
	}
}

// TestStatusWithMethods_DoNotShareEntries derives two statuses from one base
// whose lists have spare capacity. With a plain append on a value receiver,
// the second derivation would overwrite the first one's new entry.
func TestStatusWithMethods_DoNotShareEntries(t *testing.T) {
	t.Parallel()

	base := Progressing("rolling out")
	base.Operations = make([]Operation, 0, 4)
	base.Problems = make([]Problem, 0, 4)
	base.DesiredReplicas = make([]ComponentReplicas, 0, 4)
	base.StorageSizes = make([]ComponentStorageSize, 0, 4)

	a := base.WithOperation(oecorev1.ConditionUpgrading, "RollingOutImage", "a").
		WithProblem("EngineError", "a").
		WithDesiredReplicas("engine", 3).
		WithStorageSize("engine", resource.MustParse("10Gi"))
	b := base.WithOperation(oecorev1.ConditionRestoring, "Restoring", "b").
		WithTerminalProblem("Paused", "b").
		WithDesiredReplicas("engine", 5).
		WithStorageSize("engine", resource.MustParse("25Gi"))

	assert.Equal(t, "a", a.Operations[0].Message)
	assert.Equal(t, "a", a.Problems[0].Message)
	assert.Equal(t, []ComponentReplicas{{Component: "engine", Desired: 3}}, a.DesiredReplicas)
	assert.Equal(t, "b", b.Operations[0].Message)
	assert.Equal(t, []ComponentReplicas{{Component: "engine", Desired: 5}}, b.DesiredReplicas)
	assert.Empty(t, base.Operations)
	assert.Empty(t, base.DesiredReplicas)
	assert.Equal(t, []ComponentStorageSize{{Component: "engine", Size: resource.MustParse("10Gi")}}, a.StorageSizes)
	assert.Equal(t, []ComponentStorageSize{{Component: "engine", Size: resource.MustParse("25Gi")}}, b.StorageSizes)
	assert.Empty(t, base.StorageSizes)
}

func TestWithStorageSize(t *testing.T) {
	t.Parallel()

	s := Ready().
		WithStorageSize("engine", resource.MustParse("10Gi")).
		WithStorageSize("proxy", resource.MustParse("1Gi")).
		WithStorageSize("engine", resource.MustParse("25Gi"))

	assert.Equal(t, []ComponentStorageSize{
		{Component: "proxy", Size: resource.MustParse("1Gi")},
		{Component: "engine", Size: resource.MustParse("25Gi")},
	}, s.StorageSizes,
	)
}

func TestWithDesiredReplicas(t *testing.T) {
	t.Parallel()

	s := Ready().
		WithDesiredReplicas("engine", 3).
		WithDesiredReplicas("proxy", 2).
		WithDesiredReplicas("engine", 6).
		WithDesiredReplicas("hidden", 0)

	assert.Equal(t, []ComponentReplicas{
		{Component: "proxy", Desired: 2},
		{Component: "engine", Desired: 6},
		{Component: "hidden", Desired: 0},
	}, s.DesiredReplicas,
	)
}

func TestRestoring(t *testing.T) {
	t.Parallel()

	status := Restoring("restoring from nightly")

	assert.False(t, status.Converged)
	assert.Equal(t, "restoring from nightly", status.Message)
	want := []Operation{{
		Type: oecorev1.ConditionRestoring, Reason: oecorev1.ConditionRestoring, Message: "restoring from nightly",
	}}
	assert.Equal(t, want, status.Operations, "a restore is a named operation, so it may take as long as it needs")
	assert.Empty(t, status.Problems)
}

// The helpers that named a phase must keep compiling, and must not claim
// anything the phase did not say: they all mean "not converged yet".
func TestDeprecatedStatusHelpers(t *testing.T) {
	t.Parallel()

	for name, helper := range map[string]func(string) Status{
		"Pending":      Pending,
		"Provisioning": Provisioning,
		"Initializing": Initializing,
		"Updating":     Updating,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Progressing("waiting"), helper("waiting"))
		})
	}
}

func TestStopStatusHelpers(t *testing.T) {
	t.Parallel()

	stopping := Stopping("stopping")
	assert.False(t, stopping.Converged)
	assert.Equal(t, "stopping", stopping.Message)

	stopped := Stopped()
	assert.True(t, stopped.Converged)
	assert.True(t, stopped.Stopped)
	assert.Equal(t, Unavailable, stopped.Available)
	assert.Empty(t, stopped.Problems)

	starting := Starting("starting")
	assert.False(t, starting.Converged)
	assert.Equal(t, "starting", starting.Message)
}

func TestWaitErrorHelpers(t *testing.T) {
	t.Parallel()

	wait := WaitForDuration("waiting for the primary", 3*time.Second)
	tests := []struct {
		name         string
		err          error
		wantIsWait   bool
		wantDuration time.Duration
	}{
		{name: "direct wait error", err: wait, wantIsWait: true, wantDuration: 3 * time.Second},
		{name: "wrapped wait error", err: fmt.Errorf("sync: %w", wait), wantIsWait: true, wantDuration: 3 * time.Second},
		{
			name:         "joined wait error",
			err:          errors.Join(errors.New("cleanup failed"), wait),
			wantIsWait:   true,
			wantDuration: 3 * time.Second,
		},
		{name: "other error", err: errors.New("boom"), wantDuration: 10 * time.Second},
		{name: "nil error", err: nil, wantDuration: 10 * time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.wantIsWait, IsWaitError(tc.err))
			assert.Equal(t, tc.wantDuration, GetWaitDuration(tc.err))
		})
	}
}

func TestContext_PodLabels(t *testing.T) {
	t.Parallel()

	in := &oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "ns"}}
	c := NewContext(t.Context(), nil, in, "psmdb")

	assert.Empty(t, c.LabelledComponents())

	want := map[string]string{
		contract.ProviderLabel: "psmdb",
		InstanceLabel:          "db",
		ComponentLabel:         "proxy",
	}
	assert.Equal(t, want, c.PodLabels("proxy"))
	c.PodLabels("engine")
	c.PodLabels("proxy")

	assert.Equal(t, []string{"engine", "proxy"}, c.LabelledComponents())
}

// ObjectMeta labels objects with the runtime's own Instance label, never with
// app.kubernetes.io/instance, which Helm and Argo CD own.
func TestContext_ObjectMeta(t *testing.T) {
	t.Parallel()

	in := &oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "ns"}}
	got := NewContext(t.Context(), nil, in, "psmdb").ObjectMeta("db-cfg")

	assert.Equal(t, "db-cfg", got.Name)
	assert.Equal(t, "ns", got.Namespace)
	want := map[string]string{
		"app.kubernetes.io/managed-by": "openeverest",
		InstanceLabel:                  "db",
		contract.ProviderLabel:         "psmdb",
	}
	assert.Equal(t, want, got.Labels)
	assert.NotContains(t, got.Labels, "app.kubernetes.io/instance")
}

func TestReconcileExternalBackupStatus(t *testing.T) {
	t.Parallel()

	now := metav1.NewTime(time.Now())
	zero := metav1.NewTime(time.Time{})

	tests := []struct {
		name          string
		external      *backupv1.BackupOriginExternal
		expectedState backupv1.BackupState
	}{
		{
			name: "success",
			external: &backupv1.BackupOriginExternal{
				Path:        "backups/a",
				StartedAt:   now,
				CompletedAt: metav1.NewTime(time.Now().Add(time.Minute)),
				SourceMetadata: &backupv1.BackupSourceMetadata{
					EngineVersion: "8.0.12-4",
					BackupType:    "logical",
					Topology:      "replicaSet",
				},
			},
			expectedState: backupv1.BackupStateSucceeded,
		},
		{
			name: "missing startedAt",
			external: &backupv1.BackupOriginExternal{
				Path:        "backups/a",
				StartedAt:   zero,
				CompletedAt: now,
			},
			expectedState: backupv1.BackupStateFailed,
		},
		{
			name: "missing completedAt",
			external: &backupv1.BackupOriginExternal{
				Path:        "backups/a",
				StartedAt:   now,
				CompletedAt: zero,
			},
			expectedState: backupv1.BackupStateFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := runtime.NewScheme()
			require.NoError(t, backupv1.AddToScheme(s))
			require.NoError(t, corev1.AddToScheme(s))

			backup := &backupv1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "imported", Namespace: "ns"},
				Spec: backupv1.BackupSpec{
					Origin: backupv1.BackupOrigin{
						Type:     backupv1.BackupOriginTypeExternal,
						External: tc.external,
					},
					StorageRef: common.ObjectRef{Name: "storage"},
				},
			}

			ReconcileExternalBackupStatus(backup)
			assert.Equal(t, tc.expectedState, backup.Status.State)

			if tc.expectedState == backupv1.BackupStateSucceeded {
				require.NotNil(t, backup.Status.StartedAt)
				require.NotNil(t, backup.Status.CompletedAt)
				assert.Equal(t, tc.external.StartedAt, *backup.Status.StartedAt)
				assert.Equal(t, tc.external.CompletedAt, *backup.Status.CompletedAt)
				assert.Equal(t, tc.external.SourceMetadata, backup.Status.SourceMetadata)
			}
		})
	}
}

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

package plan

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
)

// v1CR returns a Percona custom resource configured by v1's operator: PMM,
// two backup storages, a schedule and point-in-time recovery.
func v1CR(schedules string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"pmm": map[string]any{"enabled": true, "image": "percona/pmm-client:3"},
			"backup": map[string]any{
				"image": "percona/backup",
				"storages": map[string]any{
					"s3-a": map[string]any{"type": "s3"},
					"s3-b": map[string]any{"type": "s3"},
				},
				schedules: []any{map[string]any{"name": "daily", "storageName": "s3-a"}},
				"pitr":    map[string]any{"enabled": true, "storageName": "s3-a"},
			},
		},
	}}
}

// backupOn returns an Instance backed up to storage, with a schedule and
// point-in-time recovery when asked.
func backupOn(storage string, schedule, pitr bool) *corev1alpha1.Instance {
	s := corev1alpha1.InstanceBackupStorage{StorageRef: common.ObjectRef{Name: storage}}
	if schedule {
		s.Schedules = []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Cron: "0 0 * * *", Enabled: true}}
	}
	if pitr {
		s.PITR = &corev1alpha1.InstanceBackupStoragePITR{Enabled: true}
	}
	return &corev1alpha1.Instance{Spec: corev1alpha1.InstanceSpec{Backup: &corev1alpha1.InstanceBackupSpec{
		Enabled: true, Storages: []corev1alpha1.InstanceBackupStorage{s},
	}}}
}

func TestStripPaths(t *testing.T) {
	t.Parallel()
	disabled := backupOn("s3-a", true, true)
	disabled.Spec.Backup.Enabled = false
	// A schedule turned off: PSMDB's provider renders it, as a disabled
	// task; PXC's doesn't.
	scheduleOff := backupOn("s3-a", true, true)
	scheduleOff.Spec.Backup.Storages[0].Schedules[0].Enabled = false

	tests := []struct {
		name   string
		engine inventory.Engine
		inst   *corev1alpha1.Instance
		want   []string
	}{
		{
			name: "pxc without backups", engine: inventory.EnginePXC, inst: &corev1alpha1.Instance{},
			want: []string{"/spec/backup/storages", "/spec/backup/schedule", "/spec/backup/pitr"},
		},
		{
			name: "pxc with backups disabled", engine: inventory.EnginePXC, inst: disabled,
			want: []string{"/spec/backup/storages", "/spec/backup/schedule", "/spec/backup/pitr"},
		},
		{
			name: "pxc with everything", engine: inventory.EnginePXC, inst: backupOn("s3-a", true, true),
			want: []string{"/spec/backup/storages/s3-b"},
		},
		{
			name: "pxc without schedules", engine: inventory.EnginePXC, inst: backupOn("s3-a", false, false),
			want: []string{"/spec/backup/storages/s3-b", "/spec/backup/schedule"},
		},
		{
			name: "psmdb without backups", engine: inventory.EnginePSMDB, inst: &corev1alpha1.Instance{},
			want: []string{"/spec/backup/storages", "/spec/backup/tasks", "/spec/backup/pitr/enabled"},
		},
		{
			name: "psmdb with everything", engine: inventory.EnginePSMDB, inst: backupOn("s3-b", true, true),
			want: []string{"/spec/backup/storages/s3-a"},
		},
		{
			name: "psmdb without point-in-time recovery", engine: inventory.EnginePSMDB, inst: backupOn("s3-a", true, false),
			want: []string{"/spec/backup/storages/s3-b", "/spec/backup/pitr/enabled"},
		},
		{
			name: "pxc with its schedule off", engine: inventory.EnginePXC, inst: scheduleOff,
			want: []string{"/spec/backup/storages/s3-b", "/spec/backup/schedule"},
		},
		{
			name: "psmdb with its schedule off", engine: inventory.EnginePSMDB, inst: scheduleOff,
			want: []string{"/spec/backup/storages/s3-b"},
		},
		{
			name: "postgresql keeps its repositories", engine: inventory.EnginePostgreSQL, inst: &corev1alpha1.Instance{},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			schedules := "schedule"
			if tt.engine == inventory.EnginePSMDB {
				schedules = "tasks"
			}
			got := stripPaths(tt.engine, v1CR(schedules), tt.inst)
			assert.Equal(t, tt.want, got)
			for _, p := range got {
				assert.NotContains(t, p, "/spec/pmm", "adopt turns PMM off itself")
			}
		})
	}
}

func TestStripPathsOnlyWhatIsSet(t *testing.T) {
	t.Parallel()
	cr := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"backup": map[string]any{"image": "percona/backup"},
	}}}
	assert.Empty(t, stripPaths(inventory.EnginePXC, cr, &corev1alpha1.Instance{}))
}

func TestPointer(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "a~1b~0c", escapePointer("a/b~c"))
	assert.Equal(t, []string{"spec", "a/b~c"}, pointerFields("/spec/"+escapePointer("a/b~c")))
}

func TestPITRPlan(t *testing.T) {
	t.Parallel()

	at := func(m, s int) *time.Time {
		t := time.Date(2026, 12, 21, 13, m, s, 0, time.UTC)
		return &t
	}
	backup := func(db, state string, started, completed *time.Time) inventory.DatabaseClusterBackup {
		return inventory.DatabaseClusterBackup{
			Operation: inventory.Operation{Namespace: "ns", Database: db, State: state},
			Started:   started, Completed: completed,
		}
	}
	db := &inventory.Database{Namespace: "ns", Name: "orders"}
	assert.Nil(t, pitrPlan(db, nil), "no PITR, no plan")

	db.Backup.PITR = inventory.PITR{Enabled: true, BackupStorageName: "s3"}
	assert.Equal(t, &planfile.PITRPlan{Storage: "s3"}, pitrPlan(db, nil))

	got := pitrPlan(db, []inventory.DatabaseClusterBackup{
		backup("orders", "Succeeded", at(10, 0), at(11, 0)),
		backup("orders", "Succeeded", at(20, 0), at(22, 35)), // The last: 2m35s.
		backup("orders", "Failed", at(30, 0), at(40, 0)),
		backup("orders", "Succeeded", at(25, 0), nil),
		backup("billing", "Succeeded", at(30, 0), at(50, 0)),
	})
	assert.Equal(t, &planfile.PITRPlan{Storage: "s3", LastBackupSeconds: 155}, got)
}

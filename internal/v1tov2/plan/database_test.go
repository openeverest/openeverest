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

	"github.com/blang/semver/v4"
	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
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
func backupOn(storage string, schedule, pitr bool) *oecorev1.Instance {
	s := oecorev1.InstanceBackupStorage{StorageRef: common.ObjectRef{Name: storage}}
	if schedule {
		s.Schedules = []oecorev1.InstanceBackupSchedule{{Name: "daily", Cron: "0 0 * * *", Enabled: true}}
	}
	if pitr {
		s.PITR = &oecorev1.InstanceBackupStoragePITR{Enabled: true}
	}
	return &oecorev1.Instance{Spec: oecorev1.InstanceSpec{Backup: &oecorev1.InstanceBackupSpec{
		Enabled: true, Storages: []oecorev1.InstanceBackupStorage{s},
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
		inst   *oecorev1.Instance
		want   []string
	}{
		{
			name: "pxc without backups", engine: inventory.EnginePXC, inst: &oecorev1.Instance{},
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
			name: "psmdb without backups", engine: inventory.EnginePSMDB, inst: &oecorev1.Instance{},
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
			name: "postgresql keeps its repositories", engine: inventory.EnginePostgreSQL, inst: &oecorev1.Instance{},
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
	assert.Empty(t, stripPaths(inventory.EnginePXC, cr, &oecorev1.Instance{}))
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

func TestRestarts(t *testing.T) {
	t.Parallel()
	proxies := int32(2)
	pg := &inventory.Database{Engine: inventory.EnginePostgreSQL, Replicas: 3, Proxy: inventory.Proxy{Replicas: &proxies}}
	// No release of the provider fixes provider-percona-postgresql#150
	// and #151 yet.
	for _, provider := range []string{"0.8.0", "0.8.1-main.fdc61c6", ""} {
		assert.Equal(t, planfile.RestartImpact{
			Replicas: 3, Pods: 5,
			Reasons: []string{
				"the provider sets its own labels on the pods",
				"the provider sets the requests from the limits",
				"the pgBackRest image changes",
			},
		}, restarts(pg, provider), provider,
		)
	}
	pxc := &inventory.Database{Engine: inventory.EnginePXC, Replicas: 1}
	assert.Equal(t, planfile.RestartImpact{
		Replicas: 1, Pods: 1, Reasons: []string{"the provider sets its own labels on the pods"}, SingleReplica: true,
	}, restarts(pxc, "0.6.0"),
	)

	// From 0.8.0, the conversion writes mongos's anti-affinity out.
	sharded := &inventory.Database{
		Engine: inventory.EnginePSMDB, Replicas: 3, Proxy: inventory.Proxy{Replicas: &proxies},
		Sharding: &inventory.Sharding{Shards: 2, ConfigServerReplicas: 3},
	}
	for provider, reasons := range map[string][]string{
		"0.7.3": {"the provider sets its own labels on the pods", "the config servers get a mongod.conf ConfigMap", "mongos loses v1's required pod anti-affinity"},
		"0.8.0": {"the provider sets its own labels on the pods", "the config servers get a mongod.conf ConfigMap"},
	} {
		assert.Equal(t, planfile.RestartImpact{Replicas: 3, Pods: 11, Reasons: reasons}, restarts(sharded, provider), provider)
	}
}

func TestRestartReasonAppliesTo(t *testing.T) {
	t.Parallel()
	unfixed := restartReason{Reason: "the image changes"}
	assert.True(t, unfixed.appliesTo("0.8.0"))
	assert.True(t, unfixed.appliesTo("99.0.0"))

	fixed := restartReason{Reason: "the image changes", FixedIn: "0.8.1"}
	for provider, want := range map[string]bool{
		"0.7.3": true,
		"0.8.0": true,
		// A pre-release of the fixed release may predate the fix.
		"0.8.1-rc.1": true,
		"0.8.1":      false,
		"v0.8.1":     false,
		"0.9.0":      false,
		// Not a version: say the pods restart, to be safe.
		"":     true,
		"main": true,
	} {
		assert.Equal(t, want, fixed.appliesTo(provider), provider)
	}
}

// TestRestartReasonsFixedIn checks the table: every FixedIn is a SemVer
// version, and every reason names its provider issue.
func TestRestartReasonsFixedIn(t *testing.T) {
	t.Parallel()
	for engine, reasons := range restartReasons {
		for _, r := range reasons {
			assert.NotEmpty(t, r.Issue, "%s: %s", engine, r.Reason)
			if r.FixedIn != "" {
				_, err := semver.Parse(r.FixedIn)
				assert.NoError(t, err, "%s: %s", engine, r.Reason)
			}
		}
	}
}

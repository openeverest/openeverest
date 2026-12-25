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

package inventory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func TestNewDatabase(t *testing.T) {
	t.Parallel()

	set := func(t *testing.T, u *unstructured.Unstructured, value any, path ...string) {
		t.Helper()
		require.NoError(t, unstructured.SetNestedField(u.Object, value, path...))
	}
	testCases := []struct {
		name    string
		fixture string
		mutate  func(t *testing.T, dc *unstructured.Unstructured)
		check   func(t *testing.T, db *Database)
	}{
		{
			name:    "the deprecated cpu and memory are the limits",
			fixture: "dc-pxc.yaml",
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Equal(t, "600m", db.Resources.Limits.CPU.String())
				assert.Equal(t, "1G", db.Resources.Limits.Memory.String())
				assert.Nil(t, db.Resources.Requests)
				assert.Equal(t, "2Gi", db.Storage.Size.String())
				assert.Empty(t, db.Storage.Class)
			},
		},
		{
			name:    "limits win over the deprecated cpu and memory",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				set(t, dc, map[string]any{"cpu": "1", "memory": "2G"}, "spec", "engine", "resources", "limits")
				set(t, dc, map[string]any{"cpu": "500m", "memory": "1G"}, "spec", "engine", "resources", "requests")
				set(t, dc, "standard", "spec", "engine", "storage", "class")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Equal(t, "1", db.Resources.Limits.CPU.String())
				assert.Equal(t, "2G", db.Resources.Limits.Memory.String())
				require.NotNil(t, db.Resources.Requests)
				assert.Equal(t, "500m", db.Resources.Requests.CPU.String())
				assert.Equal(t, "1G", db.Resources.Requests.Memory.String())
				assert.Equal(t, "standard", db.Storage.Class)
			},
		},
		{
			name:    "quantities written as numbers",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				set(t, dc, int64(2), "spec", "engine", "resources", "cpu")
				set(t, dc, 0.5, "spec", "proxy", "resources", "cpu")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Equal(t, "2", db.Resources.Limits.CPU.String())
				assert.Equal(t, "500m", db.Proxy.Resources.Limits.CPU.String())
			},
		},
		{
			name:    "backups, monitoring and v1 policies",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				schedules := []any{
					map[string]any{"name": "daily", "enabled": true, "schedule": "0 0 * * *", "retentionCopies": int64(7), "backupStorageName": "s3-a"},
					map[string]any{"name": "hourly", "enabled": false, "schedule": "0 * * * *", "backupStorageName": "s3-b"},
				}
				set(t, dc, schedules, "spec", "backup", "schedules")
				set(t, dc, map[string]any{"enabled": true, "backupStorageName": "s3-a", "uploadIntervalSec": int64(300)}, "spec", "backup", "pitr")
				set(t, dc, "pmm", "spec", "monitoring", "monitoringConfigName")
				set(t, dc, "everest-default-mysql", "spec", "podSchedulingPolicyName")
				set(t, dc, "LoadBalancer", "spec", "proxy", "expose", "type")
				set(t, dc, "eks-default", "spec", "proxy", "expose", "loadBalancerConfigName")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				want := Backup{
					Schedules: []BackupSchedule{
						{Name: "daily", Enabled: true, Schedule: "0 0 * * *", RetentionCopies: 7, BackupStorageName: "s3-a"},
						{Name: "hourly", Schedule: "0 * * * *", BackupStorageName: "s3-b"},
					},
					PITR: PITR{Enabled: true, BackupStorageName: "s3-a", UploadIntervalSec: 300},
				}
				assert.Equal(t, want, db.Backup)
				assert.Equal(t, []string{"s3-a", "s3-b"}, db.BackupStorageNames())
				assert.Equal(t, "pmm", db.MonitoringConfigName)
				assert.Equal(t, "everest-default-mysql", db.PodSchedulingPolicyName)
				assert.Equal(t, "LoadBalancer", db.Proxy.ExposeType)
				assert.Equal(t, "eks-default", db.Proxy.LoadBalancerConfigName)
			},
		},
		{
			name:    "no backups",
			fixture: "dc-pxc.yaml",
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Empty(t, db.BackupStorageNames())
				assert.Empty(t, db.MonitoringConfigName)
			},
		},
		{
			name:    "PITR on a storage of its own",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				daily := map[string]any{"name": "daily", "enabled": true, "schedule": "0 0 * * *", "backupStorageName": "s3-a"}
				set(t, dc, []any{daily}, "spec", "backup", "schedules")
				set(t, dc, map[string]any{"enabled": true, "backupStorageName": "s3-pitr"}, "spec", "backup", "pitr")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Equal(t, []string{"s3-a", "s3-pitr"}, db.BackupStorageNames())
			},
		},
		{
			name:    "PITR disabled, with its storage still set",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				daily := map[string]any{"name": "daily", "enabled": true, "schedule": "0 0 * * *", "backupStorageName": "s3-a"}
				set(t, dc, []any{daily}, "spec", "backup", "schedules")
				set(t, dc, map[string]any{"enabled": false, "backupStorageName": "s3-pitr"}, "spec", "backup", "pitr")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Equal(t, PITR{BackupStorageName: "s3-pitr"}, db.Backup.PITR)
				assert.Equal(t, []string{"s3-a"}, db.BackupStorageNames())
			},
		},
		{
			name:    "a sharded PSMDB cluster with split-horizon DNS",
			fixture: "dc-psmdb.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				set(t, dc, map[string]any{"enabled": true, "shards": int64(2), "configServer": map[string]any{"replicas": int64(3)}}, "spec", "sharding")
				set(t, dc, "public", "spec", "engineFeatures", "psmdb", "splitHorizonDnsConfigName")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Equal(t, &Sharding{Shards: 2, ConfigServerReplicas: 3}, db.Sharding)
				assert.Equal(t, "public", db.SplitHorizonDNSConfigName)
				assert.Nil(t, db.Proxy.Replicas)
			},
		},
		{
			name:    "sharding disabled",
			fixture: "dc-psmdb.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				set(t, dc, map[string]any{"enabled": false, "shards": int64(2)}, "spec", "sharding")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Nil(t, db.Sharding)
			},
		},
		{
			name:    "a paused cluster",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				set(t, dc, true, "spec", "paused")
				set(t, dc, "paused", "status", "status")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.True(t, db.Paused)
				assert.Equal(t, "paused", db.Status)
				assert.False(t, db.Ready())
			},
		},
		{
			name:    "a cluster v1 hasn't reconciled yet",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				unstructured.RemoveNestedField(dc.Object, "status")
			},
			check: func(t *testing.T, db *Database) {
				t.Helper()
				assert.Empty(t, db.Status)
				assert.Empty(t, db.CRVersion)
				assert.False(t, db.Ready())
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dc := v1test.Fixture(t, tc.fixture)
			if tc.mutate != nil {
				tc.mutate(t, dc)
			}
			db, err := newDatabase(dc)
			require.NoError(t, err)
			assert.Equal(t, dc.GetName(), db.Name)
			assert.Same(t, dc, db.Object)
			tc.check(t, &db)
		})
	}
}

func TestEngine(t *testing.T) {
	t.Parallel()

	for _, e := range Engines() {
		assert.NotEmpty(t, e.OperatorName(), e)
		gvk, ok := e.PerconaGVK()
		assert.True(t, ok, e)
		assert.NotEmpty(t, gvk.Kind, e)
	}
	assert.Empty(t, Engine("mysql").OperatorName())
	_, ok := Engine("mysql").PerconaGVK()
	assert.False(t, ok)
}

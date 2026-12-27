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

package crds_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// TestBackupScheduleRetention checks the retention a schedule accepts, and
// that an omitted type is stored as Count.
func TestBackupScheduleRetention(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		retention map[string]any
		stored    string
		denied    string
	}{
		{name: "Count", retention: map[string]any{"type": "Count", "count": int64(7)}, stored: "Count"},
		{name: "Time", retention: map[string]any{"type": "Time", "duration": "30d"}, stored: "Time"},
		{name: "no type", retention: map[string]any{"count": int64(7)}, stored: "Count"},
		{name: "Count without a count", retention: map[string]any{"type": "Count"}, denied: "count is required when retention type is Count"},
		{name: "Time without a duration", retention: map[string]any{"type": "Time"}, denied: "duration is required when retention type is Time"},
		{name: "Time with a count", retention: map[string]any{"type": "Time", "duration": "30d", "count": int64(7)}, denied: "count is only allowed when retention type is Count"},
		{name: "lowercase count", retention: map[string]any{"type": "count", "count": int64(7)}, denied: `Unsupported value: "count"`},
		{name: "lowercase time", retention: map[string]any{"type": "time", "duration": "30d"}, denied: `Unsupported value: "time"`},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			set(map[string]any{
				"enabled":  true,
				"classRef": map[string]any{"name": "percona-server-mongodb"},
				"volumeSnapshot": map[string]any{"schedules": []any{map[string]any{
					"name": "daily", "enabled": true, "cron": "0 0 * * *", "retention": tt.retention,
				}}},
			}, "backup")(specOf(t, obj))
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
			if tt.denied != "" {
				return
			}
			schedules, _, err := unstructured.NestedSlice(specOf(t, obj), "backup", "volumeSnapshot", "schedules")
			require.NoError(t, err)
			require.Len(t, schedules, 1)
			schedule, ok := schedules[0].(map[string]any)
			require.True(t, ok)
			got, _, err := unstructured.NestedString(schedule, "retention", "type")
			require.NoError(t, err)
			assert.Equal(t, tt.stored, got)
		})
	}
}

// TestRestoreRecoveryTarget checks the recovery targets a point-in-time
// Restore accepts.
func TestRestoreRecoveryTarget(t *testing.T) {
	t.Parallel()

	const date = "2026-12-01T10:00:00Z"
	tests := []struct {
		name   string
		target string
		date   string
		denied string
	}{
		{name: "Latest", target: "Latest"},
		{name: "Date", target: "Date", date: date},
		{name: "Date without a date", target: "Date", denied: "date must be set if and only if recoveryTarget is Date"},
		{name: "Latest with a date", target: "Latest", date: date, denied: "date must be set if and only if recoveryTarget is Date"},
		{name: "lowercase latest", target: "latest", denied: `Unsupported value: "latest"`},
		{name: "lowercase date", target: "date", date: date, denied: `Unsupported value: "date"`},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pointInTime := map[string]any{
				"source":         map[string]any{"storageRef": map[string]any{"name": "s3"}},
				"recoveryTarget": tt.target,
			}
			if tt.date != "" {
				pointInTime["date"] = tt.date
			}
			obj := restoreObject(namespace)
			set(map[string]any{"type": "PointInTime", "pointInTime": pointInTime}, "dataSource")(specOf(t, obj))
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

// TestConnectionTLSMode checks the TLS modes a published connection
// endpoint accepts.
func TestConnectionTLSMode(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	for name, tt := range map[string]struct {
		mode   any
		denied string
	}{
		"Required":  {mode: "Required"},
		"Optional":  {mode: "Optional"},
		"a bool":    {mode: true, denied: "status.monitoring.sources.connections[0].tls.mode: Invalid value"},
		"lowercase": {mode: "required", denied: `status.monitoring.sources.connections[0].tls.mode: Unsupported value: "required"`},
		"Disabled":  {mode: "Disabled", denied: `Unsupported value: "Disabled"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			require.NoError(t, c.Create(t.Context(), obj))

			patch, err := json.Marshal(map[string]any{"status": map[string]any{"monitoring": map[string]any{"sources": map[string]any{
				"connections": []any{map[string]any{
					"component":   "engine",
					"kind":        "mongodb",
					"podSelector": map[string]any{"app": "db"},
					"port":        27017,
					"tls":         map[string]any{"mode": tt.mode},
				}},
			}}}})
			require.NoError(t, err)
			assertDenied(t, c.Status().Patch(t.Context(), obj, client.RawPatch(types.MergePatchType, patch)), tt.denied)
		})
	}
}

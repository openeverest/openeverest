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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// TestInstanceBackupListsServerSideApply checks how server-side apply merges
// the backup lists two field managers apply, as a GitOps tool and the UI do:
// schedules merge by name, storages are replaced whole.
func TestInstanceBackupListsServerSideApply(t *testing.T) {
	t.Parallel()

	schedule := func(name string) map[string]any {
		return map[string]any{"name": name, "enabled": true, "cron": "0 0 * * *"}
	}
	storage := func(name string, schedules ...any) map[string]any {
		return map[string]any{"storageRef": map[string]any{"name": name}, "schedules": schedules}
	}
	tests := []struct {
		name string
		// first and second are the backup specs the two managers apply.
		first, second map[string]any
		// path and want are the list read back after both applies.
		path []string
		want []any
	}{
		{
			name:   "volume snapshot schedules merge by name",
			first:  map[string]any{"volumeSnapshot": map[string]any{"schedules": []any{schedule("gitops")}}},
			second: map[string]any{"volumeSnapshot": map[string]any{"schedules": []any{schedule("ui")}}},
			path:   []string{"volumeSnapshot", "schedules"},
			want:   []any{schedule("gitops"), schedule("ui")},
		},
		{
			name:   "storages are replaced whole",
			first:  map[string]any{"storages": []any{storage("s3", schedule("gitops"))}},
			second: map[string]any{"storages": []any{storage("gcs", schedule("ui"))}},
			path:   []string{"storages"},
			want:   []any{storage("gcs", schedule("ui"))},
		},
	}

	c, namespace := apiServerClient(t)
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			manifest := func(backup map[string]any) *unstructured.Unstructured {
				backup["enabled"] = true
				backup["classRef"] = map[string]any{"name": "percona-server-mongodb"}
				obj := sizedInstance(namespace)
				obj.SetGenerateName("")
				obj.SetName(fmt.Sprintf("backup-lists-%d", i))
				set(backup, "backup")(specOf(t, obj))
				return obj
			}
			require.NoError(t, c.Apply(t.Context(), client.ApplyConfigurationFromUnstructured(manifest(tt.first)), client.FieldOwner("gitops")))
			require.NoError(t, c.Apply(t.Context(), client.ApplyConfigurationFromUnstructured(manifest(tt.second)), client.FieldOwner("ui"), client.ForceOwnership))

			stored := manifest(map[string]any{})
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
			got, _, err := unstructured.NestedSlice(specOf(t, stored), append([]string{"backup"}, tt.path...)...)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestInstanceBackupScheduleNamesAreKeys checks that the API server refuses a
// schedule name repeated within a list, now that the name is its key.
func TestInstanceBackupScheduleNamesAreKeys(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	obj := sizedInstance(namespace)
	schedule := map[string]any{"name": "daily", "enabled": true, "cron": "0 0 * * *"}
	set(map[string]any{
		"enabled":        true,
		"classRef":       map[string]any{"name": "percona-server-mongodb"},
		"volumeSnapshot": map[string]any{"schedules": []any{schedule, schedule}},
	}, "backup")(specOf(t, obj))
	assertDenied(t, c.Create(t.Context(), obj), `spec.backup.volumeSnapshot.schedules[1]: Duplicate value: {"name":"daily"}`)
}

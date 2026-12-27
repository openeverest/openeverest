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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// presetSpec sets fields whose Instance CRD defaults a preset must not
// apply, so that clients copying the preset into an Instance pin only what
// its author chose.
func presetSpec() map[string]any {
	return map[string]any{
		"providerRef": map[string]any{"name": "percona-server-mongodb"},
		"components": map[string]any{
			"engine": map[string]any{
				"type":    "mongod",
				"storage": map[string]any{"size": "10Gi"},
				"service": map[string]any{"annotations": map[string]any{"team": "a"}},
			},
		},
		"backup": map[string]any{
			"enabled":  true,
			"classRef": map[string]any{"name": "percona-server-mongodb"},
			"volumeSnapshot": map[string]any{"schedules": []any{map[string]any{
				"name": "daily", "enabled": true, "cron": "0 0 * * *", "retention": map[string]any{"count": int64(7)},
			}}},
		},
	}
}

// TestPresetsStoreNoDefaults checks that a preset is stored as written, and
// that an Instance created from it gets the defaults itself.
func TestPresetsStoreNoDefaults(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	for _, kind := range []string{"InstancePreset", "ClusterInstancePreset"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			obj := instanceObject(namespace, presetSpec())
			obj.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind(kind))
			if kind == "ClusterInstancePreset" {
				obj.SetNamespace("")
			}
			require.NoError(t, c.Create(t.Context(), obj))
			assert.Equal(t, presetSpec(), specOf(t, obj))
		})
	}

	t.Run("Instance", func(t *testing.T) {
		t.Parallel()

		obj := instanceObject(namespace, presetSpec())
		require.NoError(t, c.Create(t.Context(), obj))
		spec := specOf(t, obj)
		for path, want := range map[string][]string{
			"Cascade":    {"deletionPolicy"},
			"Persistent": {"components", "engine", "storage", "type"},
			"ClusterIP":  {"components", "engine", "service", "serviceType"},
		} {
			got, _, err := unstructured.NestedString(spec, want...)
			require.NoError(t, err)
			assert.Equal(t, path, got, want)
		}
	})
}

// TestPresetRetentionWithoutType checks that the retention rules, which a
// preset carries without the default of the type, read an omitted type as
// Count.
func TestPresetRetentionWithoutType(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	for name, tt := range map[string]struct {
		retention map[string]any
		denied    string
	}{
		"a count":    {retention: map[string]any{"count": int64(7)}},
		"nothing":    {retention: map[string]any{}, denied: "count is required when retention type is Count"},
		"a duration": {retention: map[string]any{"count": int64(7), "duration": "30d"}, denied: "duration is only allowed when retention type is Time"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			spec := presetSpec()
			set([]any{map[string]any{
				"name": "daily", "enabled": true, "cron": "0 0 * * *", "retention": tt.retention,
			}}, "backup", "volumeSnapshot", "schedules")(spec)
			obj := instanceObject(namespace, spec)
			obj.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind("InstancePreset"))
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

// TestPresetForbiddenFields checks the fields a preset refuses: those that
// only make sense on one Instance, and on a cluster-scoped preset the
// references to namespaced objects it cannot resolve.
func TestPresetForbiddenFields(t *testing.T) {
	t.Parallel()

	const (
		onePreset  = "a preset cannot set "
		clusterOne = "a ClusterInstancePreset cannot set "
	)
	backupRef := map[string]any{"type": "Backup", "backup": map[string]any{"backupRef": map[string]any{"name": "nightly"}}}
	storages := []any{map[string]any{"storageRef": map[string]any{"name": "s3"}}}
	destinations := []any{map[string]any{"name": "pmm", "destinationRef": map[string]any{"name": "pmm"}}}
	tests := []struct {
		name   string
		change func(map[string]any)
		// denied and clusterDenied are the denials of an InstancePreset and
		// a ClusterInstancePreset, "" when the preset is accepted.
		denied, clusterDenied string
	}{
		{name: "dataSource", change: set(backupRef, "dataSource"), denied: onePreset + "dataSource", clusterDenied: onePreset + "dataSource"},
		{name: "lifecycle", change: set(map[string]any{"runPolicy": "Running"}, "lifecycle"), denied: onePreset + "lifecycle", clusterDenied: onePreset + "lifecycle"},
		{name: "maintenance.approved", change: set("token", "maintenance", "approved"), denied: onePreset + "maintenance.approved", clusterDenied: onePreset + "maintenance.approved"},
		{name: "maintenance.autoApproveUpTo", change: set("RollingRestart", "maintenance", "autoApproveUpTo")},
		{name: "userSecretRef", change: set(map[string]any{"name": "users"}, "userSecretRef"), clusterDenied: clusterOne + "userSecretRef"},
		{name: "backup.storages", change: set(storages, "backup", "storages"), clusterDenied: clusterOne + "backup.storages"},
		{name: "monitoring.destinations", change: set(destinations, "monitoring", "destinations"), clusterDenied: clusterOne + "monitoring.destinations"},
		{name: "monitoring.sources", change: set("Always", "monitoring", "sources", "metrics", "policy")},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		for kind, denied := range map[string]string{"InstancePreset": tt.denied, "ClusterInstancePreset": tt.clusterDenied} {
			t.Run(kind+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				spec := presetSpec()
				tt.change(spec)
				obj := instanceObject(namespace, spec)
				obj.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind(kind))
				if kind == "ClusterInstancePreset" {
					obj.SetNamespace("")
				}
				assertDenied(t, c.Create(t.Context(), obj), denied)
			})
		}
	}
}

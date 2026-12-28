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
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
)

// TestMonitoringClassAgent checks the agent image and version a
// ProviderManaged class accepts.
func TestMonitoringClassAgent(t *testing.T) {
	t.Parallel()

	const badVersion = "spec.providerManaged.agentVersion: Invalid value: "
	tests := []struct {
		name           string
		image, version string
		denied         string
	}{
		{name: "a tag", image: "percona/pmm-client:3.8.0", version: "3.8.0"},
		{name: "a digest", image: "registry.example.com:5000/percona/pmm-client@sha256:" + strings.Repeat("a", 64), version: "3.8.0"},
		{name: "a pre-release with build metadata", image: "percona/pmm-client:3.9.0-rc.1", version: "3.9.0-rc.1+build.5"},
		{name: "a v prefix", image: "percona/pmm-client:3.8.0", version: "v3.8.0", denied: badVersion + `"v3.8.0"`},
		{name: "a partial version", image: "percona/pmm-client:3.8", version: "3.8", denied: badVersion + `"3.8"`},
		{name: "a leading zero", image: "percona/pmm-client:3.08.0", version: "3.08.0", denied: badVersion + `"3.08.0"`},
		{name: "a long version", image: "percona/pmm-client:3.8.0", version: "3.8.0-" + strings.Repeat("a", 58), denied: "spec.providerManaged.agentVersion: Too long"},
		{name: "a space in the image", image: "percona/pmm-client 3.8.0", version: "3.8.0", denied: `spec.providerManaged.agentImage: Invalid value: "percona/pmm-client 3.8.0"`},
		{name: "a long image", image: "percona/" + strings.Repeat("a", 505), version: "3.8.0", denied: "spec.providerManaged.agentImage: Too long"},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
				"controllerName": "example.com/monitoring-pmm",
				"providerManaged": map[string]any{
					"integration":  "pmm",
					"agentImage":   tt.image,
					"agentVersion": tt.version,
				},
				"authModes": []any{map[string]any{"name": "Anonymous"}},
			}}}
			obj.SetGroupVersionKind(monitoringv1alpha1.GroupVersion.WithKind("MonitoringClass"))
			obj.SetGenerateName("monitoringclass-")
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

// TestMonitoringClassProviderVerdict checks that a status.providers entry
// carries the verdict every class kind publishes, and how a Compatible
// class runs only when it is Compatible.
func TestMonitoringClassProviderVerdict(t *testing.T) {
	t.Parallel()

	const shape = "mode and disruption are set when, and only when, compatibility is Compatible"
	tests := []struct {
		name   string
		entry  map[string]any
		denied string
	}{
		{name: "compatible", entry: map[string]any{"compatibility": "Compatible", "mode": "ProviderManaged", "disruption": "RollingRestart"}},
		{name: "pending", entry: map[string]any{"compatibility": "Pending", "reason": "ClassNotAccepted", "message": "waiting"}},
		{name: "incompatible", entry: map[string]any{"compatibility": "Incompatible", "reason": "IntegrationUnsupported"}},
		{name: "no compatibility", entry: map[string]any{"mode": "ProviderManaged", "disruption": "None"}, denied: "status.providers[0].compatibility: Required value"},
		{name: "an unknown compatibility", entry: map[string]any{"compatibility": "Maybe"}, denied: `status.providers[0].compatibility: Unsupported value: "Maybe"`},
		{name: "compatible without a mode", entry: map[string]any{"compatibility": "Compatible", "disruption": "None"}, denied: shape},
		{name: "compatible without a disruption", entry: map[string]any{"compatibility": "Compatible", "mode": "ExtensionManaged"}, denied: shape},
		{name: "pending with a mode", entry: map[string]any{"compatibility": "Pending", "mode": "ExtensionManaged", "disruption": "None"}, denied: shape},
		{name: "incompatible with a disruption", entry: map[string]any{"compatibility": "Incompatible", "disruption": "None"}, denied: shape},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
				"controllerName":   "example.com/agent",
				"extensionManaged": map[string]any{"requires": map[string]any{"connection": map[string]any{}}},
				"authModes":        []any{map[string]any{"name": "Anonymous"}},
			}}}
			obj.SetGroupVersionKind(monitoringv1alpha1.GroupVersion.WithKind("MonitoringClass"))
			obj.SetGenerateName("monitoringclass-")
			require.NoError(t, c.Create(t.Context(), obj))

			entry := map[string]any{"name": "example", "classGeneration": int64(1)}
			maps.Copy(entry, tt.entry)
			require.NoError(t, unstructured.SetNestedSlice(obj.Object, []any{entry}, "status", "providers"))
			assertDenied(t, c.Status().Update(t.Context(), obj), tt.denied)
		})
	}
}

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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

func providerSpec() map[string]any {
	return map[string]any{
		"componentTypes": map[string]any{
			"mongod": map[string]any{"versions": []any{
				map[string]any{"version": "8.0.12", "image": "percona/percona-server-mongodb:8.0.12"},
				map[string]any{"version": "7.0.24", "image": "percona/percona-server-mongodb:7.0.24"},
			}},
			"mysqld-exporter": map[string]any{},
		},
		"components": map[string]any{
			"engine":      map[string]any{"type": "mongod"},
			"backupAgent": map[string]any{"type": "mongod"},
		},
		"topologies": map[string]any{
			"replicaSet": map[string]any{"components": map[string]any{"engine": map[string]any{}}},
		},
		"versions": []any{
			map[string]any{"name": "8.0.12", "components": map[string]any{"engine": "8.0.12"}},
			map[string]any{"name": "7.0.24", "components": map[string]any{"engine": "7.0.24"}},
		},
		"secrets": map[string]any{"user": map[string]any{}},
	}
}

// TestProviderListsAndMaps checks that the Provider's version lists are
// keyed and its map keys are names.
func TestProviderListsAndMaps(t *testing.T) {
	t.Parallel()

	const badName = "must be at most 63 characters, start with a lowercase letter"
	tests := []struct {
		name   string
		change func(map[string]any)
		denied string
	}{
		{name: "the providers' shapes", change: func(map[string]any) {}},
		{
			name:   "a repeated bundle",
			change: set([]any{map[string]any{"name": "8.0.12"}, map[string]any{"name": "8.0.12"}}, "versions"),
			denied: `spec.versions[1]: Duplicate value: {"name":"8.0.12"}`,
		},
		{name: "a bundle without a name", change: set([]any{map[string]any{"components": map[string]any{"engine": "8.0.12"}}}, "versions"), denied: "spec.versions[0].name: Required value"},
		{
			name:   "a repeated component version",
			change: set([]any{map[string]any{"version": "8.0.12"}, map[string]any{"version": "8.0.12"}}, "componentTypes", "mongod", "versions"),
			denied: `spec.componentTypes[mongod].versions[1]: Duplicate value: {"version":"8.0.12"}`,
		},
		{
			name:   "a component version without a version",
			change: set([]any{map[string]any{"image": "percona/percona-server-mongodb:8.0.12"}}, "componentTypes", "mongod", "versions"),
			denied: "spec.componentTypes.mongod.versions[0].version: Required value",
		},
		{name: "a component type named with a dot", change: set(map[string]any{}, "componentTypes", "mongo.d"), denied: "spec.componentTypes: Invalid value: component type names " + badName},
		{name: "a component named in capitals", change: set(map[string]any{"type": "mongod"}, "components", "Engine"), denied: "spec.components: Invalid value: component names " + badName},
		{name: "a topology named with an underscore", change: set(map[string]any{}, "topologies", "replica_set"), denied: "spec.topologies: Invalid value: topology names " + badName},
		{name: "a topology component named with a slash", change: set(map[string]any{}, "topologies", "replicaSet", "components", "a/b"), denied: "spec.topologies[replicaSet].components: Invalid value: component names " + badName},
		{name: "a bundle component ending with a hyphen", change: set([]any{map[string]any{"name": "8.0.12", "components": map[string]any{"engine-": "8.0.12"}}}, "versions"), denied: "spec.versions[0].components: Invalid value: component names " + badName},
		{
			name:   "a deprecated and a preview version",
			change: set([]any{map[string]any{"version": "6.0.1", "stage": "Deprecated"}, map[string]any{"version": "8.1.0", "stage": "Preview"}}, "componentTypes", "mongod", "versions"),
		},
		{
			name:   "an unknown version stage",
			change: set([]any{map[string]any{"version": "6.0.1", "stage": "Retired"}}, "componentTypes", "mongod", "versions"),
			denied: `spec.componentTypes.mongod.versions[0].stage: Unsupported value: "Retired"`,
		},
		{name: "a Secret type named with a space", change: set(map[string]any{}, "secrets", "db user"), denied: "spec.secrets: Invalid value: Secret type names " + badName},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec := providerSpec()
			tt.change(spec)
			obj := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
			obj.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind("Provider"))
			obj.SetGenerateName("provider-")
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

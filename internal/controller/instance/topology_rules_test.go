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

package instance

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
)

// TestAPIServer_DefaultTopologyNamesATopology checks the CRD rule that a
// Provider's defaultTopology is one of its topologies.
func TestAPIServer_DefaultTopologyNamesATopology(t *testing.T) {
	t.Parallel()
	c, _ := apiServerClient(t)

	provider := func(defaultTopology string) *corev1alpha1.Provider {
		return &corev1alpha1.Provider{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "p-"},
			Spec: corev1alpha1.ProviderSpec{
				DefaultTopology: defaultTopology,
				Topologies:      map[string]corev1alpha1.Topology{"replicaSet": {}},
			},
		}
	}
	require.NoError(t, c.Create(t.Context(), provider("replicaSet")))
	require.NoError(t, c.Create(t.Context(), provider("")))
	noTopologies := provider("replicaSet")
	noTopologies.Spec.Topologies = nil
	for _, p := range []*corev1alpha1.Provider{provider("sharded"), noTopologies} {
		err := c.Create(t.Context(), p)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "spec.defaultTopology must name one of spec.topologies")
		assert.NotContains(t, err.Error(), "no such key", "the rule must reject, not fail to evaluate")
	}
}

// TestAPIServer_DefaultPresetIsAName checks that the CRD accepts, as a
// topology's defaultPreset, only a name a ClusterInstancePreset can have.
// The preset need not exist.
func TestAPIServer_DefaultPresetIsAName(t *testing.T) {
	t.Parallel()
	c, _ := apiServerClient(t)

	provider := func(defaultPreset string) *corev1alpha1.Provider {
		return &corev1alpha1.Provider{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "p-"},
			Spec: corev1alpha1.ProviderSpec{
				Topologies: map[string]corev1alpha1.Topology{"replicaSet": {DefaultPreset: defaultPreset}},
			},
		}
	}
	for _, name := range []string{"", "psmdb-replicaset-small", "psmdb.small", strings.Repeat("a", 253)} {
		require.NoError(t, c.Create(t.Context(), provider(name)), "defaultPreset %q", name)
	}
	for _, name := range []string{"Small", "small_preset", "-small", "small.", strings.Repeat("a", 254)} {
		err := c.Create(t.Context(), provider(name))
		require.Error(t, err, "defaultPreset %q", name)
		assert.Contains(t, err.Error(), "spec.topologies.replicaSet.defaultPreset", "defaultPreset %q", name)
	}
}

// TestAPIServer_TopologyTypeIsLeftToProviderRuntime checks that the CRD
// lets an Instance's topology type change or be removed: provider-runtime
// refuses a change, and removing the type keeps the topology recorded in
// status.topology, as removing spec.version keeps status.version.
func TestAPIServer_TopologyTypeIsLeftToProviderRuntime(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		created *corev1alpha1.TopologySpec
		updated *corev1alpha1.TopologySpec
	}{
		{name: "change", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}, updated: &corev1alpha1.TopologySpec{Type: "sharded"}},
		{name: "remove", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}},
		{name: "remove the type only", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}, updated: &corev1alpha1.TopologySpec{}},
		{name: "keep", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}, updated: &corev1alpha1.TopologySpec{Type: "replicaSet"}},
		{name: "set the first time", updated: &corev1alpha1.TopologySpec{Type: "replicaSet"}},
		{name: "no type, unrelated update", created: &corev1alpha1.TopologySpec{}, updated: &corev1alpha1.TopologySpec{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, ns := apiServerClient(t)
			in := apiServerInstance(ns, "psmdb")
			in.Spec.Topology = tt.created
			require.NoError(t, c.Create(t.Context(), in))

			in.Spec.Topology = tt.updated
			in.Spec.Components["engine"] = corev1alpha1.ComponentSpec{Replicas: new(int32(5))}
			require.NoError(t, c.Update(t.Context(), in))
		})
	}
}

// TestAPIServer_EmptyTopologyTypeUpdates covers a stored type of "", which
// only an unstructured write can store: the Instance stays updatable, and
// the type can be set to "" on a later write.
func TestAPIServer_EmptyTopologyTypeUpdates(t *testing.T) {
	t.Parallel()
	c, ns := apiServerClient(t)

	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": corev1alpha1.GroupVersion.String(),
		"kind":       "Instance",
		"metadata":   map[string]any{"name": "orders", "namespace": ns},
		"spec": map[string]any{
			"providerRef": map[string]any{"name": "psmdb"},
			"topology":    map[string]any{"type": ""},
		},
	}}
	require.NoError(t, c.Create(t.Context(), obj))

	in := &corev1alpha1.Instance{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), in))
	in.Spec.Topology = &corev1alpha1.TopologySpec{Type: "sharded"}
	in.Spec.Components = map[string]corev1alpha1.ComponentSpec{"engine": {Replicas: new(int32(3))}}
	require.NoError(t, c.Update(t.Context(), in))

	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), obj))
	require.NoError(t, unstructured.SetNestedField(obj.Object, "", "spec", "topology", "type"))
	require.NoError(t, c.Update(t.Context(), obj))
}

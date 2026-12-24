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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
	err := c.Create(t.Context(), provider("sharded"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spec.defaultTopology must name one of spec.topologies")
}

// TestAPIServer_TopologyTypeImmutable checks the CRD rule that an Instance's
// topology type cannot change, or be removed, once set.
func TestAPIServer_TopologyTypeImmutable(t *testing.T) {
	t.Parallel()
	const immutable = "spec.topology.type is immutable once set"

	tests := []struct {
		name    string
		created *corev1alpha1.TopologySpec
		updated *corev1alpha1.TopologySpec
		wantErr bool
	}{
		{name: "change", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}, updated: &corev1alpha1.TopologySpec{Type: "sharded"}, wantErr: true},
		{name: "remove", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}, wantErr: true},
		{name: "keep", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}, updated: &corev1alpha1.TopologySpec{Type: "replicaSet"}},
		{name: "set the first time", updated: &corev1alpha1.TopologySpec{Type: "replicaSet"}},
		{name: "remove the type only", created: &corev1alpha1.TopologySpec{Type: "replicaSet"}, updated: &corev1alpha1.TopologySpec{}, wantErr: true},
		// An Instance stored without a type must stay updatable.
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
			err := c.Update(t.Context(), in)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), immutable)
		})
	}
}

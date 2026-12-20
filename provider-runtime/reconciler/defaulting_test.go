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

package reconciler

import (
	"encoding/json"
	"testing"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
)

// TestInstanceDefaulting compares the spec the API server stores after the
// webhook. The provider requires an engine, and offers an optional proxy.
func TestInstanceDefaulting(t *testing.T) {
	t.Parallel()

	provider := testProviderCR()
	provider.Spec.DefaultTopology = "replicaSet"
	provider.Spec.Topologies = map[string]v1alpha1.Topology{
		"replicaSet": {Components: map[string]v1alpha1.TopologyComponent{
			"engine": {Defaults: &v1alpha1.ComponentDefaults{
				Replicas: new(int32(3)),
				Storage:  &v1alpha1.Storage{Size: resource.MustParse("10Gi")},
			}},
			"proxy": {Optional: true, Defaults: &v1alpha1.ComponentDefaults{Replicas: new(int32(2))}},
		}},
		"standalone": {Components: map[string]v1alpha1.TopologyComponent{"engine": {}}},
	}

	const (
		filled = `{"providerRef":{"name":"test-provider"},"topology":{"type":"replicaSet"},
			"components":{"engine":{"replicas":3,"storage":{"size":"10Gi"}}}}`
		bare = `{"providerRef":{"name":"test-provider"}}`
	)
	tests := []struct {
		name, spec, want string
		update           bool
	}{
		{name: "only a provider", spec: bare, want: filled},
		{name: "an update is left alone", spec: bare, want: bare, update: true},
		{
			name: "another provider's Instance is left alone",
			spec: `{"providerRef":{"name":"other"}}`,
			want: `{"providerRef":{"name":"other"}}`,
		},
		{
			name: "a topology without defaults is left alone",
			spec: `{"providerRef":{"name":"test-provider"},"topology":{"type":"standalone"}}`,
			want: `{"providerRef":{"name":"test-provider"},"topology":{"type":"standalone"}}`,
		},
		{
			name: "set values, zero and unknown ones included, are kept",
			spec: `{"providerRef":{"name":"test-provider"},"new":"x",
				"components":{"engine":{"replicas":0,"new":"x","storage":{"storageClass":"fast"}},"proxy":{}}}`,
			want: `{"providerRef":{"name":"test-provider"},"new":"x","topology":{"type":"replicaSet"},
				"components":{"engine":{"replicas":0,"new":"x","storage":{"storageClass":"fast","size":"10Gi"}},"proxy":{"replicas":2}}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			scheme := newTestScheme()
			webhook := &instanceDefaulting{
				provider: &admissionTestProvider{},
				client:   fake.NewClientBuilder().WithScheme(scheme).WithObjects(provider.DeepCopy()).Build(),
				decoder:  admission.NewDecoder(scheme),
			}
			var old *v1alpha1.Instance
			if tt.update {
				old = admissionInstance(nil)
			}
			req := admissionRequest(t, admissionInstance(nil), old)
			req.Object.Raw = []byte(`{"spec":` + tt.spec + `}`)

			resp := webhook.Handle(t.Context(), req)

			require.True(t, resp.Allowed)
			ops, err := json.Marshal(resp.Patches)
			require.NoError(t, err)
			patch, err := jsonpatch.DecodePatch(ops)
			require.NoError(t, err)
			stored, err := patch.Apply(req.Object.Raw)
			require.NoError(t, err)
			assert.JSONEq(t, `{"spec":`+tt.want+`}`, string(stored))
		})
	}
}

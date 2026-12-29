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

package topologyrule_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/internal/topologyrule"
)

func instance(specType, recorded string) *oecorev1.Instance {
	in := &oecorev1.Instance{}
	if specType != "" {
		in.Spec.Topology = &oecorev1.TopologySpec{Type: specType}
	}
	if recorded != "" {
		in.Status.Topology = &oecorev1.TopologyStatus{Type: recorded}
	}
	return in
}

func TestResolved(t *testing.T) {
	t.Parallel()
	spec := &oecorev1.ProviderSpec{DefaultTopology: "replicaSet"}

	set := instance("sharded", "")
	assert.Same(t, set, topologyrule.Resolved(spec, set), "a set type needs no copy")
	none := instance("", "")
	assert.Same(t, none, topologyrule.Resolved(&oecorev1.ProviderSpec{}, none), "nothing to fill in needs no copy")

	unset := instance("", "sharded")
	unset.Spec.Topology = &oecorev1.TopologySpec{}
	resolved := topologyrule.Resolved(spec, unset)
	assert.Equal(t, "sharded", resolved.GetTopologyType())
	assert.Empty(t, unset.GetTopologyType(), "the Instance passed in is not mutated")
}

func TestCheck(t *testing.T) {
	t.Parallel()
	spec := &oecorev1.ProviderSpec{DefaultTopology: "replicaSet"}

	tests := []struct {
		name string
		in   *oecorev1.Instance
		from string
		want string
	}{
		{name: "nothing to guard", in: instance("sharded", ""), from: ""},
		{name: "the same topology", in: instance("sharded", "sharded"), from: "sharded"},
		{name: "an unset type keeps the recorded topology", in: instance("", "sharded"), from: "sharded"},
		{
			name: "a change",
			in:   instance("replicaSet", "sharded"),
			from: "sharded",
			want: `spec.topology.type: Forbidden: cannot be changed from "sharded" to "replicaSet": ` +
				`the instance's topology is "sharded", and the provider does not support changing the topology of an instance; ` +
				`set it back to "sharded", or leave it unset`,
		},
		{
			name: "a change before the topology is recorded, from a type other than the default",
			in:   instance("replicaSet", ""),
			from: "sharded",
			want: `spec.topology.type: Forbidden: cannot be changed from "sharded" to "replicaSet": ` +
				`the instance's topology is "sharded", and the provider does not support changing the topology of an instance; ` +
				`set it back to "sharded"`,
		},
		{
			name: "a removal that would move to the default",
			in:   instance("", ""),
			from: "sharded",
			want: `spec.topology.type: Forbidden: may not be removed: the instance's topology is "sharded", ` +
				`without a type it would be the provider's default "replicaSet", ` +
				`and the provider does not support changing the topology of an instance; set it back to "sharded"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			errs := topologyrule.Check(spec, tc.in, tc.from)
			if tc.want == "" {
				assert.Empty(t, errs)
				return
			}
			if assert.Len(t, errs, 1) {
				assert.Equal(t, tc.want, errs[0].Error())
			}
		})
	}
}

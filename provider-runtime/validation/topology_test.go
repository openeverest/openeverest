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

package validation

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func withTopology(topology *oecorev1.TopologySpec) func(*oecorev1.Instance) {
	return func(in *oecorev1.Instance) { in.Spec.Topology = topology }
}

// recorded returns in with status.topology.type set to topology, as the
// reconciler records it.
func recorded(in *oecorev1.Instance, topology string) *oecorev1.Instance {
	in.Status.Topology = &oecorev1.TopologyStatus{Type: topology}
	return in
}

// withoutType returns in with no spec.topology.
func withoutType(in *oecorev1.Instance) *oecorev1.Instance {
	in.Spec.Topology = nil
	return in
}

// edited returns in with an edit that leaves the topology alone.
func edited(in *oecorev1.Instance) *oecorev1.Instance {
	in.Spec.Version = "7.0"
	return in
}

func TestRunAdmissionTopology(t *testing.T) {
	t.Parallel()

	const (
		changed = "spec.topology.type: Forbidden: cannot be changed from %q to %q: the instance's topology is %q, " +
			"and the provider does not support changing the topology of an instance; set it back to %q"
		orUnset = ", or leave it unset"
	)
	change := func(from, to string, unset bool) string {
		msg := fmt.Sprintf(changed, from, to, from, from)
		if unset {
			msg += orUnset
		}
		return msg
	}

	tests := []struct {
		name            string
		defaultTopology string
		reconcile       bool
		old             *oecorev1.Instance
		instance        *oecorev1.Instance
		want            []string
	}{
		{
			name:            "a change of the recorded topology is refused",
			defaultTopology: "replicaSet",
			old:             recorded(replicaSet(nil), "replicaSet"),
			instance:        recorded(sharded(nil), "replicaSet"),
			want:            []string{change("replicaSet", "sharded", true)},
		},
		{
			name:            "removing the type keeps the recorded topology",
			defaultTopology: "replicaSet",
			old:             recorded(sharded(nil), "sharded"),
			instance:        recorded(withoutType(sharded(nil)), "sharded"),
		},
		{
			name:            "the recorded topology is read from the stored status",
			defaultTopology: "replicaSet",
			old:             recorded(sharded(nil), "sharded"),
			instance:        withoutType(sharded(nil)),
		},
		{
			name:            "a type that got in while the webhook was down may be set back",
			defaultTopology: "replicaSet",
			old:             recorded(replicaSet(nil), "sharded"),
			instance:        recorded(sharded(nil), "sharded"),
		},
		{
			name:            "an edit that keeps a type that got in is refused",
			defaultTopology: "replicaSet",
			old:             recorded(sharded(nil), "replicaSet"),
			instance:        recorded(edited(sharded(nil)), "replicaSet"),
			want:            []string{change("replicaSet", "sharded", true)},
		},
		{
			name:            "first set to the default",
			defaultTopology: "replicaSet",
			old:             replicaSet(withTopology(nil)),
			instance:        replicaSet(nil),
		},
		{
			name:            "first set to another topology than the default",
			defaultTopology: "replicaSet",
			old:             replicaSet(withTopology(nil)),
			instance:        sharded(nil),
			want:            []string{change("replicaSet", "sharded", true)},
		},
		{
			name:            "a stored empty type counts as unset",
			defaultTopology: "replicaSet",
			old:             replicaSet(withTopology(&oecorev1.TopologySpec{})),
			instance:        sharded(nil),
			want:            []string{change("replicaSet", "sharded", true)},
		},
		{
			name:            "a stored empty type may be set to the default",
			defaultTopology: "replicaSet",
			old:             replicaSet(withTopology(&oecorev1.TopologySpec{})),
			instance:        replicaSet(nil),
		},
		{
			name:            "first set to another topology than the recorded one",
			defaultTopology: "replicaSet",
			old:             recorded(withoutType(sharded(nil)), "sharded"),
			instance:        recorded(replicaSet(nil), "sharded"),
			want:            []string{change("sharded", "replicaSet", true)},
		},
		{
			name:            "first set to the recorded topology",
			defaultTopology: "replicaSet",
			old:             recorded(withoutType(sharded(nil)), "sharded"),
			instance:        recorded(sharded(nil), "sharded"),
		},
		{
			name:            "an update that keeps the type unset",
			defaultTopology: "replicaSet",
			old:             replicaSet(withTopology(nil)),
			instance:        replicaSet(func(in *oecorev1.Instance) { in.Spec.Topology = nil; scaled(in) }),
		},
		{
			name:            "never reconciled: an update that keeps a type other than the default",
			defaultTopology: "replicaSet",
			old:             sharded(nil),
			instance:        edited(sharded(nil)),
		},
		{
			name:            "never reconciled: a change is refused",
			defaultTopology: "replicaSet",
			old:             sharded(nil),
			instance:        replicaSet(nil),
			want:            []string{change("sharded", "replicaSet", false)},
		},
		{
			name:            "never reconciled: removing a type other than the default is refused",
			defaultTopology: "replicaSet",
			old:             sharded(nil),
			instance:        withoutType(sharded(nil)),
			// The catalog checks the topology the Instance would get.
			want: []string{
				"spec.components[engine].storage: Required value",
				"spec.components[configServer]: Forbidden: not a component of the replicaSet topology, which has engine",
				"spec.components[proxy]: Forbidden: not a component of the replicaSet topology, which has engine",
				`spec.topology.type: Forbidden: may not be removed: the instance's topology is "sharded", ` +
					`without a type it would be the provider's default "replicaSet", ` +
					`and the provider does not support changing the topology of an instance; set it back to "sharded"`,
			},
		},
		{
			name:            "never reconciled: removing the default type",
			defaultTopology: "replicaSet",
			old:             replicaSet(nil),
			instance:        replicaSet(withTopology(nil)),
		},
		{
			name:            "create is not affected",
			defaultTopology: "replicaSet",
			instance:        sharded(nil),
		},
		{
			name:     "a provider without a defaultTopology, nothing recorded",
			old:      replicaSet(withTopology(nil)),
			instance: sharded(nil),
		},
		{
			name:     "a provider without a defaultTopology, a recorded topology",
			old:      recorded(replicaSet(withTopology(nil)), "replicaSet"),
			instance: recorded(sharded(nil), "replicaSet"),
			want:     []string{change("replicaSet", "sharded", true)},
		},
		{
			name:            "an undeclared topology is left to the catalog check",
			defaultTopology: "replicaSet",
			old:             recorded(replicaSet(nil), "replicaSet"),
			instance:        recorded(replicaSet(withTopology(&oecorev1.TopologySpec{Type: "standalone"})), "replicaSet"),
			want:            []string{`spec.topology.type: Unsupported value: "standalone": supported values: "replicaSet", "sharded"`},
		},
		{
			name:            "reconcile does not run the check",
			defaultTopology: "replicaSet",
			reconcile:       true,
			old:             recorded(replicaSet(nil), "replicaSet"),
			instance:        recorded(sharded(nil), "replicaSet"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := testProvider(t)
			provider.Spec.DefaultTopology = tc.defaultTopology
			input := controller.ValidationInput{Instance: tc.instance, Old: tc.old, Provider: provider}

			run := RunAdmission
			if tc.reconcile {
				run = Run
			}
			res := run(t.Context(), &recordingValidator{}, input)

			assert.Equal(t, tc.want, errorStrings(res.Errors))
		})
	}
}

// capturingValidator records the input Validate is called with.
type capturingValidator struct {
	got controller.ValidationInput
}

func (v *capturingValidator) Validate(in controller.ValidationInput) controller.ValidationResult {
	v.got = in
	return controller.ValidationResult{}
}

// TestRunResolvesTheTopology checks that the checks and the provider's
// Validate see the topology the Instance runs when its spec sets none, while
// the Instance passed in is left alone.
func TestRunResolvesTheTopology(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		defaultTopology string
		old             *oecorev1.Instance
		instance        *oecorev1.Instance
		want            string
		wantOld         string
	}{
		{
			name:            "a create gets the default",
			defaultTopology: "replicaSet",
			instance:        replicaSet(withTopology(nil)),
			want:            "replicaSet",
		},
		{
			name:            "the recorded topology wins over the default",
			defaultTopology: "replicaSet",
			old:             recorded(withoutType(sharded(nil)), "sharded"),
			instance:        recorded(withoutType(sharded(nil)), "sharded"),
			want:            "sharded",
			wantOld:         "sharded",
		},
		{
			name:            "the spec wins",
			defaultTopology: "replicaSet",
			instance:        sharded(nil),
			want:            "sharded",
		},
		{
			name:     "nothing resolves",
			instance: replicaSet(withTopology(nil)),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := testProvider(t)
			provider.Spec.DefaultTopology = tc.defaultTopology
			stored := tc.instance.DeepCopy()
			v := &capturingValidator{}

			res := RunAdmission(t.Context(), v, controller.ValidationInput{Instance: tc.instance, Old: tc.old, Provider: provider})

			require.Empty(t, res.Errors)
			require.NotNil(t, v.got.Instance, "Validate must be called")
			assert.Equal(t, tc.want, v.got.Instance.GetTopologyType())
			if tc.old != nil {
				assert.Equal(t, tc.wantOld, v.got.Old.GetTopologyType())
			}
			assert.Equal(t, stored, tc.instance, "the Instance passed in must not change")
		})
	}
}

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

// Package topologyrule holds the runtime's rules for the topology of an
// Instance: the type a provider is handed, and the changes to it the runtime
// lets through, at admission and at reconcile alike.
//
// It is internal on purpose: providers are handed an Instance whose type is
// already resolved, and the runtime alone decides which changes pass.
package topologyrule

import (
	"cmp"
	"fmt"

	"k8s.io/apimachinery/pkg/util/validation/field"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// Resolved returns in with spec.topology.type set to the topology in force
// for it, controller.EffectiveTopologyType, when it sets none. It returns in
// itself when there is nothing to fill in, and a copy otherwise: the object
// passed in is never mutated.
func Resolved(spec *oecorev1.ProviderSpec, in *oecorev1.Instance) *oecorev1.Instance {
	topology := controller.EffectiveTopologyType(spec, in)
	if topology == "" || in.GetTopologyType() != "" {
		return in
	}
	out := in.DeepCopy()
	if out.Spec.Topology == nil {
		out.Spec.Topology = &oecorev1.TopologySpec{}
	}
	out.Spec.Topology.Type = topology
	return out
}

// Check refuses a spec that would change the topology of an Instance from
// from, the topology it runs, to the one in now resolves to. in must carry
// the stored status. Without from there is nothing to guard. It is the one
// rule for a topology change: admission runs it for fast feedback, and the
// reconciler runs it again because admission fails open.
//
// The error is on spec.topology.type and names the topology the Instance
// runs and the fix. Leaving the type unset is offered when it keeps from.
func Check(spec *oecorev1.ProviderSpec, in *oecorev1.Instance, from string) field.ErrorList {
	to := controller.EffectiveTopologyType(spec, in)
	if from == "" || to == from {
		return nil
	}
	// No provider supports changing the topology of an Instance yet, so
	// every change is refused. Once a Provider can list the changes it
	// supports, as spec.topologies.<from>.transitions, a change to a
	// topology listed there is let through here.

	path := field.NewPath("spec", "topology", "type")
	fix := fmt.Sprintf("set it back to %q", from)
	if cmp.Or(controller.RecordedTopologyType(in), spec.DefaultTopology) == from {
		fix += ", or leave it unset"
	}
	if in.GetTopologyType() == "" {
		return field.ErrorList{field.Forbidden(path, fmt.Sprintf(
			"may not be removed: the instance's topology is %q, without a type it would be the provider's default %q, "+
				"and the provider does not support changing the topology of an instance; %s",
			from, to, fix,
		))}
	}
	return field.ErrorList{field.Forbidden(path, fmt.Sprintf(
		"cannot be changed from %q to %q: the instance's topology is %q, "+
			"and the provider does not support changing the topology of an instance; %s",
		from, to, from, fix,
	))}
}

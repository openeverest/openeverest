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
	"k8s.io/apimachinery/pkg/util/validation/field"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	"github.com/openeverest/openeverest/provider-runtime/v2/internal/topologyrule"
)

// checkTopology refuses an update that changes the topology an Instance
// runs. That topology is old's status.topology.type, which the reconciler
// records before the provider is first called. Before then it is the one old
// resolves to: its spec.topology.type, else the Provider's defaultTopology.
// Comparing with the status rather than old's spec lets a user set back a
// type that got in while the webhook was down. in must carry old's status,
// which the API server keeps on an update. A type the Provider does not
// declare is left to the catalog check.
func checkTopology(in, old *oecorev1.Instance, spec *oecorev1.ProviderSpec) field.ErrorList {
	if old == nil {
		return nil
	}
	if t := in.GetTopologyType(); t != "" {
		if _, declared := spec.Topologies[t]; !declared {
			return nil
		}
	}
	from := controller.RecordedTopologyType(old)
	if from == "" {
		from = controller.EffectiveTopologyType(spec, old)
	}
	return topologyrule.Check(spec, in, from)
}

// withStoredTopology returns in with old's status.topology when in has none
// of its own. On an update the API server hands admission the new object
// with the stored status already in place; this only makes sure of it.
func withStoredTopology(in, old *oecorev1.Instance) *oecorev1.Instance {
	if old == nil || old.Status.Topology == nil || in.Status.Topology != nil {
		return in
	}
	out := in.DeepCopy()
	out.Status.Topology = old.Status.Topology.DeepCopy()
	return out
}

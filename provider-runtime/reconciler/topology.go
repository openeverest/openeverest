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
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/openeverest/v2/provider-runtime/internal/topologyrule"
	"github.com/openeverest/openeverest/v2/provider-runtime/validation"
)

// topologyRecordRecheck is how often an Instance whose CRD drops
// status.topology tries to record it again, so that the provider is called
// soon after OpenEverest is upgraded.
const topologyRecordRecheck = 5 * time.Minute

// checkTopology reports whether the spec keeps the topology the Instance
// runs, status.topology.type, and records on p the topology the Instance
// resolves to. A spec that changes it is rejected as a whole, like a spec
// Validate rejects: the provider is not called, so the engine keeps running
// what it was given last. Applying the rest of such a spec would break the
// topology's components. Admission refuses the write too, but it fails open,
// so this is the check that holds.
func (r *ProviderReconciler) checkTopology(ctx context.Context, p *pass) (bool, error) {
	in := p.in
	provider := &v1alpha1.Provider{}
	if err := r.Get(ctx, client.ObjectKey{Name: in.Spec.ProviderRef.Name}, provider); err != nil {
		return false, fmt.Errorf("fetching provider for the topology check: %w", err)
	}
	if errs := topologyrule.Check(&provider.Spec, in, controller.RecordedTopologyType(in)); len(errs) > 0 {
		message := validation.Summary(errs)
		log.FromContext(ctx).Info("Topology change refused", "errors", message)
		p.reject(v1alpha1.ReasonValidationFailed, message)
		meta.RemoveStatusCondition(&in.Status.Conditions, v1alpha1.ConditionSpecOutdated)

		return false, nil
	}
	p.topology = controller.EffectiveTopologyType(&provider.Spec, in)

	return true, nil
}

// recordTopology writes the topology the Instance resolves to into
// status.topology before the provider is first called, so the topology is
// pinned however that call ends: a Sync that fails or waits can already have
// provisioned the engine, while status.version is only written once Sync and
// Status succeed. It reports whether the provider may be called in this pass,
// which is only once the topology was recorded earlier: the pass that records
// it ends there, and the next one reads it back.
//
// Only the topology is added to the stored status, so the write changes
// nothing else. An Instance CRD older than the field drops it, and every pass
// would write it again without calling the provider, so the Instance is
// reported stalled instead, and tries again now and then. Nothing is recorded
// when no topology resolves: there is nothing to guard.
func (r *ProviderReconciler) recordTopology(ctx context.Context, p *pass) (bool, error) {
	in := p.in
	if p.topology == "" || controller.RecordedTopologyType(in) != "" {
		return true, nil
	}

	record := in.DeepCopy()
	record.Status = *p.stored.DeepCopy()
	record.Status.Topology = &v1alpha1.TopologyStatus{Type: p.topology}
	if err := r.applyStatus(ctx, record); err != nil {
		return false, fmt.Errorf("recording the topology: %w", err)
	}
	in.ResourceVersion = record.ResourceVersion
	if controller.RecordedTopologyType(record) == "" {
		message := fmt.Sprintf(
			"The topology %q could not be recorded in status.topology: the Instance CRD does not have the field, "+
				"as it is older than this provider's provider-runtime. "+
				"The provider is not called until the topology is recorded; upgrade OpenEverest.",
			p.topology,
		)
		log.FromContext(ctx).Info("The Instance CRD dropped status.topology", "topology", p.topology)
		p.reject(v1alpha1.ReasonTopologyNotRecorded, message)
		p.lookAgainIn(topologyRecordRecheck)

		return false, nil
	}
	in.Status.Topology = record.Status.Topology.DeepCopy()
	p.stored.Topology = record.Status.Topology.DeepCopy()
	log.FromContext(ctx).Info("Recorded the topology", "topology", p.topology)
	p.lookAgainIn(conflictRequeue)

	return false, nil
}

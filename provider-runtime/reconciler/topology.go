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

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	"github.com/openeverest/openeverest/provider-runtime/v2/internal/topologyrule"
	"github.com/openeverest/openeverest/provider-runtime/v2/validation"
)

// recordRecheck is how often an Instance whose CRD drops status.topology
// or status.components[].storage.type tries to record them again, so that
// the provider is called soon after OpenEverest is upgraded.
const recordRecheck = 5 * time.Minute

// checkTopology reports whether the spec keeps the topology the Instance
// runs, status.topology.type, and records on p the topology the Instance
// resolves to. A spec that changes it is rejected as a whole, like a spec
// Validate rejects: the provider is not called, so the engine keeps running
// what it was given last. Applying the rest of such a spec would break the
// topology's components. Admission refuses the write too, but it fails open,
// so this is the check that holds.
func (r *ProviderReconciler) checkTopology(ctx context.Context, p *pass) (bool, error) {
	in := p.in
	provider := &oecorev1.Provider{}
	if err := r.Get(ctx, client.ObjectKey{Name: in.Spec.ProviderRef.Name}, provider); err != nil {
		return false, fmt.Errorf("fetching provider for the topology check: %w", err)
	}
	if errs := topologyrule.Check(&provider.Spec, in, controller.RecordedTopologyType(in)); len(errs) > 0 {
		message := validation.Summary(errs)
		log.FromContext(ctx).Info("Topology change refused", "errors", message)
		p.reject(oecorev1.ReasonValidationFailed, message)
		meta.RemoveStatusCondition(&in.Status.Conditions, oecorev1.ConditionSpecOutdated)

		return false, nil
	}
	p.topology = controller.EffectiveTopologyType(&provider.Spec, in)

	return true, nil
}

// recordShape writes into the status, before the provider is first called,
// the topology the Instance resolves to, status.topology, and the storage
// type of each component with storage, status.components[].storage.type
// with the component's type in status.components[].type. They are pinned
// however that call ends: a Sync that fails or waits can already have
// provisioned the engine, while status.version is only written once Sync
// and Status succeed. It reports whether the provider may be called in this
// pass, which is only once everything is recorded: the pass that records
// ends there, and the next one reads it back. A component given storage, a
// new type or, by a write that changes its type, a new storage type is
// recorded the same way before the provider is handed it.
//
// Only the records are added to the stored status, in one write, so the
// write changes nothing else. An Instance CRD older than the fields drops
// them, and every pass would write them again without calling the provider,
// so the Instance is reported stalled instead, and tries again now and then.
// The write is tried as a dry run first: what such a CRD keeps of a record,
// such as a status.components entry with nothing in it, would be removed
// again by the status write that ends the pass, and each write would start
// another pass. Nothing is recorded where there is nothing to guard: no
// topology resolves, or a storage is Persistent without a size.
func (r *ProviderReconciler) recordShape(ctx context.Context, p *pass) (bool, error) {
	in := p.in
	topology := p.topology != "" && controller.RecordedTopologyType(in) == ""
	storage := storageTypesToRecord(in, p.stored.Components)
	if !topology && len(storage) == 0 {
		return true, nil
	}

	record := in.DeepCopy()
	record.Status = *p.stored.DeepCopy()
	if topology {
		record.Status.Topology = &oecorev1.TopologyStatus{Type: p.topology}
	}
	record.Status.Components = withStorageRecords(record.Status.Components, storage)
	probe := record.DeepCopy()
	if err := r.probeStatus(ctx, probe); err != nil {
		return false, fmt.Errorf("recording the topology and the storage types: %w", err)
	}
	if topology && controller.RecordedTopologyType(probe) == "" {
		message := fmt.Sprintf(
			"The topology %q could not be recorded in status.topology: the Instance CRD does not have the field, "+
				"as it is older than this provider's provider-runtime. "+
				"The provider is not called until the topology is recorded; upgrade OpenEverest.",
			p.topology,
		)
		log.FromContext(ctx).Info("The Instance CRD dropped status.topology", "topology", p.topology)
		p.reject(oecorev1.ReasonTopologyNotRecorded, message)
		p.lookAgainIn(recordRecheck)

		return false, nil
	}
	if missing := unrecorded(probe.Status.Components, storage); len(missing) > 0 {
		log.FromContext(ctx).Info("The Instance CRD dropped status.components[].storage.type", "components", missing)
		p.reject(oecorev1.ReasonStorageTypeNotRecorded, storageNotRecordedMessage(missing))
		p.lookAgainIn(recordRecheck)

		return false, nil
	}
	if err := r.applyStatus(ctx, record); err != nil {
		return false, fmt.Errorf("recording the topology and the storage types: %w", err)
	}
	in.ResourceVersion = record.ResourceVersion
	in.Status.Topology = record.Status.Topology.DeepCopy()
	p.stored.Topology = record.Status.Topology.DeepCopy()
	in.Status.Components = record.Status.DeepCopy().Components
	p.stored.Components = record.Status.DeepCopy().Components
	log.FromContext(ctx).Info("Recorded the topology and the storage types", "topology", controller.RecordedTopologyType(in), "storage", storageLog(storage))
	p.lookAgainIn(conflictRequeue)

	return false, nil
}

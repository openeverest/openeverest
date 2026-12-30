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

// Package rollback undoes switch: it removes what the migration installed of
// v2 and restores the v1 control plane, from the ledger switch wrote ahead
// of every change and from the export of v1 prepare made. It is available
// from any step of switch, and until adopt creates the first Instance:
// before that, the Percona custom resources, their data and the v1 objects
// are untouched; only the control plane changed.
//
// Every step is driven by the ledger and by what is in the cluster, so a
// step with nothing to undo changes nothing, and an interrupted rollback
// resumes where it stopped.
package rollback

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/release"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// IDs of the steps of rollback, in order.
const (
	StepDeleteV2Objects      = "delete-v2-objects"
	StepUninstallProviders   = "uninstall-providers"
	StepUninstallCore        = "uninstall-core"
	StepDeleteV2Leftovers    = "delete-v2-leftovers"
	StepRestorePlatform      = "restore-platform"
	StepRemovePins           = "remove-pins"
	StepRestoreOwnership     = "restore-ownership"
	StepRestoreHelmOwnership = "restore-helm-ownership"
	StepReinstallV1          = "reinstall-v1"
	StepApproveInstallPlans  = "approve-installplans"
	StepVerify               = "verify"
)

// Defaults of the Options.
const (
	DefaultReadyTimeout   = 15 * time.Minute
	DefaultInstallTimeout = helmx.DefaultTimeout
	// v2ObjectsTimeout bounds the wait for v2's controller to release the
	// objects the migration created.
	v2ObjectsTimeout = 5 * time.Minute
	// operatorPodsTimeout bounds the wait for the pods of a v2 operator
	// to go once its Deployment is.
	operatorPodsTimeout = 2 * time.Minute
	// csvTimeout bounds the wait for OLM to install each DB namespace's
	// operators again.
	csvTimeout = 10 * time.Minute
	// namespaceTimeout bounds the wait for a namespace being deleted.
	namespaceTimeout = 5 * time.Minute
	// poll is the interval of the waits.
	poll = 2 * time.Second
)

// Options configure the steps.
type Options struct {
	// SystemNamespace is the namespace OpenEverest is installed in.
	SystemNamespace string
	// Export is the export of v1 that prepare made.
	Export *Export
	// SwitchStarted is when switch first started (see SwitchStarted): a
	// Helm release that switch was installing when it was interrupted,
	// before recording it, was created after it.
	SwitchStarted time.Time
	// OLMNamespaces is how many namespaces OLM reinstalls v1's operators
	// in: the wait for them is sized by it.
	OLMNamespaces int
	// ReadyTimeout bounds the wait for the databases to be ready under v1
	// again; DefaultReadyTimeout when 0.
	ReadyTimeout time.Duration
	// InstallTimeout bounds each Helm uninstall; DefaultInstallTimeout
	// when 0.
	InstallTimeout time.Duration
	// OLMSettle is how long an InstallPlan must stay as it is before
	// approve-installplans approves it; DefaultOLMSettle when 0.
	OLMSettle time.Duration
	// CRDFreezeTimeout bounds how long the deletion of v2's CRDs tries to
	// prove each one's freeze; DefaultCRDFreezeTimeout when 0.
	CRDFreezeTimeout time.Duration
	// Helm returns the Helm client of the steps; helmx.New over the
	// steps' REST configuration when nil.
	Helm func(sc *steps.Context) (HelmClient, error)
}

func (o Options) readyTimeout() time.Duration {
	if o.ReadyTimeout == 0 {
		return DefaultReadyTimeout
	}
	return o.ReadyTimeout
}

func (o Options) installTimeout() time.Duration {
	if o.InstallTimeout == 0 {
		return DefaultInstallTimeout
	}
	return o.InstallTimeout
}

func (o Options) olmSettle() time.Duration {
	if o.OLMSettle == 0 {
		return DefaultOLMSettle
	}
	return o.OLMSettle
}

func (o Options) crdFreezeTimeout() time.Duration {
	if o.CRDFreezeTimeout == 0 {
		return DefaultCRDFreezeTimeout
	}
	return o.CRDFreezeTimeout
}

// HelmClient is what rollback does with Helm; *helmx.Client implements it.
type HelmClient interface {
	Install(ctx context.Context, src helmx.ChartSource, o helmx.InstallOpts) (*helmx.Result, error)
	Upgrade(ctx context.Context, src helmx.ChartSource, o helmx.InstallOpts) (*helmx.Result, error)
	Uninstall(ctx context.Context, namespace, name string, o helmx.UninstallOpts) error
	Recover(ctx context.Context, namespace, name string, recorded []types.UID) (string, error)
	Get(namespace, name string) (*release.Release, error)
}

func (o Options) helm(sc *steps.Context) (HelmClient, error) { //nolint:ireturn // tests replace it.
	if o.Helm != nil {
		return o.Helm(sc)
	}
	var log func(string, ...any)
	if l := sc.Out.Log(); l != nil {
		log = l.Printf
	}
	return helmx.New(sc.REST, log)
}

// Impacts of the steps' failures on the databases.
const (
	impactNoOperator = "The databases keep running, without an operator."
	impactOperators  = "The databases keep running; their operators start again once OLM installs them."
)

// Steps returns the steps of rollback.
func Steps(o Options) []steps.Step {
	r := &rollback{o: o}
	return append(r.removeV2(), r.restoreV1()...)
}

// removeV2 returns the steps that remove what the migration installed of
// v2.
func (r *rollback) removeV2() []steps.Step {
	return []steps.Step{
		{
			ID: StepDeleteV2Objects, Title: "Delete the v2 objects the migration created",
			Timeout: 2*v2ObjectsTimeout + time.Minute, Impact: impactNoOperator, Run: r.deleteV2Objects,
		},
		{
			// pxc, psmdb, postgresql and pmm, as switch installs them.
			ID: StepUninstallProviders, Title: "Uninstall the v2 providers",
			Timeout: 4 * r.o.installTimeout(), Impact: impactNoOperator, Run: r.uninstallProviders,
		},
		{
			ID: StepUninstallCore, Title: "Uninstall OpenEverest v2",
			Timeout: r.o.installTimeout() + time.Minute, Impact: impactNoOperator, Run: r.uninstallCore,
		},
		{
			// On every run: it must precede the steps that write to the
			// databases' custom resources, which a webhook left behind
			// rejects.
			ID: StepDeleteV2Leftovers, Title: "Delete what v2 left behind: its operators' webhooks, its CRDs",
			Timeout: 2*operatorPodsTimeout + time.Minute, AlwaysRun: true, Impact: impactNoOperator, Run: r.deleteV2Leftovers,
		},
	}
}

// restoreV1 returns the steps that restore v1.
func (r *rollback) restoreV1() []steps.Step {
	return []steps.Step{
		{ID: StepRestorePlatform, Title: "Give the accounts, settings and RBAC back to v1", Impact: impactNoOperator, Run: r.restorePlatform},
		{ID: StepRemovePins, Title: "Remove the init image pins", Impact: impactNoOperator, Run: r.removePins},
		{ID: StepRestoreOwnership, Title: "Restore the owner references and finalizers of v1", Impact: impactNoOperator, Run: r.restoreOwnership},
		{ID: StepRestoreHelmOwnership, Title: "Give the namespaces back to the v1 Helm releases", Impact: impactNoOperator, Run: r.restoreHelmOwnership},
		{
			ID: StepReinstallV1, Title: "Reinstall the v1 Helm releases",
			Timeout: 2 * r.o.installTimeout(), Impact: impactOperators, Run: r.reinstallV1,
		},
		{
			ID: StepApproveInstallPlans, Title: "Have OLM install v1's operators, at the versions v1 ran",
			Timeout: olmTimeout(r.o.OLMNamespaces) + time.Minute, Impact: impactOperators, Run: r.approveInstallPlans,
		},
		{ID: StepVerify, Title: "Check that v1 and every database are back", Timeout: r.o.readyTimeout() + 2*time.Minute, Run: r.verify},
	}
}

type rollback struct {
	o Options
}

// ledger returns the ledger. The steps undo only what it records, so with
// nothing recorded, every step is a no-op.
func ledger(ctx context.Context, sc *steps.Context) (*state.Ledger, error) {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the ledger: %w", err)
	}
	return l, nil
}

// instanceGroup is the API group of v2's Instance.
const instanceGroup = "core.openeverest.io"

// CheckNotAdopted returns an error that wraps report.ErrPrecondition when
// an Instance controls one of the Percona custom resources of the ledger:
// its database was adopted, and rolling it back to v1 means releasing it
// from its Instance first, which rollback doesn't do.
func CheckNotAdopted(ctx context.Context, c client.Reader, l *state.Ledger) error {
	var adopted []string
	for _, cr := range l.PerconaCRs {
		u, err := kube.Get(ctx, c, cr.GroupVersionKind(), cr.Namespace, cr.Name)
		if err != nil {
			if ignoreGone(err) == nil {
				continue
			}
			return fmt.Errorf("read %s: %w", cr, err)
		}
		if owner := controllingInstance(u); owner != "" {
			adopted = append(adopted, fmt.Sprintf("%s (Instance %s)", cr.Key(), owner))
		}
	}
	if len(adopted) > 0 {
		return fmt.Errorf("%w: rollback to v1 is not available: an Instance controls the database of %s", report.ErrPrecondition, strings.Join(adopted, ", "))
	}
	return nil
}

func controllingInstance(u *unstructured.Unstructured) string {
	for _, ref := range u.GetOwnerReferences() {
		group, _, _ := strings.Cut(ref.APIVersion, "/")
		if ref.Kind == "Instance" && group == instanceGroup && ref.Controller != nil && *ref.Controller {
			return ref.Name
		}
	}
	return ""
}

// Archive records in p that the rollback finished: v1 is back, and the
// migration starts over with prepare, since the objects v1 recreated aren't
// those the ledger recorded. It drops the progress of the phases since
// prepare, keeping it in the history, and the ledger, which the next
// prepare records anew: its pod snapshot is written once per migration.
func Archive(p *state.Progress, now time.Time, host string) {
	at := *state.Now(now)
	for _, scope := range slices.Sorted(maps.Keys(p.Phases)) {
		ph := p.Phases[scope]
		if scope != state.PhasePrepare && scope != state.PhaseSwitch && scope != state.PhaseRollback &&
			!strings.HasPrefix(scope, state.PhaseAdopt+"/") && scope != state.PhaseAdopt {
			continue
		}
		p.Record(state.Event{At: at, Host: host, Phase: scope, Result: "archived by rollback (" + string(ph.State) + ")"})
		delete(p.Phases, scope)
	}
	for i := range p.Databases {
		d := &p.Databases[i]
		d.State, d.Step, d.Error, d.InstanceUID, d.ReplacedPods = state.DBv1, "", "", "", nil
	}
	p.Ledger, p.Export = state.BlobRef{}, state.BlobRef{}
	p.State = state.StateRolledBack
	p.Record(state.Event{At: at, Host: host, Phase: state.PhaseRollback, Result: "rolled back to v1"})
}

// LeftInPlace says what rollback leaves of v2 and of the migration, and
// why.
const LeftInPlace = "Left in place: the Percona CRDs, which deleting would delete every database: OLM put them back at v1's versions as it installed v1's operators again; " +
	"the leader-election Leases of v2's operators that still run, which expire; " +
	"and the work directory's copy of the export, which holds v1's credentials: delete it when you no longer need it. " +
	"v2's CRDs, and the cluster's copy of the export and the ledger, are deleted: prepare exports v1 again"

// Kinds of the core API group.
const (
	kindSecret    = "Secret"
	kindConfigMap = "ConfigMap"
	kindNamespace = "Namespace"
	kindService   = "Service"
)

// schemaV1 returns the kind of the core API group named kind.
func schemaV1(kind string) schema.GroupVersionKind {
	return schema.GroupVersionKind{Version: "v1", Kind: kind}
}

// schemaFromRef returns the kind an owner reference names.
func schemaFromRef(ref metav1.OwnerReference) schema.GroupVersionKind {
	return schema.FromAPIVersionAndKind(ref.APIVersion, ref.Kind)
}

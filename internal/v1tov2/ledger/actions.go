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

package ledger

import (
	"cmp"
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// The steps of switch, in order. switchover consumes them as its step
// IDs: the progress record, status, the fault injection and the action
// list name the steps by them.
const (
	StepSnapshot         = "snapshot"
	StepFreezeV1         = "freeze-v1"
	StepOwnerAudit       = "owner-audit"
	StepDetach           = "detach"
	StepPinInitImages    = "pin-init-images"
	StepRemoveOLM        = "remove-olm"
	StepApplyCRDs        = "apply-crds"
	StepRemoveV1Release  = "remove-v1-release"
	StepCreatePlatform   = "create-platform"
	StepCheckOverlap     = "check-overlap"
	StepInstallCore      = "install-core"
	StepInstallProviders = "install-providers"
	StepCreateStorages   = "create-storages"
	StepVerify           = "verify"
)

// The steps of finalize that change something, in order.
const (
	StepStripFinalizers   = "strip-finalizers"
	StepDeleteV1Objects   = "delete-v1-objects"
	StepDeleteV1Leftovers = "delete-v1-leftovers"
	StepDeleteV1CRDs      = "delete-v1-crds"
	StepRemoveOLMCRDs     = "remove-olm-crds"
	StepRemoveV1Platform  = "remove-v1-platform"
	// StepRemoveV1Credentials runs after finalize's verify: it deletes
	// v1's credentials Secrets only once the databases are checked.
	StepRemoveV1Credentials = "remove-v1-credentials" //nolint:gosec // a step's ID, no credential.
	StepCleanup             = "cleanup"
)

// OLMManagedLabel marks the cluster-wide RBAC objects OLM creates, such as
// the ClusterRoles it aggregates for the CRDs of the operators it
// installs. --remove-olm-crds deletes them with OLM's CRDs.
const OLMManagedLabel = "olm.managed"

// SwitchSteps returns the steps of switch, in order. switchover consumes
// it.
func SwitchSteps() []string {
	return []string{
		StepSnapshot, StepFreezeV1, StepOwnerAudit, StepDetach, StepPinInitImages, StepRemoveOLM, StepApplyCRDs,
		StepRemoveV1Release, StepCreatePlatform, StepCheckOverlap, StepInstallCore, StepInstallProviders,
		StepCreateStorages, StepVerify,
	}
}

// FinalizeSteps returns the steps of finalize that change something, in
// order.
func FinalizeSteps() []string {
	return []string{
		StepStripFinalizers, StepDeleteV1Objects, StepDeleteV1Leftovers, StepDeleteV1CRDs, StepRemoveOLMCRDs, StepRemoveV1Platform,
		StepRemoveV1Credentials, StepCleanup,
	}
}

// pmmExtension is the extension of monitoring-pmm, installed after the
// providers.
const pmmExtension = "pmm"

// InstallOrder returns the extensions of a lockfile in the order switch
// installs them: the providers of PXC, PSMDB and PostgreSQL, then the
// others, such as monitoring. switchover consumes it.
func InstallOrder(extensions []planfile.ChartLock) []planfile.ChartLock {
	out := slices.Clone(extensions)
	rank := func(c planfile.ChartLock) int {
		if i := slices.Index(inventory.Engines(), inventory.Engine(c.Extension)); i >= 0 {
			return i
		}
		return len(inventory.Engines())
	}
	slices.SortStableFunc(out, func(a, b planfile.ChartLock) int { return rank(a) - rank(b) })
	return out
}

// InitImageField returns the JSON pointer of the field of engine e's
// Percona custom resource that switch pins the init image with, "" for an
// engine whose init image isn't pinned.
func InitImageField(e inventory.Engine) string {
	switch e {
	case inventory.EnginePXC:
		return "/spec/initContainer/image"
	case inventory.EnginePSMDB:
		return "/spec/initImage"
	case inventory.EnginePostgreSQL:
		return ""
	default:
		return ""
	}
}

// ActionsInput is what Actions lists the actions of switch and finalize
// from. switchover consumes it, with the ledger, plan and lockfile prepare
// left.
type ActionsInput struct {
	// Ledger is the record of the v1 objects the migration acts on.
	// Required.
	Ledger *state.Ledger
	// Survey is what plan and prepare read of the cluster besides the
	// ledger: the objects with v1 owner references or finalizers, the
	// storages finalize unprotects and v1's CRDs. Without it, as at
	// switch, the actions on those objects are listed by the rule that
	// picks them.
	Survey *Survey
	// Plan is the plan: Secret changes, init-image pins and what switch
	// creates. Optional.
	Plan *planfile.Plan
	// Core and Extensions are the charts switch installs, Core nil for
	// none; the extensions in any order.
	Core       *planfile.ChartLock
	Extensions []planfile.ChartLock
	// SystemNamespace is the namespace v1 runs in, and v2 is installed in.
	SystemNamespace string
	// ProvidersNamespace is the namespace of the providers'
	// releases, SystemNamespace when "".
	ProvidersNamespace string
	// DBNamespaces are the DB namespaces, which switch keeps.
	DBNamespaces []string
	// ServerTLSSecret is the Secret v1's server serves HTTPS with, "" for
	// none.
	ServerTLSSecret string
}

// Actions returns, in order, what switch and finalize do to each object:
// the reviewable stand-in for a dry run of those phases. An object is
// listed at each step that acts on it, once. switchover consumes it: its
// steps act on the same objects, by the same rules.
func Actions(in ActionsInput) []planfile.Action {
	a := &actions{in: in, l: in.Ledger, seen: make(map[string]bool)}
	if a.l == nil && in.Survey != nil {
		a.l = in.Survey.Ledger
	}
	if a.l == nil {
		a.l = &state.Ledger{}
	}
	a.uids = knownUIDs(a.l, in.Survey)
	if a.in.Plan == nil {
		a.in.Plan = &planfile.Plan{}
	}
	a.freeze()
	a.owners()
	a.detach()
	a.pins()
	a.removeOLM()
	a.applyCRDs()
	handedOver := a.removeRelease()
	for _, p := range handedOver {
		a.sw(StepCreatePlatform, planfile.VerbPatch, p.obj, p.why)
	}
	a.createPlatform()
	a.installs()
	a.storages()
	a.finalize()
	return a.list
}

func (a *actions) sw(step string, verb planfile.Verb, obj kube.ObjRef, why string) {
	a.add(state.PhaseSwitch, step, verb, obj, why)
}

// freeze lists the actions of the step that stops v1.
func (a *actions) freeze() {
	for _, w := range a.l.Webhooks {
		a.sw(StepFreezeV1, planfile.VerbDelete, w, "a webhook of v1, which would refuse changes to v1 objects once v1's operator is down")
	}
	for _, w := range a.l.Workloads {
		a.sw(StepFreezeV1, planfile.VerbScale, w.ObjRef, fmt.Sprintf("v1's %s, from %d replicas to 0", w.Name, w.Replicas))
	}
}

// owners lists the actions of owner-audit: the backup credentials Secrets
// it hands over, and the owner references to v1 objects it strips.
func (a *actions) owners() {
	for _, c := range a.in.Plan.Secrets.Changes {
		a.sw(StepOwnerAudit, planfile.VerbPatch, kube.ObjRef{APIVersion: "v1", Kind: kindSecret, Namespace: c.Namespace, Name: c.Name},
			"backup credentials: v1's owner references removed, v2's labels added",
		)
	}
	if a.in.Survey == nil {
		a.sw(StepOwnerAudit, planfile.VerbStrip, kube.ObjRef{Kind: "*", Namespace: "DB and system namespaces"},
			"every owner reference to a v1 object, which would delete the object with it; recorded first",
		)
		return
	}
	for _, r := range a.in.Survey.Owned {
		a.sw(StepOwnerAudit, planfile.VerbStrip, r.Object, "owner references to v1 objects, which would delete it with them: "+owners(r))
	}
}

// detach lists the finalizers detach strips.
func (a *actions) detach() {
	if a.in.Survey != nil {
		for _, f := range a.in.Survey.Finalized {
			a.sw(StepDetach, planfile.VerbStrip, f.Object, fmt.Sprintf("finalizers %v, which would run v1's or the operator's cleanup", f.Finalizers))
		}
		return
	}
	for _, o := range a.l.V1Objects {
		a.sw(StepDetach, planfile.VerbStrip, o, "v1's finalizers but "+InUseProtectionFinalizer+", which would run v1's cleanup; recorded first")
	}
	for _, e := range inventory.Engines() {
		backup := PerconaOperationKinds(e)[0]
		a.sw(StepDetach, planfile.VerbStrip, kube.ObjRef{APIVersion: backup.GroupVersion().String(), Kind: backup.Kind, Namespace: "DB namespaces", Name: "*"},
			"the finalizer that deletes the backup's data with it; recorded first",
		)
	}
}

// pins lists the init images switch pins.
func (a *actions) pins() {
	for _, db := range a.in.Plan.Databases {
		if db.InitImagePin == nil {
			continue
		}
		for _, cr := range a.l.PerconaCRs {
			if cr.Namespace == db.Namespace && cr.Name == db.Name && cr.Engine == db.Engine {
				a.sw(StepPinInitImages, planfile.VerbPatch, cr.ObjRef, fmt.Sprintf(
					"pin %s to %s, the init image the cluster runs, so that no pod rolls at switch", db.InitImagePin.Field, db.InitImagePin.Image,
				))
			}
		}
	}
}

// removeOLM lists the actions on the OLM objects of the DB namespaces.
func (a *actions) removeOLM() {
	for _, rec := range a.l.OLM {
		for _, sub := range rec.Subscriptions {
			a.sw(StepRemoveOLM, planfile.VerbDelete, sub.ObjRef, "the OLM Subscription of a v1 operator, installed CSV "+sub.InstalledCSV)
		}
		for _, list := range []struct {
			refs []kube.ObjRef
			why  string
		}{
			{rec.CSVs, "an operator OLM installed for v1"},
			{rec.InstallPlans, "an OLM InstallPlan of a v1 operator"},
			{rec.OperatorGroups, "the OLM OperatorGroup of a DB namespace"},
			{rec.Deployments, "the Deployment of a v1 operator, if OLM leaves it"},
		} {
			for _, ref := range list.refs {
				a.sw(StepRemoveOLM, planfile.VerbDelete, ref, list.why)
			}
		}
	}
}

// applyCRDs lists the operator CRDs of each provider chart that switch
// applies before the providers are installed.
func (a *actions) applyCRDs() {
	for _, c := range InstallOrder(a.in.Extensions) {
		if c.Extension == pmmExtension {
			continue
		}
		a.sw(StepApplyCRDs, planfile.VerbInstall, kube.ObjRef{APIVersion: "apiextensions.k8s.io/v1", Kind: kindCRD, Name: c.Release + " " + c.Version},
			"server-side apply of the operator CRDs the chart "+c.Chart+" bundles",
		)
	}
}

// deferred is an object of a v1 release a later step acts on.
type deferred struct {
	obj kube.ObjRef
	why string
}

// removeRelease lists the actions on the objects of the v1 releases, and
// returns the server's TLS Secret, which create-platform hands over to v2
// in place. CRDs are kept, and v1's objects are left to finalize, v1's
// platform objects among them, which v2 has under names of its own.
func (a *actions) removeRelease() []deferred {
	kept := a.keptNamespaces()
	platform := a.platformObjects()
	handover := "handed over to v2 in place, without Helm's ownership metadata, before v2 is installed"
	var later []deferred
	for _, r := range a.l.V1Releases {
		release := fmt.Sprintf("the v1 release %s/%s", r.Namespace, r.Name)
		for _, obj := range r.Objects {
			gv, _ := schema.ParseGroupVersion(obj.APIVersion)
			switch key := obj.Kind + "/" + obj.Namespace + "/" + obj.Name; {
			case obj.Kind == kindCRD:
				a.sw(StepRemoveV1Release, planfile.VerbKeep, obj, "a CRD of "+release+", kept: deleting it would delete its objects")
			case IsV1Group(gv.Group):
				// finalize deletes it, orphaning what it owns.
			case obj.Kind == kindNamespace && kept[obj.Name]:
				a.sw(StepRemoveV1Release, planfile.VerbPatch, obj, "rendered by "+release+": kept, without Helm's ownership metadata")
			case platform[key] && obj.Kind == kindSecret && obj.Name == a.in.ServerTLSSecret:
				delete(platform, key)
				later = append(later, deferred{obj, "rendered by " + release + ": " + handover})
			case platform[key]:
				delete(platform, key)
				a.sw(StepRemoveV1Release, planfile.VerbKeep, obj, "rendered by "+release+
					": left as it is, for rollback, as v2 has its own under another name; finalize deletes it")
			case obj.Kind == kindNamespace:
				a.sw(StepRemoveV1Release, planfile.VerbDelete, obj, "rendered by "+release+": deleted only if it holds nothing else")
			default:
				a.sw(StepRemoveV1Release, planfile.VerbDelete, obj, "rendered by "+release)
			}
		}
	}
	for _, api := range a.l.APIServices {
		a.sw(StepRemoveV1Release, planfile.VerbDelete, api, "served from a namespace the v1 release renders")
	}
	for _, r := range a.l.V1Releases {
		for _, rec := range r.Records {
			a.sw(StepRemoveV1Release, planfile.VerbDelete, rec,
				fmt.Sprintf("a revision of the v1 release %s/%s, deleted without helm uninstall, so that no hook runs", r.Namespace, r.Name),
			)
		}
	}
	// The server's TLS Secret, when the releases don't render it.
	if key := kindSecret + "/" + a.in.SystemNamespace + "/" + a.in.ServerTLSSecret; a.in.ServerTLSSecret != "" && platform[key] {
		later = append(later, deferred{
			kube.ObjRef{APIVersion: "v1", Kind: kindSecret, Namespace: a.in.SystemNamespace, Name: a.in.ServerTLSSecret}, handover + ", if it exists",
		})
	}
	return later
}

// createPlatform lists the objects create-platform creates under v2's
// names, from v1's, and its mark on the system namespace.
func (a *actions) createPlatform() {
	for _, r := range names.Platform() {
		if r.Fate != names.Copied {
			continue
		}
		why := fmt.Sprintf("from v1's %s %s: %s", r.Kind, r.V1, r.Reason)
		if r.When != "" {
			why += "; " + r.When
		}
		a.sw(StepCreatePlatform, planfile.VerbCreate, kube.ObjRef{APIVersion: "v1", Kind: r.Kind, Namespace: a.in.SystemNamespace, Name: r.V2}, why)
	}
	a.sw(StepCreatePlatform, planfile.VerbPatch, kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: a.in.SystemNamespace},
		"annotated "+contract.SwitchedAnnotation+" with the migration's ID before v2 is installed in it, which v2's guards against running next to v1 accept, "+
			"and labelled "+common.OriginLabel+"="+common.OriginV1+", which v2's telemetry reports as install_origin",
	)
	for _, ns := range a.in.DBNamespaces {
		a.sw(StepCreatePlatform, planfile.VerbPatch, kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: ns},
			"labelled "+names.V2(names.DBNamespaceMarker)+", by which v2 finds the namespaces it manages; v1's "+
				names.V1(names.DBNamespaceMarker)+" stays until finalize",
		)
	}
}

// keptNamespaces returns the names of the namespaces switch keeps: the
// system and DB namespaces.
func (a *actions) keptNamespaces() map[string]bool {
	kept := map[string]bool{a.in.SystemNamespace: true}
	for _, ns := range a.in.DBNamespaces {
		kept[ns] = true
	}
	if a.in.Survey != nil {
		for _, ns := range a.in.Survey.KeptNamespaces {
			kept[ns.Name] = true
		}
	}
	return kept
}

// installs lists the releases switch installs.
func (a *actions) installs() {
	release := func(namespace string, l planfile.ChartLock) kube.ObjRef {
		return kube.ObjRef{APIVersion: "helm.sh/v3", Kind: "Release", Namespace: namespace, Name: l.Release}
	}
	if c := a.in.Core; c != nil {
		a.sw(StepInstallCore, planfile.VerbInstall, release(a.in.SystemNamespace, *c), fmt.Sprintf("OpenEverest %s, from %s", c.Version, c.File))
	}
	ns := cmp.Or(a.in.ProvidersNamespace, a.in.SystemNamespace)
	for _, l := range InstallOrder(a.in.Extensions) {
		a.sw(StepInstallProviders, planfile.VerbInstall, release(ns, l), fmt.Sprintf("%s %s, from %s", l.Release, l.Version, l.File))
	}
}

// storages lists what create-storages creates: the BackupStorages, the
// monitoring tokens, then the MonitoringDestinations that read them.
func (a *actions) storages() {
	p := a.in.Plan
	for _, u := range p.BackupStorages {
		a.sw(StepCreateStorages, planfile.VerbCreate, kube.RefOf(u), "replaces v1's BackupStorage "+u.GetName())
	}
	for _, tc := range p.Secrets.TokenCopies {
		a.sw(StepCreateStorages, planfile.VerbCreate, kube.ObjRef{APIVersion: "v1", Kind: kindSecret, Namespace: tc.Namespace, Name: tc.Target},
			fmt.Sprintf("the PMM token of Secret %s, under key %s", tc.Source, tc.TargetKey),
		)
	}
	for _, u := range p.MonitoringDestinations {
		a.sw(StepCreateStorages, planfile.VerbCreate, kube.RefOf(u), "replaces v1's MonitoringConfig "+u.GetName())
	}
}

// knownUIDs returns the UIDs of the objects of the ledger and the survey,
// by kind/namespace/name, so that an object a plan names is listed as the
// same object.
func knownUIDs(l *state.Ledger, s *Survey) map[string]types.UID {
	m := make(map[string]types.UID)
	add := func(r kube.ObjRef) {
		if r.UID != "" {
			m[r.Kind+"/"+r.Namespace+"/"+r.Name] = r.UID
		}
	}
	for _, r := range l.V1Releases {
		for _, o := range r.Objects {
			add(o)
		}
	}
	for _, o := range l.V1Objects {
		add(o)
	}
	if s != nil {
		for _, o := range s.Owned {
			add(o.Object)
		}
		for _, o := range s.Finalized {
			add(o.Object)
		}
	}
	return m
}

// finalize lists the actions of finalize.
func (a *actions) finalize() {
	if s := a.in.Survey; s != nil {
		for _, ref := range s.InUse {
			a.add(state.PhaseFinalize, StepStripFinalizers, planfile.VerbStrip, ref,
				"finalizer "+InUseProtectionFinalizer+", once v2's storages and destinations hold the Secrets",
			)
		}
	}
	for _, ref := range a.l.V1Objects {
		a.add(state.PhaseFinalize, StepDeleteV1Objects, planfile.VerbDelete, ref, "a v1 object, deleted with orphan propagation")
	}
	for _, rec := range a.l.OLM {
		for _, ref := range rec.Leftovers {
			why := "the leader-election Lease of a v1 operator, which ran in this namespace"
			if ref.Kind == kindSecret {
				why = "the webhook certificate of v1's PXC operator, which ran in this namespace"
			}
			a.add(state.PhaseFinalize, StepDeleteV1Leftovers, planfile.VerbDelete, ref, why)
		}
	}
	if s := a.in.Survey; s != nil {
		for _, ref := range s.CRDs {
			a.add(state.PhaseFinalize, StepDeleteV1CRDs, planfile.VerbDelete, ref, "a CRD of v1, once it has no objects")
		}
		if s.OLMInstalledByV1 {
			for _, rec := range a.l.OLM {
				for _, ref := range rec.Operators {
					a.add(state.PhaseFinalize, StepRemoveOLMCRDs, planfile.VerbDelete, ref,
						"the Operator object OLM made for a v1 operator, which outlives its Subscription: only with --remove-olm-crds",
					)
				}
			}
			a.add(state.PhaseFinalize, StepRemoveOLMCRDs, planfile.VerbDelete,
				kube.ObjRef{APIVersion: "apiextensions.k8s.io/v1", Kind: kindCRD, Name: "*." + olmGroup},
				"OLM's CRDs, which v1 installed: only with --remove-olm-crds, and once nothing else uses OLM",
			)
			a.add(state.PhaseFinalize, StepRemoveOLMCRDs, planfile.VerbDelete,
				kube.ObjRef{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole", Name: "*"},
				"the ClusterRoles OLM created, labelled "+OLMManagedLabel+"=true: only with --remove-olm-crds",
			)
		}
	}
	a.removeV1Platform()
	a.removeV1Credentials()
	secret := func(name string) kube.ObjRef {
		return kube.ObjRef{APIVersion: "v1", Kind: kindSecret, Namespace: a.in.SystemNamespace, Name: name}
	}
	for _, c := range []struct{ name, why string }{
		{state.ManagedBy + "-" + state.ExportBlob + "-*", "the copy of the export of v1, the rollback material, unless --keep-export"},
		{state.ManagedBy + "-" + state.LedgerBlob + "-*", "the ledger of the migration, unless --keep-export"},
		{state.ManagedBy + "-adopt.*", "adopt's snapshots of the databases, unless --keep-export"},
	} {
		a.add(state.PhaseFinalize, StepCleanup, planfile.VerbDelete, secret(c.name), c.why)
	}
}

func owners(r state.OwnerRefRecord) string {
	out := make([]string, len(r.OwnerRefs))
	for i, o := range r.OwnerRefs {
		out[i] = o.Kind + " " + o.Name
	}
	slices.Sort(out)
	return fmt.Sprint(out)
}

// platformObjects returns the platform objects of v1 that create-platform
// hands over to v2, as kind/namespace/name: the accounts, the JWT key, the
// revoked sessions, the settings, the RBAC policy, and the server's
// certificate when it serves HTTPS.
func (a *actions) platformObjects() map[string]bool {
	m := make(map[string]bool)
	for _, name := range append(names.V1Platform(kindSecret), a.in.ServerTLSSecret) {
		if name != "" {
			m[kindSecret+"/"+a.in.SystemNamespace+"/"+name] = true
		}
	}
	for _, name := range names.V1Platform("ConfigMap") {
		m["ConfigMap/"+a.in.SystemNamespace+"/"+name] = true
	}
	return m
}

type actions struct {
	in   ActionsInput
	l    *state.Ledger
	uids map[string]types.UID
	list []planfile.Action
	seen map[string]bool
}

func (a *actions) add(phase, step string, verb planfile.Verb, obj kube.ObjRef, why string) {
	if obj.UID == "" {
		obj.UID = a.uids[obj.Kind+"/"+obj.Namespace+"/"+obj.Name]
	}
	key := phase + "/" + step + "/" + obj.APIVersion + "/" + obj.Kind + "/" + obj.Key()
	if obj.UID != "" {
		key = phase + "/" + step + "/" + string(obj.UID)
	}
	if a.seen[key] {
		return
	}
	a.seen[key] = true
	a.list = append(a.list, planfile.Action{Phase: phase, Step: step, Verb: verb, Object: obj, Why: why})
}

// removeV1Platform lists what finalize removes of v1 once its CRDs are
// gone: its platform Secrets and ConfigMaps, which v2 has under its own
// names, v1's marker on the DB namespaces, and the switched annotation of
// the system namespace. The origin label stays.
// removeV1Credentials lists v1's credentials Secret of each database of
// the plan, which finalize deletes after its verify, once the database's
// cluster reads v2's.
func (a *actions) removeV1Credentials() {
	for _, db := range a.in.Plan.Databases {
		v2 := names.CredentialsSecret(db.Engine, db.Name)
		if v2 == "" {
			continue
		}
		a.add(state.PhaseFinalize, StepRemoveV1Credentials, planfile.VerbDelete,
			kube.ObjRef{APIVersion: "v1", Kind: kindSecret, Namespace: db.Namespace, Name: names.V1CredentialsSecret(db.Name)},
			"v1's credentials of the database, which v2 has as "+v2+": only once its cluster reads "+v2+
				" and that Secret exists. An application that reads v1's Secret must read "+v2+
				", or the Instance's connection details, first",
		)
	}
}

func (a *actions) removeV1Platform() {
	for _, r := range names.Platform() {
		if r.ID == names.InitialAdminPassword {
			continue // v1 keeps it in the accounts Secret
		}
		a.add(state.PhaseFinalize, StepRemoveV1Platform, planfile.VerbDelete,
			kube.ObjRef{APIVersion: "v1", Kind: r.Kind, Namespace: a.in.SystemNamespace, Name: r.V1},
			"v1's, which v2 has as "+r.V2+", if it exists",
		)
	}
	for _, ns := range a.in.DBNamespaces {
		a.add(state.PhaseFinalize, StepRemoveV1Platform, planfile.VerbPatch, kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: ns},
			"v1's marker "+names.V1(names.DBNamespaceMarker)+" removed, where v2's "+names.V2(names.DBNamespaceMarker)+" is",
		)
	}
	a.add(state.PhaseFinalize, StepRemoveV1Platform, planfile.VerbPatch, kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: a.in.SystemNamespace},
		contract.SwitchedAnnotation+" removed, which only matters while v1's CRDs exist; "+common.OriginLabel+" stays",
	)
}

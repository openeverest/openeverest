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
	"fmt"
	"slices"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/pkg/common"
)

// The steps of switch, in order.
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
	StepInstallCore      = "install-core"
	StepInstallProviders = "install-providers"
	StepCreateStorages   = "create-storages"
	StepVerify           = "verify"
)

// The steps of finalize, in order.
const (
	StepStripFinalizers = "strip-finalizers"
	StepDeleteV1Objects = "delete-v1-objects"
	StepDeleteV1CRDs    = "delete-v1-crds"
)

// SwitchSteps returns the steps of switch, in order.
func SwitchSteps() []string {
	return []string{
		StepSnapshot, StepFreezeV1, StepOwnerAudit, StepDetach, StepPinInitImages, StepRemoveOLM, StepApplyCRDs,
		StepRemoveV1Release, StepCreatePlatform, StepInstallCore, StepInstallProviders, StepCreateStorages, StepVerify,
	}
}

// FinalizeSteps returns the steps of finalize that change something, in
// order.
func FinalizeSteps() []string {
	return []string{StepStripFinalizers, StepDeleteV1Objects, StepDeleteV1CRDs}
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

// ActionOptions are what Actions needs besides the survey.
type ActionOptions struct {
	SystemNamespace string
	// ServerTLSSecret is the Secret v1's server serves HTTPS with, "" for
	// none.
	ServerTLSSecret string
	// Extra are the actions of steps that act on what the plan creates
	// rather than on v1, such as install-core, by step.
	Extra map[string][]planfile.Action
}

// Actions returns, in order, what switch and finalize do to the objects
// of s: the stand-in for a dry run of those phases. Each object is listed
// once, at the first step that acts on it.
func Actions(s *Survey, o ActionOptions) []planfile.Action {
	a := &actions{seen: make(map[string]bool)}
	a.freeze(s)
	a.removeOLM(s.Ledger)
	a.extra(o.Extra, state.PhaseSwitch, StepApplyCRDs)
	platform := a.removeRelease(s, o)
	for _, p := range platform {
		a.sw(StepCreatePlatform, planfile.VerbPatch, p.obj, p.why)
	}
	for _, step := range []string{StepCreatePlatform, StepInstallCore, StepInstallProviders, StepCreateStorages} {
		a.extra(o.Extra, state.PhaseSwitch, step)
	}
	a.finalize(s)
	return a.list
}

func (a *actions) sw(step string, verb planfile.Verb, obj kube.ObjRef, why string) {
	a.add(state.PhaseSwitch, step, verb, obj, why)
}

// freeze lists the actions of the steps that stop v1 and detach its
// objects.
func (a *actions) freeze(s *Survey) {
	l := s.Ledger
	for _, w := range l.Webhooks {
		a.sw(StepFreezeV1, planfile.VerbDelete, w, "a webhook of v1, which would refuse changes to v1 objects once v1's operator is down")
	}
	for _, w := range l.Workloads {
		a.sw(StepFreezeV1, planfile.VerbScale, w.ObjRef, fmt.Sprintf("v1's %s, from %d replicas to 0", w.Name, w.Replicas))
	}
	for _, r := range s.Owned {
		a.sw(StepOwnerAudit, planfile.VerbStrip, r.Object, "owner references to v1 objects, which would delete it with them: "+owners(r))
	}
	for _, f := range s.Finalized {
		a.sw(StepDetach, planfile.VerbStrip, f.Object, fmt.Sprintf("finalizers %v, which would run v1's or the operator's cleanup", f.Finalizers))
	}
	for _, cr := range l.PerconaCRs {
		if field := InitImageField(inventory.Engine(cr.Engine)); field != "" {
			a.sw(StepPinInitImages, planfile.VerbPatch, cr.ObjRef, "pin "+field+" to the init image the cluster runs, so that no pod rolls at switch")
		}
	}
}

// removeOLM lists the actions on the OLM objects of the DB namespaces.
func (a *actions) removeOLM(l *state.Ledger) {
	for _, rec := range l.OLM {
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

// deferred is an object of a v1 release a later step acts on.
type deferred struct {
	obj kube.ObjRef
	why string
}

// removeRelease lists the actions on the objects of the v1 releases, and
// returns the platform objects, which create-platform replaces.
func (a *actions) removeRelease(s *Survey, o ActionOptions) []deferred {
	var later []deferred
	l := s.Ledger
	kept := make(map[string]bool)
	for _, ns := range s.KeptNamespaces {
		kept[ns.Name] = true
	}
	platform := platformObjects(o)
	for _, r := range l.V1Releases {
		release := fmt.Sprintf("the v1 release %s/%s", r.Namespace, r.Name)
		for _, obj := range r.Objects {
			switch {
			case obj.Kind == kindCRD:
				a.sw(StepRemoveV1Release, planfile.VerbKeep, obj, "a CRD of "+release+", kept: deleting it would delete its objects")
			case obj.Kind == kindNamespace && kept[obj.Name]:
				a.sw(StepRemoveV1Release, planfile.VerbPatch, obj, "rendered by "+release+": kept, without Helm's ownership metadata")
			case platform[obj.Kind+"/"+obj.Namespace+"/"+obj.Name]:
				later = append(later, deferred{obj, "rendered by " + release + ": replaced with what v2 reads, before v2 is installed"})
			case obj.Kind == kindNamespace:
				a.sw(StepRemoveV1Release, planfile.VerbDelete, obj, "rendered by "+release+": deleted only if it holds nothing else")
			default:
				a.sw(StepRemoveV1Release, planfile.VerbDelete, obj, "rendered by "+release)
			}
		}
	}
	for _, api := range l.APIServices {
		a.sw(StepRemoveV1Release, planfile.VerbDelete, api, "served from a namespace the v1 release renders")
	}
	for _, r := range l.V1Releases {
		for _, rec := range r.Records {
			a.sw(StepRemoveV1Release, planfile.VerbDelete, rec,
				fmt.Sprintf("a revision of the v1 release %s/%s, deleted without helm uninstall, so that no hook runs", r.Namespace, r.Name),
			)
		}
	}
	return later
}

// finalize lists the actions of finalize.
func (a *actions) finalize(s *Survey) {
	for _, ref := range s.InUse {
		a.add(state.PhaseFinalize, StepStripFinalizers, planfile.VerbStrip, ref,
			"finalizer "+InUseProtectionFinalizer+", once v2's storages and destinations hold the Secrets",
		)
	}
	for _, ref := range s.Ledger.V1Objects {
		a.add(state.PhaseFinalize, StepDeleteV1Objects, planfile.VerbDelete, ref, "a v1 object, deleted with orphan propagation")
	}
	for _, ref := range s.CRDs {
		a.add(state.PhaseFinalize, StepDeleteV1CRDs, planfile.VerbDelete, ref, "a CRD of v1, once it has no objects")
	}
}

func owners(r state.OwnerRefRecord) string {
	names := make([]string, len(r.OwnerRefs))
	for i, o := range r.OwnerRefs {
		names[i] = o.Kind + " " + o.Name
	}
	slices.Sort(names)
	return fmt.Sprint(names)
}

// platformObjects returns the platform objects of v1 that create-platform
// replaces, as kind/namespace/name.
func platformObjects(o ActionOptions) map[string]bool {
	m := make(map[string]bool)
	for _, name := range []string{common.EverestAccountsSecretName, common.EverestJWTSecretName, common.EverestBlocklistSecretName, o.ServerTLSSecret} {
		if name != "" {
			m["Secret/"+o.SystemNamespace+"/"+name] = true
		}
	}
	for _, name := range []string{common.EverestRBACConfigMapName, common.EverestSettingsConfigMapName} {
		m["ConfigMap/"+o.SystemNamespace+"/"+name] = true
	}
	return m
}

type actions struct {
	list []planfile.Action
	seen map[string]bool
}

func (a *actions) add(phase, step string, verb planfile.Verb, obj kube.ObjRef, why string) {
	key := phase + "/" + obj.APIVersion + "/" + obj.Kind + "/" + obj.Key()
	if obj.UID != "" {
		key = phase + "/" + string(obj.UID)
	}
	if a.seen[key] {
		return
	}
	a.seen[key] = true
	a.list = append(a.list, planfile.Action{Phase: phase, Step: step, Verb: verb, Object: obj, Why: why})
}

func (a *actions) extra(extra map[string][]planfile.Action, phase, step string) {
	for _, x := range extra[step] {
		a.add(phase, step, x.Verb, x.Object, x.Why)
	}
}

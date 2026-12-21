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

package switchover

import (
	"slices"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// ActionsInput is what Actions lists the actions of switch from.
type ActionsInput struct {
	Ledger *state.Ledger
	Plan   *planfile.Plan
	Lock   *planfile.Lock
	// SystemNamespace is the namespace v1 runs in.
	SystemNamespace string
	// ProvidersNamespace is where the providers go, SystemNamespace when
	// "".
	ProvidersNamespace string
	// V1Values are the values the main v1 release was installed with.
	V1Values map[string]any
}

// Actions returns what switch deletes, patches, creates and installs, in
// order, from the ledger and plan prepare wrote: the reviewable stand-in
// for a dry run of switch. The steps act on the same objects, by the same
// rules. What depends on the cluster at the time switch runs, such as which
// objects have v1 owners or finalizers, is listed by the rule it follows.
func Actions(in ActionsInput) []planfile.Action {
	a := &actionList{in: in, l: in.Ledger, plan: in.Plan, lock: in.Lock}
	if a.l == nil {
		a.l = &state.Ledger{}
	}
	if a.plan == nil {
		a.plan = &planfile.Plan{}
	}
	a.freeze()
	a.owners()
	a.pins()
	a.olm()
	a.releases()
	a.installs()
	a.storages()
	return a.out
}

// actionList lists the actions of switch, step by step.
type actionList struct {
	in   ActionsInput
	l    *state.Ledger
	plan *planfile.Plan
	lock *planfile.Lock
	out  []planfile.Action
}

func (a *actionList) add(step string, verb planfile.Verb, obj kube.ObjRef, why string) {
	a.out = append(a.out, planfile.Action{Phase: state.PhaseSwitch, Step: step, Verb: verb, Object: obj, Why: why})
}

func (a *actionList) freeze() {
	for _, w := range a.l.Webhooks {
		a.add(StepFreezeV1, planfile.VerbDelete, w, "a v1 admission webhook; it fails closed once the v1 operator stops")
	}
	for _, w := range a.l.Workloads {
		a.add(StepFreezeV1, planfile.VerbScale, w.ObjRef, "to 0: the v1 control plane stops")
	}
}

func (a *actionList) owners() {
	for _, c := range a.plan.Secrets.Changes {
		a.add(StepOwnerAudit, planfile.VerbPatch, kube.ObjRef{APIVersion: "v1", Kind: kindSecret, Namespace: c.Namespace, Name: c.Name},
			"backup credentials: remove v1's owner references, add v2's labels",
		)
	}
	a.add(StepOwnerAudit, planfile.VerbStrip, kube.ObjRef{Kind: "*", Namespace: "DB and system namespaces"},
		"every owner reference to a v1 object, recorded first",
	)
	for _, o := range a.l.V1Objects {
		a.add(StepDetach, planfile.VerbStrip, o, "v1 finalizers (but in-use-protection on storages and monitoring), recorded first")
	}
	for _, k := range perconaBackupKinds() {
		a.add(StepDetach, planfile.VerbStrip, kube.ObjRef{APIVersion: k.GroupVersion().String(), Kind: k.Kind, Namespace: "DB namespaces", Name: "*"},
			"the finalizer delete-backup, which deletes backup data",
		)
	}
}

func (a *actionList) pins() {
	for _, db := range a.plan.Databases {
		if db.InitImagePin == nil {
			continue
		}
		if ref, ok := perconaCR(a.l, db); ok {
			a.add(StepPinInitImages, planfile.VerbPatch, ref, "pin "+db.InitImagePin.Field+" to "+db.InitImagePin.Image)
		}
	}
}

func (a *actionList) olm() {
	for _, rec := range a.l.OLM {
		for _, sub := range rec.Subscriptions {
			a.add(StepRemoveOLM, planfile.VerbDelete, sub.ObjRef, "removes the v1 Percona operator")
		}
		for _, r := range slices.Concat(rec.CSVs, rec.InstallPlans, rec.OperatorGroups) {
			a.add(StepRemoveOLM, planfile.VerbDelete, r, "removes the v1 Percona operator")
		}
	}
	if a.lock == nil {
		return
	}
	for _, c := range a.lock.Extensions {
		a.add(StepApplyCRDs, planfile.VerbInstall, kube.ObjRef{Kind: kindCRD, Name: c.Chart + " " + c.Version},
			"server-side apply of the operator CRDs the chart bundles",
		)
	}
}

func (a *actionList) releases() {
	on, tlsSecret := serverTLS(a.in.V1Values)
	platform := platformObjects(a.in.SystemNamespace, tlsSecret)
	keep := []string{a.in.SystemNamespace}
	if a.lock != nil {
		keep = append(keep, a.lock.V1.DBNamespaces...)
	}
	for _, rel := range a.l.V1Releases {
		why := "rendered by the v1 release " + rel.Namespace + "/" + rel.Name
		for _, r := range rel.Objects {
			a.releaseObject(r, platform, keep, why)
		}
		for _, r := range rel.Records {
			a.add(StepRemoveV1Release, planfile.VerbDelete, r, "record of the v1 release "+rel.Namespace+"/"+rel.Name)
		}
	}
	for _, r := range platform {
		if r.Kind == kindSecret && r.Name == tlsSecret && !on {
			continue
		}
		a.add(StepCreatePlatform, planfile.VerbPatch, r, "handed over to v2: Helm's ownership metadata removed")
	}
}

func (a *actionList) releaseObject(r kube.ObjRef, platform []kube.ObjRef, keep []string, why string) {
	switch releaseAction(r, platform) {
	case actionDelete:
		a.add(StepRemoveV1Release, planfile.VerbDelete, r, why)
	case actionNamespace:
		if slices.Contains(keep, r.Name) {
			a.add(StepRemoveV1Release, planfile.VerbPatch, r, "kept, without Helm's ownership metadata")
		} else {
			a.add(StepRemoveV1Release, planfile.VerbDelete, r, why+"; kept if it holds anything else")
		}
	case actionKeepCRD, actionKeepV1Object, actionKeepPlatform:
	}
}

func (a *actionList) installs() {
	if a.lock == nil {
		return
	}
	a.add(StepInstallCore, planfile.VerbInstall, kube.ObjRef{Kind: "HelmRelease", Namespace: a.in.SystemNamespace, Name: a.lock.Core.Release},
		a.lock.Core.Chart+" "+a.lock.Core.Version,
	)
	ns := a.in.ProvidersNamespace
	if ns == "" {
		ns = a.in.SystemNamespace
	}
	for _, c := range extensionsInOrder(a.lock) {
		a.add(StepInstallProviders, planfile.VerbInstall, kube.ObjRef{Kind: "HelmRelease", Namespace: ns, Name: c.Release}, c.Chart+" "+c.Version)
	}
}

func (a *actionList) storages() {
	for _, u := range slices.Concat(a.plan.MonitoringDestinations, a.plan.BackupStorages) {
		a.add(StepCreateStorages, planfile.VerbCreate, kube.ObjRef{
			APIVersion: u.GetAPIVersion(), Kind: u.GetKind(), Namespace: u.GetNamespace(), Name: u.GetName(),
		}, "",
		)
	}
}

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

package finalize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Result is what finalize did, for the report.
type Result struct {
	// Dropped are the databases left running without OpenEverest.
	Dropped []string `json:"dropped,omitempty"`
	// StrippedFinalizers and StrippedOwnerRefs are the objects finalize
	// removed v1's finalizers and owner references from.
	StrippedFinalizers []string `json:"strippedFinalizers,omitempty"`
	StrippedOwnerRefs  []string `json:"strippedOwnerRefs,omitempty"`
	// Deleted are the v1 objects finalize deleted.
	Deleted []string `json:"deleted,omitempty"`
	// CRDs are the CRDs it deleted.
	CRDs []string `json:"crds,omitempty"`
	// Unmarked are the namespaces it removed v1's marks from.
	Unmarked []string `json:"unmarked,omitempty"`
	Notes    []string `json:"notes,omitempty"`
}

// Steps returns the steps of finalize, which record what they did in res.
// r is the readiness Check returned.
func Steps(o Options, r *Readiness, res *Result) []steps.Step {
	o = o.withDefaults()
	f := &finalizer{opts: o, readiness: r, res: res}
	gone := "v1's objects are partly gone; the databases run under v2."
	return []steps.Step{
		{
			ID: StepStripFinalizers, Title: "Remove the finalizers and owner references of v1's objects",
			Impact: "The databases run under v2; v1's objects remain.",
			Run:    f.stripFinalizers,
		},
		{
			ID: StepDeleteObjects, Title: "Delete v1's objects, orphaning what they own",
			Timeout: o.Timeout + time.Minute, Impact: gone,
			Run: f.deleteObjects,
		},
		{
			ID: StepDeleteLeftovers, Title: "Delete what v1's operators left in the DB namespaces",
			Impact: gone,
			Run:    f.deleteLeftovers,
		},
		{
			ID: StepDeleteCRDs, Title: "Delete v1's CRDs",
			Timeout: o.Timeout + time.Minute, Impact: gone,
			Run: f.deleteCRDs,
		},
		{
			ID: StepRemoveOLMCRDs, Title: "Delete OLM's CRDs, and what OLM made for v1's operators",
			Timeout: o.Timeout + time.Minute, Impact: impactGone,
			Run: f.removeOLMCRDs,
		},
		{
			ID: StepRemoveV1Platform, Title: "Delete v1's platform Secrets and ConfigMaps, and remove v1's marks from the namespaces",
			Impact: impactGone,
			Run:    f.removeV1Platform,
		},
		{
			ID: StepVerify, Title: "Check v1 is gone and the databases are unchanged",
			Timeout: o.ReadyTimeout + 5*time.Minute, Impact: impactGone,
			Run: f.verify,
		},
		{
			ID: StepRemoveV1Credentials, Title: "Delete v1's credentials Secret of each database, once its cluster reads v2's",
			Impact: impactGone,
			Run:    f.removeV1Credentials, Verify: f.verifyV1Credentials,
		},
		{
			ID: StepCleanup, Title: "Delete the copy of v1's state the tool kept in the cluster",
			Impact: impactGone,
			Run:    f.cleanup,
		},
	}
}

type finalizer struct {
	opts      Options
	readiness *Readiness
	res       *Result
}

// v1Objects returns every object of v1's CRDs.
func v1Objects(ctx context.Context, c client.Reader) ([]crd, []unstructured.Unstructured, error) {
	cs, err := crds(ctx, c, v1Groups...)
	if err != nil {
		return nil, nil, err
	}
	objs, err := objects(ctx, c, cs)
	return cs, objs, err
}

// isV1Owner reports whether ref names an object of v1's kinds.
func isV1Owner(ref metav1.OwnerReference) bool {
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	return err == nil && slices.Contains(v1Groups, gv.Group)
}

// stripFinalizers removes every finalizer of v1's objects, v1's
// in-use-protection included, recording them first in the ledger. Then
// it audits the namespaces of the databases for owner references to v1's
// objects, which switch removed, and removes any left.
func (f *finalizer) stripFinalizers(ctx context.Context, sc *steps.Context) error {
	_, objs, err := v1Objects(ctx, sc.Client)
	if err != nil {
		return err
	}
	var withFinalizers []*unstructured.Unstructured
	for i := range objs {
		if len(objs[i].GetFinalizers()) > 0 {
			withFinalizers = append(withFinalizers, &objs[i])
		}
	}
	if err := writeAhead(ctx, sc, func(l *state.Ledger) {
		for _, o := range withFinalizers {
			l.AddStrippedFinalizers(kube.RefOf(o), o.GetFinalizers()...)
		}
	}); err != nil {
		return err
	}
	for _, o := range withFinalizers {
		ops := []jsonOp{
			{Op: opTest, Path: pathUID, Value: string(o.GetUID())},
			{Op: opTest, Path: "/metadata/finalizers", Value: o.GetFinalizers()},
			{Op: opRemove, Path: "/metadata/finalizers"},
		}
		if err := patch(ctx, sc.Client, o, ops); err != nil {
			return fmt.Errorf("remove the finalizers of %s: %w", describe(o), err)
		}
		sc.Out.Actionf("remove finalizers %s from %s", strings.Join(o.GetFinalizers(), ", "), describe(o))
		f.res.StrippedFinalizers = append(f.res.StrippedFinalizers, describe(o))
	}
	return f.auditOwners(ctx, sc, objs)
}

// auditOwners removes the owner references to v1's objects from the
// objects of the namespaces v1's objects and the databases are in.
func (f *finalizer) auditOwners(ctx context.Context, sc *steps.Context, v1 []unstructured.Unstructured) error {
	owned, err := f.v1Owned(ctx, sc, v1)
	if err != nil {
		return err
	}
	if len(owned) == 0 {
		sc.Out.Actionf("no object is owned by a v1 object")
		return nil
	}
	if err := writeAhead(ctx, sc, func(l *state.Ledger) {
		for _, o := range owned {
			l.AddStrippedOwnerRefs(kube.RefOf(o), splitOwners(o, true)...)
		}
	}); err != nil {
		return err
	}
	for _, o := range owned {
		keep := splitOwners(o, false)
		ops := []jsonOp{
			{Op: opTest, Path: pathUID, Value: string(o.GetUID())},
			{Op: opTest, Path: pathOwnerRefs, Value: o.GetOwnerReferences()},
		}
		if len(keep) == 0 {
			ops = append(ops, jsonOp{Op: opRemove, Path: pathOwnerRefs})
		} else {
			ops = append(ops, jsonOp{Op: "replace", Path: pathOwnerRefs, Value: keep})
		}
		if err := patch(ctx, sc.Client, o, ops); err != nil {
			return fmt.Errorf("remove the owner references to v1 of %s: %w", describe(o), err)
		}
		sc.Out.Actionf("remove the owner references to v1 of %s", describe(o))
		f.res.StrippedOwnerRefs = append(f.res.StrippedOwnerRefs, describe(o))
	}
	return nil
}

// v1Owned returns the objects that a v1 object owns, in the namespaces
// to audit.
func (f *finalizer) v1Owned(ctx context.Context, sc *steps.Context, v1 []unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
	namespaces, err := f.namespaces(ctx, sc, v1)
	if err != nil {
		return nil, err
	}
	kinds, err := namespacedKinds(sc)
	if err != nil {
		return nil, err
	}
	var owned []*unstructured.Unstructured
	for _, ns := range namespaces {
		for _, gvk := range kinds {
			l, err := kube.List(ctx, sc.Client, gvk, ns)
			if apierrors.IsForbidden(err) || apierrors.IsMethodNotSupported(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for i := range l {
				if slices.ContainsFunc(l[i].GetOwnerReferences(), isV1Owner) {
					owned = append(owned, &l[i])
				}
			}
		}
	}
	return owned, nil
}

// splitOwners returns the owner references of o to v1's objects, with
// v1, or the others.
func splitOwners(o *unstructured.Unstructured, v1 bool) []metav1.OwnerReference {
	var refs []metav1.OwnerReference
	for _, r := range o.GetOwnerReferences() {
		if isV1Owner(r) == v1 {
			refs = append(refs, r)
		}
	}
	return refs
}

// namespaces returns the namespaces to audit: the system namespace, the
// DB namespaces, and those of v1's objects and of the databases. The DB
// namespaces are those v1's label marks and those the ledger recorded:
// remove-v1-platform takes the label off, and a DB namespace with no
// database would then go unchecked.
func (f *finalizer) namespaces(ctx context.Context, sc *steps.Context, v1 []unstructured.Unstructured) ([]string, error) {
	nss, err := inventory.DBNamespaces(ctx, sc.Client)
	if err != nil {
		return nil, err
	}
	l, err := sc.Ledger.Load(ctx)
	if err != nil && !errors.Is(err, state.ErrNoLedger) {
		return nil, err
	}
	if l != nil {
		for _, ns := range l.DBNamespaces {
			nss = append(nss, ns.Name)
		}
	}
	nss = append(nss, f.opts.SystemNamespace)
	for i := range v1 {
		if ns := v1[i].GetNamespace(); ns != "" {
			nss = append(nss, ns)
		}
	}
	if p, err := sc.Progress.Load(ctx); err == nil {
		for _, d := range p.Databases {
			nss = append(nss, d.Namespace)
		}
	}
	slices.Sort(nss)
	return slices.Compact(nss), nil
}

// Strings finalize uses more than once.
const (
	impactGone    = "v1 is gone; the databases run under v2."
	opTest        = "test"
	opRemove      = "remove"
	pathUID       = "/metadata/uid"
	pathOwnerRefs = "/metadata/ownerReferences"
	pxcGroup      = "pxc.percona.com"
	psmdbGroup    = "psmdb.percona.com"
	pgGroup       = "pgv2.percona.com"
)

// fallbackKinds are the kinds audited when the cluster's API can't be
// discovered, as in tests: those v1 and the Percona operators own.
//
//nolint:gochecknoglobals // a constant list.
var fallbackKinds = []schema.GroupVersionKind{
	corev1.SchemeGroupVersion.WithKind("Secret"),
	corev1.SchemeGroupVersion.WithKind("ConfigMap"),
	corev1.SchemeGroupVersion.WithKind("Service"),
	corev1.SchemeGroupVersion.WithKind("PersistentVolumeClaim"),
	{Group: "apps", Version: "v1", Kind: "StatefulSet"},
	{Group: "apps", Version: "v1", Kind: "Deployment"},
	{Group: "batch", Version: "v1", Kind: "Job"},
	{Group: "batch", Version: "v1", Kind: "CronJob"},
	{Group: pxcGroup, Version: "v1", Kind: "PerconaXtraDBCluster"},
	{Group: pxcGroup, Version: "v1", Kind: "PerconaXtraDBClusterBackup"},
	{Group: pxcGroup, Version: "v1", Kind: "PerconaXtraDBClusterRestore"},
	{Group: psmdbGroup, Version: "v1", Kind: "PerconaServerMongoDB"},
	{Group: psmdbGroup, Version: "v1", Kind: "PerconaServerMongoDBBackup"},
	{Group: psmdbGroup, Version: "v1", Kind: "PerconaServerMongoDBRestore"},
	{Group: pgGroup, Version: "v2", Kind: "PerconaPGCluster"},
	{Group: pgGroup, Version: "v2", Kind: "PerconaPGBackup"},
	{Group: pgGroup, Version: "v2", Kind: "PerconaPGRestore"},
}

// namespacedKinds returns the namespaced kinds the cluster serves that can
// be listed and patched.
func namespacedKinds(sc *steps.Context) ([]schema.GroupVersionKind, error) {
	if sc.REST == nil {
		return fallbackKinds, nil
	}
	dc, err := discovery.NewDiscoveryClientForConfig(sc.REST)
	if err != nil {
		return nil, fmt.Errorf("discover the API: %w", err)
	}
	lists, err := dc.ServerPreferredNamespacedResources()
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return nil, fmt.Errorf("discover the API: %w", err)
	}
	var out []schema.GroupVersionKind
	for _, l := range lists {
		gv, err := schema.ParseGroupVersion(l.GroupVersion)
		if err != nil {
			continue
		}
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") || !slices.Contains(r.Verbs, "list") || !slices.Contains(r.Verbs, "patch") {
				continue
			}
			// Events point at objects; they are never owned by one.
			if r.Kind == "Event" {
				continue
			}
			out = append(out, gv.WithKind(r.Kind))
		}
	}
	return out, nil
}

// deleteObjects deletes every v1 object with orphan propagation, so that
// the garbage collector deletes nothing they own, and waits until none is
// left. With --drop-unadopted it first records the databases it drops.
func (f *finalizer) deleteObjects(ctx context.Context, sc *steps.Context) error {
	if err := f.recordDropped(ctx, sc); err != nil {
		return err
	}
	recorded := make(map[types.UID]bool)
	if l, err := sc.Ledger.Load(ctx); err == nil {
		for _, o := range l.V1Objects {
			recorded[o.UID] = true
		}
	} else if !errors.Is(err, state.ErrNoLedger) {
		return err
	}
	cs, objs, err := v1Objects(ctx, sc.Client)
	if err != nil {
		return err
	}
	orphan := metav1.DeletePropagationOrphan
	for i := range objs {
		o := &objs[i]
		uid := o.GetUID()
		err := sc.Client.Delete(ctx, o, client.Preconditions{UID: &uid}, client.PropagationPolicy(orphan))
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("delete %s: %w", describe(o), err)
		}
		note := ""
		if !recorded[uid] {
			note = " (created after prepare)"
		}
		sc.Out.Actionf("delete %s (uid %s)%s", describe(o), uid, note)
		f.res.Deleted = append(f.res.Deleted, describe(o))
	}
	return steps.WaitFor(ctx, sc, "v1's objects to go", f.opts.Timeout, f.opts.Poll, func(ctx context.Context) (bool, string, error) {
		left, err := objects(ctx, sc.Client, cs)
		if err != nil {
			return false, err.Error(), nil //nolint:nilerr // read again at the next poll.
		}
		return len(left) == 0, fmt.Sprintf("%d left", len(left)), nil
	})
}

// recordDropped records the databases --drop-unadopted leaves unmanaged.
func (f *finalizer) recordDropped(ctx context.Context, sc *steps.Context) error {
	if !f.opts.DropUnadopted || len(f.readiness.Unadopted) == 0 {
		return nil
	}
	_, err := sc.Progress.Update(ctx, func(p *state.Progress) error {
		for _, d := range f.readiness.Unadopted {
			dp := p.Database(d.Namespace, d.Name)
			if dp == nil {
				p.Databases = append(p.Databases, state.DatabaseProgress{Namespace: d.Namespace, Name: d.Name, Engine: d.Engine})
				dp = &p.Databases[len(p.Databases)-1]
			}
			dp.State = state.DBDropped
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, d := range f.readiness.Unadopted {
		sc.Out.Actionf("drop %s: its cluster keeps running, without OpenEverest", d.Key())
		f.res.Dropped = append(f.res.Dropped, d.Key())
	}
	return nil
}

// deleteCRDs deletes v1's CRDs, each once it has no object left.
func (f *finalizer) deleteCRDs(ctx context.Context, sc *steps.Context) error {
	return f.deleteCRDsOf(ctx, sc, "v1's CRDs", v1Groups...)
}

// removeOLMCRDs deletes OLM's CRDs, with --remove-olm-crds, when v1
// installed OLM and nothing uses it anymore.
func (f *finalizer) removeOLMCRDs(ctx context.Context, sc *steps.Context) error {
	if !f.opts.RemoveOLMCRDs {
		sc.Out.Actionf("kept: pass --remove-olm-crds to delete them, when v1 installed OLM")
		return nil
	}
	if !f.opts.OLMInstalledByV1 {
		return fmt.Errorf("%w: v1 didn't install OLM, so its CRDs aren't v1's to remove", report.ErrPrecondition)
	}
	l, err := sc.Ledger.Load(ctx)
	if err != nil && !errors.Is(err, state.ErrNoLedger) {
		return err
	}
	if l != nil {
		for _, rec := range l.OLM {
			for _, ref := range rec.Operators {
				if err := f.deleteOLMOperator(ctx, sc, ref); err != nil {
					return err
				}
			}
		}
	}
	left, err := olmObjects(ctx, sc.Client, nil)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return fmt.Errorf("OLM objects remain, which something else uses: %s", strings.Join(left, ", "))
	}
	if err := f.deleteCRDsOf(ctx, sc, "OLM's CRDs", olmGroup); err != nil {
		return err
	}
	return f.deleteOLMClusterRoles(ctx, sc)
}

// deleteOLMOperator deletes the OLM Operator object ref, which OLM made
// for a v1 Subscription, with orphan propagation and the UID the ledger
// records. It first removes the label OLM selects the Operator's
// components with from the CRDs that carry it, so that an OLM installed
// later doesn't make the Operator again. An Operator created again since
// prepare is kept: the check that follows refuses over it.
func (f *finalizer) deleteOLMOperator(ctx context.Context, sc *steps.Context, ref kube.ObjRef) error {
	live, err := kube.Get(ctx, sc.Client, ref.GroupVersionKind(), "", ref.Name)
	gone := apierrors.IsNotFound(err)
	switch {
	case gone:
	case err != nil:
		return fmt.Errorf("read %s %s: %w", ref.Kind, ref.Name, err)
	case live.GetUID() != ref.UID:
		sc.Out.Actionf("kept %s %s: it was created again since prepare recorded it", ref.Kind, ref.Name)
		return nil
	}
	if err := f.unlabelCRDs(ctx, sc, olmGroup+"/"+ref.Name); err != nil {
		return err
	}
	if gone {
		return nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(ref.APIVersion)
	obj.SetKind(ref.Kind)
	obj.SetName(ref.Name)
	uid := ref.UID
	err = sc.Client.Delete(ctx, obj, client.Preconditions{UID: &uid}, client.PropagationPolicy(metav1.DeletePropagationOrphan))
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case apierrors.IsConflict(err):
		sc.Out.Actionf("kept %s %s: it was created again since prepare recorded it", ref.Kind, ref.Name)
		return nil
	case err != nil:
		return fmt.Errorf("delete %s %s: %w", ref.Kind, ref.Name, err)
	}
	sc.Out.Actionf("delete %s %s (uid %s), which OLM made for a v1 operator", ref.Kind, ref.Name, uid)
	f.res.Deleted = append(f.res.Deleted, ref.Kind+" "+ref.Name)
	return nil
}

// unlabelCRDs removes the label key from every CRD that has it.
func (f *finalizer) unlabelCRDs(ctx context.Context, sc *steps.Context, key string) error {
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(crdGVK.GroupVersion().WithKind(crdGVK.Kind + "List"))
	if err := sc.Client.List(ctx, l, client.HasLabels{key}); err != nil {
		return fmt.Errorf("list the CRDs labelled %s: %w", key, err)
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"labels": map[string]any{key: nil}}})
	if err != nil {
		return err
	}
	for i := range l.Items {
		if err := sc.Client.Patch(ctx, &l.Items[i], client.RawPatch(types.MergePatchType, patch)); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("remove the label %s from the CRD %s: %w", key, l.Items[i].GetName(), err)
		}
		sc.Out.Actionf("remove the label %s from CustomResourceDefinition %s", key, l.Items[i].GetName())
	}
	return nil
}

// deleteOLMClusterRoles deletes the ClusterRoles OLM created, such as
// those it aggregates to admin, edit and view for the CRDs of the
// operators it installed: they outlive OLM, because their owner is the
// operator's CRD, which v2 keeps.
func (f *finalizer) deleteOLMClusterRoles(ctx context.Context, sc *steps.Context) error {
	var roles rbacv1.ClusterRoleList
	if err := sc.Client.List(ctx, &roles, client.MatchingLabels{ledger.OLMManagedLabel: "true"}); err != nil {
		return fmt.Errorf("list the ClusterRoles OLM created: %w", err)
	}
	for i := range roles.Items {
		r := &roles.Items[i]
		uid := r.UID
		if err := sc.Client.Delete(ctx, r, client.Preconditions{UID: &uid}); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete ClusterRole %s: %w", r.Name, err)
		}
		sc.Out.Actionf("delete ClusterRole %s (uid %s)", r.Name, uid)
		f.res.Deleted = append(f.res.Deleted, "ClusterRole "+r.Name)
	}
	return nil
}

// deleteLeftovers deletes what v1's operators created in the DB
// namespaces at run time and nothing deletes with them, as the ledger
// recorded it: their leader-election Leases and the PXC operator's
// webhook certificate. One re-created since, whose UID differs, is kept.
func (f *finalizer) deleteLeftovers(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if errors.Is(err, state.ErrNoLedger) {
		sc.Out.Actionf("warning: no ledger to read what v1's operators left from")
		return nil
	}
	if err != nil {
		return err
	}
	for _, rec := range l.OLM {
		for _, ref := range rec.Leftovers {
			if err := f.deleteLeftover(ctx, sc, ref); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *finalizer) deleteLeftover(ctx context.Context, sc *steps.Context, ref kube.ObjRef) error {
	if ref.Kind == "Lease" {
		holder, err := liveHolder(ctx, sc.Client, ref)
		if err != nil {
			return err
		}
		if holder != "" {
			// Another operator, such as a v2 one in the same namespace,
			// took the Lease over: it isn't v1's anymore.
			sc.Out.Actionf("kept Lease %s: the running pod %s holds it", ref.Key(), holder)
			f.res.Notes = append(f.res.Notes, fmt.Sprintf("kept Lease %s, which the running pod %s holds", ref.Key(), holder))
			return nil
		}
	}
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(ref.APIVersion)
	obj.SetKind(ref.Kind)
	obj.SetNamespace(ref.Namespace)
	obj.SetName(ref.Name)
	uid := ref.UID
	err := sc.Client.Delete(ctx, obj, client.Preconditions{UID: &uid})
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case apierrors.IsConflict(err):
		sc.Out.Actionf("kept %s %s: it was created again since prepare recorded it", ref.Kind, ref.Key())
		f.res.Notes = append(f.res.Notes, fmt.Sprintf("kept %s %s, created again since prepare", ref.Kind, ref.Key()))
		return nil
	case err != nil:
		return fmt.Errorf("delete %s %s: %w", ref.Kind, ref.Key(), err)
	}
	sc.Out.Actionf("delete %s %s (uid %s)", ref.Kind, ref.Key(), uid)
	f.res.Deleted = append(f.res.Deleted, ref.Kind+" "+ref.Key())
	return nil
}

// liveHolder returns the name of the pod that holds the Lease ref, when
// that pod exists. v1's operators, whose Leases the ledger records, no
// longer run once switch is done.
func liveHolder(ctx context.Context, c client.Reader, ref kube.ObjRef) (string, error) {
	lease := &coordinationv1.Lease{}
	err := c.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}, lease)
	if apierrors.IsNotFound(err) || err == nil && lease.Spec.HolderIdentity == nil {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read Lease %s: %w", ref.Key(), err)
	}
	// A leader's identity is its pod's name, then "_" and a UUID.
	pod, _, _ := strings.Cut(*lease.Spec.HolderIdentity, "_")
	err = c.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: pod}, &corev1.Pod{})
	switch {
	case apierrors.IsNotFound(err):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("read the pod %s/%s that holds Lease %s: %w", ref.Namespace, pod, ref.Key(), err)
	}
	return pod, nil
}

func (f *finalizer) deleteCRDsOf(ctx context.Context, sc *steps.Context, what string, groups ...string) error {
	cs, err := crds(ctx, sc.Client, groups...)
	if err != nil {
		return err
	}
	for _, d := range cs {
		left, err := kube.List(ctx, sc.Client, d.gvk, "")
		if err != nil {
			return err
		}
		if len(left) > 0 {
			return fmt.Errorf("the CRD %s still has %d objects, e.g. %s", d.obj.GetName(), len(left), describe(&left[0]))
		}
		uid := d.obj.GetUID()
		if err := sc.Client.Delete(ctx, d.obj, client.Preconditions{UID: &uid}); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete the CRD %s: %w", d.obj.GetName(), err)
		}
		sc.Out.Actionf("delete CustomResourceDefinition %s", d.obj.GetName())
		f.res.CRDs = append(f.res.CRDs, d.obj.GetName())
	}
	return steps.WaitFor(ctx, sc, what+" to go", f.opts.Timeout, f.opts.Poll, func(ctx context.Context) (bool, string, error) {
		left, err := crds(ctx, sc.Client, groups...)
		if err != nil {
			return false, err.Error(), nil //nolint:nilerr // read again at the next poll.
		}
		return len(left) == 0, fmt.Sprintf("%d left", len(left)), nil
	})
}

// writeAhead records in the ledger what a step is about to remove. A
// migration without a ledger, which only tests have, records nothing.
func writeAhead(ctx context.Context, sc *steps.Context, record func(*state.Ledger)) error {
	err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		record(l)
		return nil
	})
	if errors.Is(err, state.ErrNoLedger) {
		sc.Out.Actionf("warning: no ledger to record what is removed in")
		return nil
	}
	return err
}

// jsonOp is an operation of a JSON patch.
type jsonOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// patch applies a JSON patch to obj. A failed test op, because obj
// changed or is gone, is an error.
func patch(ctx context.Context, c client.Client, obj *unstructured.Unstructured, ops []jsonOp) error {
	raw, err := json.Marshal(ops)
	if err != nil {
		return err
	}
	return c.Patch(ctx, obj, client.RawPatch(types.JSONPatchType, raw))
}

// verify checks v1 is gone and every adopted database is as adopt left
// it: its Instance Ready, its cluster and its volumes the same.
func (f *finalizer) verify(ctx context.Context, sc *steps.Context) error {
	problems, err := f.v1Remains(ctx, sc)
	if err != nil {
		return err
	}
	adopted, err := f.adopted(ctx, sc)
	if err != nil {
		return err
	}
	for _, d := range adopted {
		p, err := f.verifyDatabase(ctx, sc, d)
		if err != nil {
			return err
		}
		problems = append(problems, p...)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", report.ErrVerification, strings.Join(problems, "; "))
	}
	sc.Out.Actionf("v1 is gone; %d databases are as adopt left them", len(adopted))
	return nil
}

// v1Remains returns what remains of v1: its CRDs, its Helm releases, and
// whether the system namespace was re-created.
func (f *finalizer) v1Remains(ctx context.Context, sc *steps.Context) ([]string, error) {
	var problems []string
	if cs, err := crds(ctx, sc.Client, v1Groups...); err != nil {
		return nil, err
	} else if len(cs) > 0 {
		problems = append(problems, fmt.Sprintf("%d v1 CRDs remain", len(cs)))
	}
	namespaces, err := f.namespaces(ctx, sc, nil)
	if err != nil {
		return nil, err
	}
	for _, ns := range namespaces {
		recs, err := helmx.Records(ctx, sc.Client, ns, "")
		if err != nil {
			return nil, err
		}
		for _, r := range recs {
			if r.IsV1() {
				problems = append(problems, fmt.Sprintf("the v1 Helm release %s/%s remains", r.Namespace, r.Name))
			}
		}
	}
	left, err := f.v1PlatformRemains(ctx, sc)
	if err != nil {
		return nil, err
	}
	problems = append(problems, left...)
	ledger, err := sc.Ledger.Load(ctx)
	if err != nil && !errors.Is(err, state.ErrNoLedger) {
		return nil, err
	}
	if ledger != nil && ledger.SystemNamespaceUID != "" {
		ns := &corev1.Namespace{}
		if err := sc.Client.Get(ctx, types.NamespacedName{Name: f.opts.SystemNamespace}, ns); err != nil {
			return nil, fmt.Errorf("read the namespace %s: %w", f.opts.SystemNamespace, err)
		}
		if ns.UID != ledger.SystemNamespaceUID {
			problems = append(problems, fmt.Sprintf("the namespace %s was re-created", f.opts.SystemNamespace))
		}
	}
	return problems, nil
}

// adopted returns the adopted databases: those Check found, and those the
// progress record has, whose DatabaseCluster a finalize run before this one
// deleted.
func (f *finalizer) adopted(ctx context.Context, sc *steps.Context) ([]Database, error) {
	out := slices.Clone(f.readiness.Adopted)
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range p.Databases {
		if d.State == state.DBAdopted && !slices.ContainsFunc(out, func(a Database) bool { return a.Key() == d.Key() }) {
			out = append(out, Database{Namespace: d.Namespace, Name: d.Name, Engine: d.Engine})
		}
	}
	return out, nil
}

// verifyDatabase checks the adopted database d: its namespace, its Instance
// Ready, its cluster and volumes those of its adopt snapshot.
func (f *finalizer) verifyDatabase(ctx context.Context, sc *steps.Context, d Database) ([]string, error) {
	if err := sc.Client.Get(ctx, types.NamespacedName{Name: d.Namespace}, &corev1.Namespace{}); err != nil {
		if apierrors.IsNotFound(err) {
			return []string{fmt.Sprintf("the namespace %s is gone", d.Namespace)}, nil
		}
		return nil, err
	}
	var problems []string
	err := steps.WaitFor(ctx, sc, "the Instance "+d.Key()+" to be Ready", f.opts.ReadyTimeout, f.opts.Poll, func(ctx context.Context) (bool, string, error) {
		adopted, reason, err := adoptedState(ctx, sc.Client, d)
		if err != nil {
			return false, err.Error(), nil //nolint:nilerr // read again at the next poll.
		}
		if reason == "" && !adopted {
			reason = "it has no Instance"
		}
		return adopted, reason, nil
	})
	if err != nil {
		problems = append(problems, fmt.Sprintf("%s: %v", d.Key(), err))
	}
	snap, err := state.LoadSnapshot(ctx, sc.Client, f.opts.SystemNamespace, d.Namespace, d.Name)
	if errors.Is(err, state.ErrNoSnapshot) {
		f.res.Notes = append(f.res.Notes, d.Key()+" has no adopt snapshot to compare with")
		return problems, nil
	}
	if err != nil {
		return nil, err
	}
	kept, err := f.compareSnapshot(ctx, sc, d, snap)
	if err != nil {
		return nil, err
	}
	return append(problems, kept...), nil
}

// compareSnapshot returns how the cluster and the volumes of the database
// d differ from those of its adopt snapshot.
func (f *finalizer) compareSnapshot(ctx context.Context, sc *steps.Context, d Database, snap *state.Snapshot) ([]string, error) {
	var problems []string
	cr, err := kube.Get(ctx, sc.Client, snap.CR.GroupVersionKind(), d.Namespace, d.Name)
	switch {
	case apierrors.IsNotFound(err):
		problems = append(problems, fmt.Sprintf("%s: its %s is gone", d.Key(), snap.CR.Kind))
	case err != nil:
		return nil, fmt.Errorf("read the %s %s: %w", snap.CR.Kind, d.Key(), err)
	case cr.GetUID() != snap.CR.UID:
		problems = append(problems, fmt.Sprintf("%s: its %s was re-created", d.Key(), snap.CR.Kind))
	}
	for _, name := range slices.Sorted(maps.Keys(snap.PVCs)) {
		uid := snap.PVCs[name]
		pvc := &corev1.PersistentVolumeClaim{}
		err := sc.Client.Get(ctx, types.NamespacedName{Namespace: d.Namespace, Name: name}, pvc)
		switch {
		case apierrors.IsNotFound(err):
			problems = append(problems, fmt.Sprintf("%s: PVC %s is gone", d.Key(), name))
		case err != nil:
			return nil, fmt.Errorf("read PVC %s/%s: %w", d.Namespace, name, err)
		case pvc.UID != uid:
			problems = append(problems, fmt.Sprintf("%s: PVC %s was re-created", d.Key(), name))
		}
	}
	return problems, nil
}

// cleanup deletes the export of v1, the ledger and the adopt snapshots
// from the cluster, unless --keep-export, and records the migration done.
// The progress record stays, as the record of the migration.
func (f *finalizer) cleanup(ctx context.Context, sc *steps.Context) error {
	if f.opts.KeepExport {
		sc.Out.Actionf("keep the export of v1 and the ledger in %s (--keep-export)", f.opts.SystemNamespace)
	} else {
		blobs := state.NewBlobStore(sc.Client, f.opts.SystemNamespace)
		for _, name := range []string{state.ExportBlob, state.LedgerBlob} {
			if err := blobs.Delete(ctx, name); err != nil {
				return err
			}
			sc.Out.Actionf("delete the %s of the migration from %s", name, f.opts.SystemNamespace)
		}
		if err := state.DeleteSnapshots(ctx, sc.Client, f.opts.SystemNamespace); err != nil {
			return err
		}
		sc.Out.Actionf("delete the adopt snapshots from %s", f.opts.SystemNamespace)
	}
	_, err := sc.Progress.Update(ctx, func(p *state.Progress) error {
		if !f.opts.KeepExport {
			p.Export, p.Ledger = state.BlobRef{}, state.BlobRef{}
		}
		p.State = state.StateDone
		return nil
	})
	return err
}

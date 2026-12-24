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

// Package ledger records, by UID, the v1 objects the migration acts on:
// the ledger prepare writes, which every later phase acts on only, and the
// list of actions switch and finalize take, which plan writes for review.
// Both are built by the same functions, so the review and the execution
// can't drift.
//
// It only reads the cluster.
package ledger

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// Names of v1's own Deployments in the system namespace, which switch
// scales down.
const (
	OperatorDeployment = "everest-operator"
	ServerDeployment   = "everest-server"
)

// olmOwnerLabel marks the Deployments OLM creates for an operator.
const olmOwnerLabel = "olm.owner"

// The PXC operator's Deployment, and the Secret it keeps its webhook's
// certificate in, in the namespace it runs in.
const (
	pxcOperatorDeployment = "percona-xtradb-cluster-operator"
	pxcWebhookSecret      = "pxc-webhook-ssl" //nolint:gosec // a Secret's name.
)

// Input is what Build reads the cluster for.
type Input struct {
	// SystemNamespace is the namespace v1 is installed in.
	SystemNamespace string
	// Releases are the v1 Helm releases.
	Releases *helmx.V1Releases
	// Inventory is the v1 installation.
	Inventory *inventory.Inventory
}

// Survey is the ledger, with what else of the live cluster the actions
// depend on and the ledger doesn't keep.
type Survey struct {
	Ledger *state.Ledger `json:"ledger"`
	// Namespaces are the namespaces the v1 releases render besides the
	// system and DB namespaces, e.g. everest-olm.
	Namespaces []kube.ObjRef `json:"namespaces,omitempty"`
	// KeptNamespaces are the system and DB namespaces, which switch keeps.
	KeptNamespaces []kube.ObjRef `json:"keptNamespaces,omitempty"`
	// Owned are the objects whose owner references name a v1 kind, and
	// those references.
	Owned []state.OwnerRefRecord `json:"owned,omitempty"`
	// Finalized are the objects whose finalizers switch strips, and those
	// finalizers.
	Finalized []state.FinalizerRecord `json:"finalized,omitempty"`
	// InUse are v1's BackupStorages and MonitoringConfigs with the
	// in-use-protection finalizer, which finalize strips.
	InUse []kube.ObjRef `json:"inUse,omitempty"`
	// CRDs are the CRDs of v1's kinds, which finalize deletes.
	CRDs []kube.ObjRef `json:"crds,omitempty"`
	// OLMInstalledByV1 is set when the main v1 release installed OLM.
	OLMInstalledByV1 bool `json:"olmInstalledByV1"`
}

// Build reads the ledger of the v1 installation in.
func Build(ctx context.Context, c client.Reader, in Input) (*Survey, error) {
	b := &builder{c: c, in: in, s: &Survey{Ledger: &state.Ledger{}}}
	steps := []func(context.Context) error{
		b.systemNamespace, b.releases, b.v1Objects, b.workloads, b.webhooks, b.olm, b.apiServices, b.perconaCRs, b.owned,
	}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			return nil, err
		}
	}
	return b.s, nil
}

type builder struct {
	c  client.Reader
	in Input
	s  *Survey
	// manifest are the objects of the releases' manifests, live, by kind.
	manifest map[string][]kube.ObjRef
}

func (b *builder) systemNamespace(ctx context.Context) error {
	var ns corev1.Namespace
	if err := b.c.Get(ctx, client.ObjectKey{Name: b.in.SystemNamespace}, &ns); err != nil {
		return fmt.Errorf("get namespace %s: %w", b.in.SystemNamespace, err)
	}
	b.s.Ledger.SystemNamespaceUID = ns.UID
	return nil
}

// releases records each v1 release, its revisions' Secrets and the live
// objects of its manifest.
func (b *builder) releases(ctx context.Context) error {
	b.manifest = make(map[string][]kube.ObjRef)
	if b.in.Releases == nil {
		return nil
	}
	kept := map[string]bool{b.in.SystemNamespace: true}
	for _, ns := range b.in.Inventory.DBNamespaces {
		kept[ns] = true
	}
	seen := make(map[types.UID]bool)
	for i, r := range b.in.Releases.All() {
		rec, err := b.release(ctx, r, seen)
		if err != nil {
			return err
		}
		if i == 0 {
			b.s.OLMInstalledByV1 = installsOLM(rec)
		}
		b.s.Ledger.V1Releases = append(b.s.Ledger.V1Releases, rec)
	}
	for _, ns := range b.manifest[kindNamespace] {
		if !kept[ns.Name] {
			b.s.Namespaces = append(b.s.Namespaces, ns)
		}
	}
	names := make([]string, 0, len(kept))
	for ns := range kept {
		names = append(names, ns)
	}
	slices.Sort(names)
	for _, name := range names {
		var ns corev1.Namespace
		if err := b.c.Get(ctx, client.ObjectKey{Name: name}, &ns); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("get namespace %s: %w", name, err)
		}
		ref := kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: name, UID: ns.UID}
		b.s.KeptNamespaces = append(b.s.KeptNamespaces, ref)
		if name != b.in.SystemNamespace {
			b.s.Ledger.DBNamespaces = append(b.s.Ledger.DBNamespaces, ref)
		}
	}
	return nil
}

func (b *builder) release(ctx context.Context, r helmx.Record, seen map[types.UID]bool) (state.ReleaseRecord, error) {
	rec := state.ReleaseRecord{
		Name: r.Name, Namespace: r.Namespace, Revision: r.Revision, Chart: r.Chart, Version: r.Version, Status: r.Status,
	}
	revisions, err := helmx.Records(ctx, b.c, r.Namespace, r.Name)
	if err != nil {
		return rec, err
	}
	for _, rev := range revisions {
		rec.Records = append(rec.Records, rev.Secret)
	}
	var s corev1.Secret
	if err := b.c.Get(ctx, client.ObjectKey{Namespace: r.Secret.Namespace, Name: r.Secret.Name}, &s); err != nil {
		return rec, fmt.Errorf("get the record of release %s/%s: %w", r.Namespace, r.Name, err)
	}
	rel, err := helmx.ReleaseFromRecord(&s)
	if err != nil {
		return rec, err
	}
	objs, err := helmx.DecodeManifest(rel.Manifest)
	if err != nil {
		return rec, fmt.Errorf("release %s/%s: %w", r.Namespace, r.Name, err)
	}
	for _, o := range objs {
		ref, err := b.live(ctx, o, r.Namespace)
		if err != nil {
			return rec, fmt.Errorf("release %s/%s: %w", r.Namespace, r.Name, err)
		}
		if ref == nil || seen[ref.UID] {
			continue
		}
		seen[ref.UID] = true
		rec.Objects = append(rec.Objects, *ref)
		b.manifest[ref.Kind] = append(b.manifest[ref.Kind], *ref)
	}
	return rec, nil
}

// live returns the reference of the live object o of a manifest stands
// for, nil when it is gone.
func (b *builder) live(ctx context.Context, o *unstructured.Unstructured, releaseNamespace string) (*kube.ObjRef, error) {
	gvk := o.GroupVersionKind()
	if gvk.Kind == "" || o.GetName() == "" {
		return nil, nil //nolint:nilnil // not an object
	}
	ns := o.GetNamespace()
	if ns == "" && !b.clusterScoped(o) {
		ns = releaseNamespace
	}
	if clusterScoped[gvk.Kind] {
		ns = ""
	}
	u, err := kube.Get(ctx, b.c, gvk, ns, o.GetName())
	switch {
	case apierrors.IsNotFound(err), kube.IsNoKind(err):
		return nil, nil //nolint:nilnil // gone
	case err != nil:
		return nil, fmt.Errorf("get %s %s: %w", gvk.Kind, o.GetName(), err)
	}
	ref := kube.RefOf(u)
	return &ref, nil
}

// scoper is the part of a controller-runtime client that tells whether a
// kind is namespaced.
type scoper interface {
	IsObjectNamespaced(obj runtime.Object) (bool, error)
}

func (b *builder) clusterScoped(o *unstructured.Unstructured) bool {
	if s, ok := b.c.(scoper); ok {
		if namespaced, err := s.IsObjectNamespaced(o); err == nil {
			return !namespaced
		}
	}
	return clusterScoped[o.GetKind()]
}

// installsOLM reports whether the release installs OLM: its manifest has
// OLM's own Deployment.
func installsOLM(r state.ReleaseRecord) bool {
	return slices.ContainsFunc(r.Objects, func(o kube.ObjRef) bool {
		return o.Kind == "Deployment" && o.Name == "olm-operator"
	})
}

// v1Objects records every object of v1's kinds, and the CRDs of those
// kinds.
func (b *builder) v1Objects(ctx context.Context) error {
	kinds := v1Kinds()
	crds, err := kube.List(ctx, b.c, CRDGVK, "")
	if err != nil {
		return err
	}
	for i := range crds {
		crd := &crds[i]
		group, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
		if !IsV1Group(group) {
			continue
		}
		b.s.CRDs = append(b.s.CRDs, kube.RefOf(crd))
		kind, _, _ := unstructured.NestedString(crd.Object, "spec", "names", "kind")
		if v := storageVersion(crd); v != "" && kind != "" {
			gvk := schema.GroupVersionKind{Group: group, Version: v, Kind: kind}
			if !slices.ContainsFunc(kinds, func(k schema.GroupVersionKind) bool { return k.GroupKind() == gvk.GroupKind() }) {
				kinds = append(kinds, gvk)
			}
		}
	}
	for _, gvk := range kinds {
		objs, err := kube.List(ctx, b.c, gvk, "")
		if err != nil {
			return err
		}
		for i := range objs {
			o := &objs[i]
			ref := kube.RefOf(o)
			b.s.Ledger.V1Objects = append(b.s.Ledger.V1Objects, ref)
			b.finalized(o, ref, false)
		}
	}
	sortRefs(b.s.Ledger.V1Objects)
	sortRefs(b.s.CRDs)
	return nil
}

// finalized records the finalizers switch strips from o, and whether
// finalize strips its in-use-protection.
func (b *builder) finalized(o *unstructured.Unstructured, ref kube.ObjRef, backup bool) {
	var strip []string
	for _, f := range o.GetFinalizers() {
		switch {
		case isFinalizerSwitchStrips(f, backup):
			strip = append(strip, f)
		case !backup && f == InUseProtectionFinalizer:
			b.s.InUse = append(b.s.InUse, ref)
		}
	}
	if len(strip) > 0 {
		b.s.Finalized = append(b.s.Finalized, state.FinalizerRecord{Object: ref, Finalizers: strip})
	}
}

func storageVersion(crd *unstructured.Unstructured) string {
	versions, _, _ := unstructured.NestedSlice(crd.Object, "spec", "versions")
	for _, v := range versions {
		m, _ := v.(map[string]any)
		if storage, _ := m["storage"].(bool); storage {
			name, _ := m["name"].(string)
			return name
		}
	}
	return ""
}

// workloads records v1's operator and server Deployments, which the main
// release renders.
func (b *builder) workloads(ctx context.Context) error {
	for _, ref := range b.manifest["Deployment"] {
		if ref.Namespace != b.in.SystemNamespace || (ref.Name != OperatorDeployment && ref.Name != ServerDeployment) {
			continue
		}
		var d appsv1.Deployment
		if err := b.c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, &d); err != nil {
			return fmt.Errorf("get Deployment %s: %w", ref.Key(), err)
		}
		replicas := int32(1)
		if d.Spec.Replicas != nil {
			replicas = *d.Spec.Replicas
		}
		b.s.Ledger.Workloads = append(b.s.Ledger.Workloads, state.WorkloadRecord{ObjRef: ref, Replicas: replicas})
	}
	return nil
}

// webhooks records the webhook configurations that call a Service of the
// v1 releases, whatever their names.
func (b *builder) webhooks(ctx context.Context) error {
	services := make(map[string]bool)
	for _, s := range b.manifest["Service"] {
		services[s.Key()] = true
	}
	for _, kind := range []string{"ValidatingWebhookConfiguration", "MutatingWebhookConfiguration"} {
		objs, err := kube.List(ctx, b.c, schema.GroupVersionKind{Group: "admissionregistration.k8s.io", Version: "v1", Kind: kind}, "")
		if err != nil {
			return err
		}
		for i := range objs {
			hooks, _, _ := unstructured.NestedSlice(objs[i].Object, "webhooks")
			if slices.ContainsFunc(hooks, func(h any) bool {
				m, _ := h.(map[string]any)
				ns, _, _ := unstructured.NestedString(m, "clientConfig", "service", "namespace")
				name, _, _ := unstructured.NestedString(m, "clientConfig", "service", "name")
				return services[ns+"/"+name]
			}) {
				b.s.Ledger.Webhooks = append(b.s.Ledger.Webhooks, kube.RefOf(&objs[i]))
			}
		}
	}
	return nil
}

// olm records the OLM objects of each DB namespace.
func (b *builder) olm(ctx context.Context) error {
	for _, ns := range b.in.Inventory.DBNamespaces {
		rec := state.OLMRecord{Namespace: ns}
		subs, err := kube.List(ctx, b.c, SubscriptionGVK, ns)
		if err != nil {
			return err
		}
		for i := range subs {
			s := &subs[i]
			channel, _, _ := unstructured.NestedString(s.Object, "spec", "channel")
			source, _, _ := unstructured.NestedString(s.Object, "spec", "source")
			csv, _, _ := unstructured.NestedString(s.Object, "status", "installedCSV")
			rec.Subscriptions = append(rec.Subscriptions, state.SubscriptionRecord{
				ObjRef: kube.RefOf(s), Channel: channel, Source: source, InstalledCSV: csv,
			})
			op, err := b.olmOperator(ctx, s)
			if err != nil {
				return err
			}
			if op != nil {
				rec.Operators = append(rec.Operators, *op)
			}
		}
		for _, k := range []struct {
			gvk  schema.GroupVersionKind
			into *[]kube.ObjRef
		}{
			{ClusterServiceVersionGVK, &rec.CSVs}, {InstallPlanGVK, &rec.InstallPlans}, {OperatorGroupGVK, &rec.OperatorGroups},
		} {
			objs, err := kube.List(ctx, b.c, k.gvk, ns)
			if err != nil {
				return err
			}
			for i := range objs {
				*k.into = append(*k.into, kube.RefOf(&objs[i]))
				if k.gvk == ClusterServiceVersionGVK {
					if rec.CSVPhases == nil {
						rec.CSVPhases = make(map[string]string)
					}
					rec.CSVPhases[objs[i].GetName()], _, _ = unstructured.NestedString(objs[i].Object, "status", "phase")
				}
			}
		}
		var deployments appsv1.DeploymentList
		if err := b.c.List(ctx, &deployments, client.InNamespace(ns), client.HasLabels{olmOwnerLabel}); err != nil {
			return fmt.Errorf("list the Deployments of %s: %w", ns, err)
		}
		for i := range deployments.Items {
			d := &deployments.Items[i]
			rec.Deployments = append(rec.Deployments, kube.ObjRef{
				APIVersion: "apps/v1", Kind: "Deployment", Namespace: d.Namespace, Name: d.Name, UID: d.UID,
			})
		}
		leftovers, err := b.operatorLeftovers(ctx, ns, rec.Deployments)
		if err != nil {
			return err
		}
		rec.Leftovers = leftovers
		if len(rec.Subscriptions)+len(rec.CSVs)+len(rec.InstallPlans)+len(rec.OperatorGroups)+len(rec.Deployments)+
			len(rec.Leftovers)+len(rec.Operators) > 0 {
			b.s.Ledger.OLM = append(b.s.Ledger.OLM, rec)
		}
	}
	return nil
}

// olmOperator returns the cluster-scoped Operator object OLM made for the
// Subscription sub, named <package>.<namespace>, or nil when there is none.
func (b *builder) olmOperator(ctx context.Context, sub *unstructured.Unstructured) (*kube.ObjRef, error) {
	pkg, _, _ := unstructured.NestedString(sub.Object, "spec", "name")
	if pkg == "" {
		return nil, nil //nolint:nilnil // a Subscription without a package has no Operator.
	}
	op, err := kube.Get(ctx, b.c, OperatorGVK, "", pkg+"."+sub.GetNamespace())
	if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
		return nil, nil //nolint:nilnil // none.
	}
	if err != nil {
		return nil, fmt.Errorf("read the OLM Operator %s.%s: %w", pkg, sub.GetNamespace(), err)
	}
	ref := kube.RefOf(op)
	return &ref, nil
}

// apiServices records the APIServices served from namespaces the v1
// releases render, e.g. OLM's package server in everest-olm.
func (b *builder) apiServices(ctx context.Context) error {
	rendered := make(map[string]bool)
	for _, ns := range b.manifest[kindNamespace] {
		rendered[ns.Name] = true
	}
	objs, err := kube.List(ctx, b.c, APIServiceGVK, "")
	if err != nil {
		return err
	}
	for i := range objs {
		ns, _, _ := unstructured.NestedString(objs[i].Object, "spec", "service", "namespace")
		if ns != "" && rendered[ns] {
			b.s.Ledger.APIServices = append(b.s.Ledger.APIServices, kube.RefOf(&objs[i]))
		}
	}
	return nil
}

// PVC labels of the Percona operators' clusters.
const (
	instanceLabel  = "app.kubernetes.io/instance"
	pgClusterLabel = "postgres-operator.crunchydata.com/cluster"
)

// perconaCRs records each database's Percona custom resource, its
// volumes, and the finalizers of its backups.
func (b *builder) perconaCRs(ctx context.Context) error {
	pvcs := make(map[string][]corev1.PersistentVolumeClaim)
	for _, ns := range b.in.Inventory.DBNamespaces {
		var l corev1.PersistentVolumeClaimList
		if err := b.c.List(ctx, &l, client.InNamespace(ns)); err != nil {
			return fmt.Errorf("list the PersistentVolumeClaims of %s: %w", ns, err)
		}
		pvcs[ns] = l.Items
	}
	for i := range b.in.Inventory.Databases {
		db := &b.in.Inventory.Databases[i]
		if db.Percona == nil || db.Percona.Object == nil {
			continue
		}
		rec := state.PerconaCRRecord{ObjRef: kube.RefOf(db.Percona.Object), Engine: string(db.Engine)}
		for _, p := range pvcs[db.Namespace] {
			if p.Labels[instanceLabel] == db.Name || p.Labels[pgClusterLabel] == db.Name {
				rec.PVCs = append(rec.PVCs, p.UID)
			}
		}
		slices.Sort(rec.PVCs)
		b.s.Ledger.PerconaCRs = append(b.s.Ledger.PerconaCRs, rec)
	}
	for _, e := range inventory.Engines() {
		for _, gvk := range PerconaOperationKinds(e) {
			for _, ns := range b.in.Inventory.DBNamespaces {
				objs, err := kube.List(ctx, b.c, gvk, ns)
				if err != nil {
					return err
				}
				for j := range objs {
					b.finalized(&objs[j], kube.RefOf(&objs[j]), strings.HasSuffix(gvk.Kind, "Backup"))
				}
			}
		}
	}
	return nil
}

// ownedKinds are the kinds the survey looks for v1 owner references on.
// switch's owner audit looks at every kind; these are those v1 puts them
// on.
func ownedKinds() []schema.GroupVersionKind {
	kinds := []schema.GroupVersionKind{
		{Version: "v1", Kind: "Secret"},
		{Version: "v1", Kind: "ConfigMap"},
		{Version: "v1", Kind: "Service"},
		{Version: "v1", Kind: "PersistentVolumeClaim"},
		{Group: "batch", Version: "v1", Kind: "Job"},
	}
	for _, e := range inventory.Engines() {
		if gvk, ok := e.PerconaGVK(); ok {
			kinds = append(kinds, gvk)
		}
		kinds = append(kinds, PerconaOperationKinds(e)...)
	}
	return kinds
}

// owned records the objects of the DB and system namespaces whose owner
// references name a v1 kind.
func (b *builder) owned(ctx context.Context) error {
	namespaces := append([]string{b.in.SystemNamespace}, b.in.Inventory.DBNamespaces...)
	for _, ns := range slices.Compact(slices.Sorted(slices.Values(namespaces))) {
		for _, gvk := range ownedKinds() {
			objs, err := listMeta(ctx, b.c, gvk, ns)
			if err != nil {
				return err
			}
			for _, o := range objs {
				var refs []metav1.OwnerReference
				for _, r := range o.GetOwnerReferences() {
					if gv, err := schema.ParseGroupVersion(r.APIVersion); err == nil && IsV1Group(gv.Group) {
						refs = append(refs, r)
					}
				}
				if len(refs) > 0 {
					b.s.Owned = append(b.s.Owned, state.OwnerRefRecord{Object: o.ref, OwnerRefs: refs})
				}
			}
		}
	}
	slices.SortFunc(b.s.Owned, func(a, c state.OwnerRefRecord) int { return compareRefs(a.Object, c.Object) })
	return nil
}

type metaObject struct {
	metav1.Object

	ref kube.ObjRef
}

// listMeta lists the objects of gvk in namespace, metadata only for the
// built-in kinds, so that no Secret's data is read.
func listMeta(ctx context.Context, c client.Reader, gvk schema.GroupVersionKind, namespace string) ([]metaObject, error) {
	if gvk.Group != "" && gvk.Group != "batch" {
		objs, err := kube.List(ctx, c, gvk, namespace)
		if err != nil {
			return nil, err
		}
		out := make([]metaObject, len(objs))
		for i := range objs {
			out[i] = metaObject{Object: &objs[i], ref: kube.RefOf(&objs[i])}
		}
		return out, nil
	}
	l := &metav1.PartialObjectMetadataList{}
	l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := c.List(ctx, l, client.InNamespace(namespace)); err != nil {
		if kube.IsNoKind(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list %s in %s: %w", gvk.Kind, namespace, err)
	}
	out := make([]metaObject, len(l.Items))
	for i := range l.Items {
		m := &l.Items[i]
		out[i] = metaObject{Object: m, ref: kube.ObjRef{
			APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind, Namespace: m.Namespace, Name: m.Name, UID: m.UID,
		}}
	}
	return out, nil
}

func compareRefs(a, b kube.ObjRef) int {
	return cmp.Or(
		cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.APIVersion, b.APIVersion), cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(a.Name, b.Name),
	)
}

func sortRefs(refs []kube.ObjRef) {
	slices.SortFunc(refs, compareRefs)
}

// operatorLeftovers returns what the operators OLM runs in ns, whose
// Deployments are deployments, created there at run time: the Leases a pod
// of theirs holds, and the PXC operator's webhook certificate Secret.
func (b *builder) operatorLeftovers(ctx context.Context, ns string, deployments []kube.ObjRef) ([]kube.ObjRef, error) {
	if len(deployments) == 0 {
		return nil, nil
	}
	var leases coordinationv1.LeaseList
	if err := b.c.List(ctx, &leases, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list the Leases of %s: %w", ns, err)
	}
	var out []kube.ObjRef
	for i := range leases.Items {
		l := &leases.Items[i]
		if l.Spec.HolderIdentity == nil || !slices.ContainsFunc(deployments, func(d kube.ObjRef) bool {
			// A leader's identity is its pod's name, then "_" and a UUID.
			return strings.HasPrefix(*l.Spec.HolderIdentity, d.Name+"-")
		}) {
			continue
		}
		out = append(out, kube.ObjRef{APIVersion: "coordination.k8s.io/v1", Kind: "Lease", Namespace: ns, Name: l.Name, UID: l.UID})
	}
	if !slices.ContainsFunc(deployments, func(d kube.ObjRef) bool { return d.Name == pxcOperatorDeployment }) {
		return out, nil
	}
	var s corev1.Secret
	err := b.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: pxcWebhookSecret}, &s)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return nil, fmt.Errorf("get Secret %s/%s: %w", ns, pxcWebhookSecret, err)
	case len(s.OwnerReferences) == 0:
		out = append(out, kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: ns, Name: s.Name, UID: s.UID})
	}
	return out, nil
}

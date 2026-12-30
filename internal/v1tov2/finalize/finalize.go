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

// Package finalize removes what is left of v1 once every database runs
// under v2: the finalizers and owner references of its objects, its
// objects, deleted with orphan propagation so that nothing they own is
// garbage collected, its CRDs and, on request, OLM's CRDs. Then it checks
// the databases are unchanged, and deletes the export of v1 the tool kept
// in the cluster.
package finalize

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

// Step IDs, in the scope finalize. Those that change something are the
// ledger's, which lists their actions.
const (
	StepStripFinalizers     = ledger.StepStripFinalizers
	StepDeleteObjects       = ledger.StepDeleteV1Objects
	StepDeleteLeftovers     = ledger.StepDeleteV1Leftovers
	StepDeleteCRDs          = ledger.StepDeleteV1CRDs
	StepRemoveOLMCRDs       = ledger.StepRemoveOLMCRDs
	StepRemoveV1Platform    = ledger.StepRemoveV1Platform
	StepVerify              = "verify"
	StepRemoveV1Credentials = ledger.StepRemoveV1Credentials
	StepCleanup             = ledger.StepCleanup
)

// Defaults of Options.
const (
	DefaultTimeout = 5 * time.Minute
	DefaultPoll    = 3 * time.Second
)

// v1Groups are the API groups of v1's CRDs.
//
//nolint:gochecknoglobals // a constant list.
var v1Groups = []string{"everest.percona.com", "enginefeatures.everest.percona.com"}

// olmGroup is the API group of OLM's CRDs.
const olmGroup = "operators.coreos.com"

// crdGVK is the kind of a CRD.
//
//nolint:gochecknoglobals // a constant.
var crdGVK = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"}

// Options are how finalize runs.
type Options struct {
	SystemNamespace string
	// DropUnadopted deletes the DatabaseClusters that have no Instance,
	// leaving their clusters running unmanaged.
	DropUnadopted bool
	// RemoveOLMCRDs deletes OLM's CRDs, when v1 installed OLM.
	RemoveOLMCRDs bool
	// OLMInstalledByV1 is whether v1 installed OLM, as the lockfile says.
	OLMInstalledByV1 bool
	// OLMOperators are the OLM Operator objects the ledger records for
	// v1's Subscriptions: OLM's own bookkeeping, which --remove-olm-crds
	// deletes rather than refuses over.
	OLMOperators []kube.ObjRef
	// KeepExport keeps the export of v1 and the ledger in the cluster.
	KeepExport bool
	// Timeout bounds each wait for objects to go; Poll is its interval.
	Timeout time.Duration
	Poll    time.Duration
	// ReadyTimeout bounds the wait for each Instance to be Ready, at verify.
	ReadyTimeout time.Duration
}

func (o Options) withDefaults() Options {
	o.Timeout = cmp.Or(o.Timeout, DefaultTimeout)
	o.Poll = cmp.Or(o.Poll, DefaultPoll)
	o.ReadyTimeout = cmp.Or(o.ReadyTimeout, DefaultTimeout)
	return o
}

// Database is a v1 DatabaseCluster, as finalize found it.
type Database struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Engine    string `json:"engine"`
	// Reason says why the database isn't adopted, if it isn't.
	Reason string `json:"reason,omitempty"`
}

// Key returns namespace/name.
func (d Database) Key() string { return d.Namespace + "/" + d.Name }

// Readiness is whether v1 can be removed: every DatabaseCluster must have
// an Instance that controls its Percona cluster and is Ready.
type Readiness struct {
	// Adopted are the databases whose Instance controls the cluster and is
	// Ready.
	Adopted []Database `json:"adopted,omitempty"`
	// Unadopted are the databases that have no Instance:
	// --drop-unadopted leaves them running unmanaged.
	Unadopted []Database `json:"unadopted,omitempty"`
	// NotReady are the databases whose Instance doesn't control the
	// cluster, or isn't Ready: finalize never runs with those.
	NotReady []Database `json:"notReady,omitempty"`
}

// Check returns whether v1 can be removed, as the DatabaseClusters in the
// cluster and their Instances say, and an error that wraps
// report.ErrPrecondition when it can't with o.
func Check(ctx context.Context, c client.Reader, o Options) (*Readiness, error) {
	dcs, err := kube.List(ctx, c, inventory.DatabaseClusterGVK(), "")
	if err != nil {
		return nil, err
	}
	r := &Readiness{}
	for i := range dcs {
		dc := &dcs[i]
		engine, _, _ := unstructured.NestedString(dc.Object, "spec", "engine", "type")
		d := Database{Namespace: dc.GetNamespace(), Name: dc.GetName(), Engine: engine}
		adopted, reason, err := adoptedState(ctx, c, d)
		if err != nil {
			return nil, err
		}
		switch {
		case adopted:
			r.Adopted = append(r.Adopted, d)
		case reason == "":
			d.Reason = "it has no Instance"
			r.Unadopted = append(r.Unadopted, d)
		default:
			d.Reason = reason
			r.NotReady = append(r.NotReady, d)
		}
	}
	var refusals []string
	if len(r.NotReady) > 0 {
		refusals = append(refusals, "these databases aren't adopted yet: "+list(r.NotReady)+
			". Run adopt for them, and wait until their Instance is Ready",
		)
	}
	if len(r.Unadopted) > 0 && !o.DropUnadopted {
		refusals = append(refusals, "these databases have no Instance: "+list(r.Unadopted)+
			". Adopt them, or pass --drop-unadopted to leave their clusters running without OpenEverest",
		)
	}
	if o.RemoveOLMCRDs {
		if !o.OLMInstalledByV1 {
			refusals = append(refusals, "--remove-olm-crds: v1 didn't install OLM, so its CRDs aren't v1's to remove")
		} else if left, err := olmObjects(ctx, c, o.OLMOperators); err != nil {
			return nil, err
		} else if len(left) > 0 {
			refusals = append(refusals, "--remove-olm-crds: OLM objects remain, which something else uses: "+strings.Join(left, ", "))
		}
	}
	if len(refusals) > 0 {
		return r, fmt.Errorf("%w: finalize can't remove v1: %s", report.ErrPrecondition, strings.Join(refusals, "; "))
	}
	return r, nil
}

func list(dbs []Database) string {
	parts := make([]string, 0, len(dbs))
	for _, d := range dbs {
		parts = append(parts, d.Key()+" ("+d.Reason+")")
	}
	return strings.Join(parts, ", ")
}

// adoptedState reports whether the database d is adopted: its Instance
// controls its Percona cluster and is Ready. When it isn't, reason says
// why, and is empty when d has no Instance.
func adoptedState(ctx context.Context, c client.Reader, d Database) (bool, string, error) {
	in, err := kube.Get(ctx, c, oecorev1.GroupVersion.WithKind("Instance"), d.Namespace, d.Name)
	if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("read the Instance %s: %w", d.Key(), err)
	}
	gvk, ok := inventory.Engine(d.Engine).PerconaGVK()
	if !ok {
		return false, fmt.Sprintf("unknown engine %q", d.Engine), nil
	}
	cr, err := kube.Get(ctx, c, gvk, d.Namespace, d.Name)
	if apierrors.IsNotFound(err) {
		return false, "its " + gvk.Kind + " is gone", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("read the %s %s: %w", gvk.Kind, d.Key(), err)
	}
	if owner := metav1.GetControllerOf(cr); owner == nil || owner.UID != in.GetUID() {
		return false, "its Instance doesn't control its " + gvk.Kind, nil
	}
	if !instanceReady(in) {
		if inventory.CollectorFailing(cr) {
			return false, "its Instance isn't Ready: " + inventory.CollectorHint(d.Name), nil
		}
		return false, "its Instance isn't Ready", nil
	}
	return true, "", nil
}

func instanceReady(in *unstructured.Unstructured) bool {
	var status oecorev1.InstanceStatus
	raw, _, _ := unstructured.NestedMap(in.Object, "status")
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &status); err != nil {
		return false
	}
	return meta.IsStatusConditionTrue(status.Conditions, oecorev1.ConditionReady)
}

// crd is a CRD, as finalize needs it.
type crd struct {
	obj *unstructured.Unstructured
	gvk schema.GroupVersionKind
}

// crds returns the CRDs of groups, by name.
func crds(ctx context.Context, c client.Reader, groups ...string) ([]crd, error) {
	all, err := kube.List(ctx, c, crdGVK, "")
	if err != nil {
		return nil, err
	}
	var out []crd
	for i := range all {
		u := &all[i]
		group, _, _ := unstructured.NestedString(u.Object, "spec", "group")
		if !slices.Contains(groups, group) {
			continue
		}
		kind, _, _ := unstructured.NestedString(u.Object, "spec", "names", "kind")
		out = append(out, crd{obj: u, gvk: schema.GroupVersionKind{Group: group, Version: servedVersion(u), Kind: kind}})
	}
	slices.SortFunc(out, func(a, b crd) int { return strings.Compare(a.obj.GetName(), b.obj.GetName()) })
	return out, nil
}

// servedVersion returns the storage version of a CRD, or the first one
// it serves.
func servedVersion(u *unstructured.Unstructured) string {
	versions, _, _ := unstructured.NestedSlice(u.Object, "spec", "versions")
	first := ""
	for _, v := range versions {
		m, _ := v.(map[string]any)
		name, _ := m["name"].(string)
		if storage, _ := m["storage"].(bool); storage {
			return name
		}
		if served, _ := m["served"].(bool); served && first == "" {
			first = name
		}
	}
	return first
}

// objects returns every object of the CRDs cs, in every namespace.
func objects(ctx context.Context, c client.Reader, cs []crd) ([]unstructured.Unstructured, error) {
	var out []unstructured.Unstructured
	for _, d := range cs {
		l, err := kube.List(ctx, c, d.gvk, "")
		if err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	return out, nil
}

// olmObjects names the objects of OLM's CRDs, but those of v1's, by UID.
func olmObjects(ctx context.Context, c client.Reader, v1s []kube.ObjRef) ([]string, error) {
	cs, err := crds(ctx, c, olmGroup)
	if err != nil {
		return nil, err
	}
	objs, err := objects(ctx, c, cs)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(objs))
	for i := range objs {
		if slices.ContainsFunc(v1s, func(r kube.ObjRef) bool { return r.UID == objs[i].GetUID() }) {
			continue
		}
		names = append(names, describe(&objs[i]))
	}
	return names, nil
}

// describe names obj in messages: Kind namespace/name.
func describe(obj *unstructured.Unstructured) string {
	if obj.GetNamespace() == "" {
		return obj.GetKind() + " " + obj.GetName()
	}
	return obj.GetKind() + " " + obj.GetNamespace() + "/" + obj.GetName()
}

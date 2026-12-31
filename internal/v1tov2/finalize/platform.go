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
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// v1Removal is what removeV1Platform removes from one object: the object
// itself, or labels and annotations, whose values it tests are unchanged.
type v1Removal struct {
	obj    *unstructured.Unstructured
	record state.V1Removal
}

// removeV1Platform removes what is left of v1 outside its kinds, once its
// CRDs are gone: its platform Secrets and ConfigMaps in the system
// namespace, which v2 has under its own names (names.V1Platform); v1's
// marker on each namespace that carries v2's, app.kubernetes.io/managed-
// by=everest, by which v1 found its DB namespaces; and the system
// namespace's contract.SwitchedAnnotation, which core's guards against
// running next to v1 only read while v1's CRDs exist. common.OriginLabel
// stays: telemetry reports it. Each removal is recorded in the ledger
// first.
func (f *finalizer) removeV1Platform(ctx context.Context, sc *steps.Context) error {
	removals, err := f.v1Removals(ctx, sc)
	if err != nil {
		return err
	}
	if err := writeAhead(ctx, sc, func(l *state.Ledger) {
		for _, r := range removals {
			l.AddV1Removal(r.record)
		}
	}); err != nil {
		return err
	}
	for _, r := range removals {
		if err := f.remove(ctx, sc, r); err != nil {
			return err
		}
	}
	return nil
}

// v1Removals returns what removeV1Platform removes, as the cluster has it.
func (f *finalizer) v1Removals(ctx context.Context, sc *steps.Context) ([]v1Removal, error) {
	var out []v1Removal
	for _, kind := range []string{"Secret", "ConfigMap"} {
		for _, name := range names.V1Platform(kind) {
			u, err := kube.Get(ctx, sc.Client, schema.GroupVersionKind{Version: "v1", Kind: kind}, f.opts.SystemNamespace, name)
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read %s %s/%s: %w", kind, f.opts.SystemNamespace, name, err)
			}
			out = append(out, v1Removal{obj: u, record: state.V1Removal{Object: kube.RefOf(u), Deleted: true}})
		}
	}
	namespaces := &corev1.NamespaceList{}
	if err := sc.Client.List(ctx, namespaces, client.MatchingLabels{
		inventory.DBNamespaceLabel: inventory.DBNamespaceLabelValue, common.ManagedNamespaceLabel: common.ManagedNamespaceValue,
	}); err != nil {
		return nil, fmt.Errorf("list the DB namespaces: %w", err)
	}
	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		out = append(out, v1Removal{obj: namespaceObject(ns), record: state.V1Removal{
			Object: kube.RefOf(namespaceObject(ns)),
			Labels: map[string]string{inventory.DBNamespaceLabel: inventory.DBNamespaceLabelValue},
		}})
	}
	sys := &corev1.Namespace{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Name: f.opts.SystemNamespace}, sys); err != nil {
		return nil, fmt.Errorf("read the namespace %s: %w", f.opts.SystemNamespace, err)
	}
	if v, ok := sys.Annotations[contract.SwitchedAnnotation]; ok {
		out = append(out, v1Removal{obj: namespaceObject(sys), record: state.V1Removal{
			Object: kube.RefOf(namespaceObject(sys)), Annotations: map[string]string{contract.SwitchedAnnotation: v},
		}})
	}
	return out, nil
}

// namespaceObject returns ns as an unstructured object.
func namespaceObject(ns *corev1.Namespace) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("v1")
	u.SetKind("Namespace")
	u.SetName(ns.Name)
	u.SetUID(ns.UID)
	u.SetLabels(ns.Labels)
	u.SetAnnotations(ns.Annotations)
	return u
}

// remove removes r, unless the object changed since v1Removals read it.
func (f *finalizer) remove(ctx context.Context, sc *steps.Context, r v1Removal) error {
	if r.record.Deleted {
		uid := r.obj.GetUID()
		err := sc.Client.Delete(ctx, r.obj, client.Preconditions{UID: &uid})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("delete %s: %w", describe(r.obj), err)
		}
		sc.Out.Actionf("delete %s: v1's, which v2 has under its own name", describe(r.obj))
		f.res.Deleted = append(f.res.Deleted, describe(r.obj))
		return nil
	}
	ops := []jsonOp{{Op: opTest, Path: pathUID, Value: string(r.obj.GetUID())}}
	var removed []string
	for _, k := range slices.Sorted(maps.Keys(r.record.Labels)) {
		path := "/metadata/labels/" + pointerEscape(k)
		ops = append(ops, jsonOp{Op: opTest, Path: path, Value: r.record.Labels[k]}, jsonOp{Op: opRemove, Path: path})
		removed = append(removed, "the label "+k)
	}
	for _, k := range slices.Sorted(maps.Keys(r.record.Annotations)) {
		path := "/metadata/annotations/" + pointerEscape(k)
		ops = append(ops, jsonOp{Op: opTest, Path: path, Value: r.record.Annotations[k]}, jsonOp{Op: opRemove, Path: path})
		removed = append(removed, "the annotation "+k)
	}
	if err := patch(ctx, sc.Client, r.obj, ops); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("remove %s from %s: %w", strings.Join(removed, " and "), describe(r.obj), err)
	}
	sc.Out.Actionf("remove %s from %s: v1's", strings.Join(removed, " and "), describe(r.obj))
	f.res.Unmarked = append(f.res.Unmarked, describe(r.obj))
	return nil
}

// v1PlatformRemains returns what removeV1Platform removes that remains.
func (f *finalizer) v1PlatformRemains(ctx context.Context, sc *steps.Context) ([]string, error) {
	removals, err := f.v1Removals(ctx, sc)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(removals))
	for _, r := range removals {
		switch {
		case r.record.Deleted:
			out = append(out, describe(r.obj)+" remains")
		case len(r.record.Labels) > 0:
			out = append(out, describe(r.obj)+" still has v1's label "+inventory.DBNamespaceLabel+"="+inventory.DBNamespaceLabelValue)
		default:
			out = append(out, describe(r.obj)+" still has "+contract.SwitchedAnnotation)
		}
	}
	return out, nil
}

// pointerEscape escapes key for a JSON pointer (RFC 6901).
func pointerEscape(key string) string {
	return strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
}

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

package rollback

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/pkg/common"
)

// platformNames are the platform objects of v1's server that switch may
// create or replace in the system namespace.
var platformNames = []string{"everest-accounts", "everest-jwt", "everest-blocklist", "everest-rbac", "everest-settings"} //nolint:gochecknoglobals // a constant list.

// Helm's ownership metadata, which a release checks before it takes an
// object that exists.
const (
	helmReleaseNameAnnotation      = "meta.helm.sh/release-name"
	helmReleaseNamespaceAnnotation = "meta.helm.sh/release-namespace"
	managedByLabel                 = "app.kubernetes.io/managed-by"
)

// serverSet are the fields of metadata the API server sets.
var serverSet = []string{"uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "selfLink", "deletionTimestamp", "deletionGracePeriodSeconds"} //nolint:gochecknoglobals // a constant list.

// cleanObject returns a copy of u without what the API server sets.
func cleanObject(u *unstructured.Unstructured) *unstructured.Unstructured {
	c := u.DeepCopy()
	for _, f := range serverSet {
		unstructured.RemoveNestedField(c.Object, "metadata", f)
	}
	unstructured.RemoveNestedField(c.Object, "status")
	return c
}

// contentFields are the fields that hold the content of a Secret or a
// ConfigMap.
var contentFields = []string{"data", "stringData", "binaryData"} //nolint:gochecknoglobals // a constant list.

// restorePlatform replaces the platform objects of the system namespace,
// which switch replaced with v2's, with the exported v1 ones, metadata
// included, and deletes those switch created that v1 didn't have.
func (r *rollback) restorePlatform(ctx context.Context, sc *steps.Context) error {
	exported := make(map[string]bool)
	for _, exp := range r.o.Export.Platform {
		want := cleanObject(exp)
		if want.GetNamespace() == "" {
			want.SetNamespace(r.o.SystemNamespace)
		}
		exported[want.GetKind()+"/"+want.GetName()] = true
		if err := upsertPlatform(ctx, sc, want); err != nil {
			return err
		}
	}
	for _, kind := range []string{kindSecret, kindConfigMap} {
		for _, name := range platformNames {
			if exported[kind+"/"+name] {
				continue
			}
			u, err := kube.Get(ctx, sc.Client, schemaV1(kind), r.o.SystemNamespace, name)
			if err != nil {
				if ignoreGone(err) == nil {
					continue
				}
				return fmt.Errorf("read %s %s/%s: %w", kind, r.o.SystemNamespace, name, err)
			}
			if !isOurs(u) {
				continue
			}
			uid := u.GetUID()
			if err := sc.Client.Delete(ctx, u, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
				return fmt.Errorf("delete %s: %w", kube.RefOf(u), err)
			}
			sc.Out.Actionf("delete %s: switch created it, v1 had none", kube.RefOf(u))
		}
	}
	return nil
}

// upsertPlatform makes the object want is as it is: its content, labels
// and annotations.
func upsertPlatform(ctx context.Context, sc *steps.Context, want *unstructured.Unstructured) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		live, err := kube.Get(ctx, sc.Client, want.GroupVersionKind(), want.GetNamespace(), want.GetName())
		if apierrors.IsNotFound(err) {
			if err := sc.Client.Create(ctx, want.DeepCopy()); err != nil {
				return fmt.Errorf("create %s %s/%s: %w", want.GetKind(), want.GetNamespace(), want.GetName(), err)
			}
			sc.Out.Actionf("create %s %s/%s from the export", want.GetKind(), want.GetNamespace(), want.GetName())
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %s %s/%s: %w", want.GetKind(), want.GetNamespace(), want.GetName(), err)
		}
		if t, _, _ := unstructured.NestedString(want.Object, "type"); t != "" {
			if lt, _, _ := unstructured.NestedString(live.Object, "type"); lt != "" && lt != t {
				return fmt.Errorf("%s is of type %s, v1's was of type %s: delete it, then run rollback again", kube.RefOf(live), lt, t)
			}
		}
		next := live.DeepCopy()
		next.SetLabels(want.GetLabels())
		next.SetAnnotations(want.GetAnnotations())
		for _, f := range contentFields {
			if v, ok := want.Object[f]; ok {
				next.Object[f] = v
			} else {
				delete(next.Object, f)
			}
		}
		if equality.Semantic.DeepEqual(live.Object, next.Object) {
			return nil
		}
		if err := sc.Client.Update(ctx, next); err != nil {
			return err //nolint:wrapcheck // RetryOnConflict tells conflicts by their type.
		}
		sc.Out.Actionf("restore %s from the export", kube.RefOf(live))
		return nil
	})
}

// removePins restores each init image switch pinned to its value before
// the pin, which usually means removing it, and removes the pin's
// annotation. No operator runs at this point, and v1's renders the same
// image, so nothing rolls.
func (r *rollback) removePins(ctx context.Context, sc *steps.Context) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	for _, pin := range l.Pins {
		u, ok, err := getRecorded(ctx, sc, pin.Object)
		if err != nil || !ok {
			return err
		}
		ops := []map[string]any{testUID(u.GetUID())}
		path := pointer(pin.Field)
		cur, found, err := unstructured.NestedFieldNoCopy(u.Object, path...)
		if err != nil {
			return fmt.Errorf("read %s of %s: %w", pin.Field, pin.Object, err)
		}
		switch {
		case pin.Previous == "" && found:
			ops = append(ops, removeOp(pin.Field))
		case pin.Previous != "" && cur != pin.Previous:
			ops = append(ops, addOp(pin.Field, pin.Previous))
		}
		if _, ok := u.GetAnnotations()[state.InitImagePinAnnotation]; ok {
			ops = append(ops, removeOp("/metadata/annotations/"+escapePointer(state.InitImagePinAnnotation)))
		}
		if len(ops) == 1 {
			continue
		}
		if err := jsonPatch(ctx, sc, u, ops); err != nil {
			return err
		}
		if pin.Previous == "" {
			sc.Out.Actionf("remove the pin %s=%s from %s", pin.Field, pin.Image, pin.Object)
		} else {
			sc.Out.Actionf("set %s of %s back to %s", pin.Field, pin.Object, pin.Previous)
		}
	}
	return nil
}

// getRecorded returns the object ref names, and false when it is gone or
// another object has its name now: the step then has nothing to do with
// it.
func getRecorded(ctx context.Context, sc *steps.Context, ref kube.ObjRef) (*unstructured.Unstructured, bool, error) {
	u, err := kube.Get(ctx, sc.Client, ref.GroupVersionKind(), ref.Namespace, ref.Name)
	if err != nil {
		if ignoreGone(err) == nil {
			sc.Out.Actionf("skip %s: gone", ref)
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read %s: %w", ref, err)
	}
	if ref.UID != "" && u.GetUID() != ref.UID {
		sc.Out.Actionf("skip %s: another object has its name now (uid %s)", ref, u.GetUID())
		return nil, false, nil
	}
	return u, true, nil
}

// JSON patch operations.
func patchOp(op, path string, value any) map[string]any {
	m := map[string]any{"op": op, "path": path}
	if value != nil {
		m["value"] = value
	}
	return m
}

func testUID(uid types.UID) map[string]any { return patchOp("test", "/metadata/uid", string(uid)) }

func addOp(path string, value any) map[string]any { return patchOp("add", path, value) }

func removeOp(path string) map[string]any { return patchOp("remove", path, nil) }

// jsonPatch applies ops to u.
func jsonPatch(ctx context.Context, sc *steps.Context, u *unstructured.Unstructured, ops []map[string]any) error {
	b, err := json.Marshal(ops)
	if err != nil {
		return fmt.Errorf("encode patch: %w", err)
	}
	if err := sc.Client.Patch(ctx, u, client.RawPatch(types.JSONPatchType, b)); err != nil {
		return fmt.Errorf("patch %s: %w", kube.RefOf(u), err)
	}
	return nil
}

// pointer splits a JSON pointer into its unescaped tokens.
func pointer(p string) []string {
	tokens := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, t := range tokens {
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return tokens
}

func escapePointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

// restoreOwnership puts back the owner references and the finalizers
// switch removed from v1's objects, and removes the labels and the v2
// annotations it added to the credentials Secrets.
func (r *rollback) restoreOwnership(ctx context.Context, sc *steps.Context) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	for _, rec := range l.StrippedOwnerRefs {
		if err := restoreOwnerRefs(ctx, sc, rec); err != nil {
			return err
		}
	}
	for _, rec := range l.StrippedFinalizers {
		if err := restoreFinalizers(ctx, sc, rec); err != nil {
			return err
		}
	}
	for _, rec := range l.AddedLabels {
		if err := removeAdded(ctx, sc, rec); err != nil {
			return err
		}
	}
	return nil
}

// restoreFinalizers adds back the finalizers of rec, unless the object is
// being deleted.
func restoreFinalizers(ctx context.Context, sc *steps.Context, rec state.FinalizerRecord) error {
	return update(ctx, sc, rec.Object, func(u *unstructured.Unstructured) (string, error) {
		if u.GetDeletionTimestamp() != nil {
			return "", nil
		}
		have := u.GetFinalizers()
		var added []string
		for _, f := range rec.Finalizers {
			if !slices.Contains(have, f) {
				have = append(have, f)
				added = append(added, f)
			}
		}
		if len(added) == 0 {
			return "", nil
		}
		u.SetFinalizers(have)
		return "add the finalizers " + strings.Join(added, ", "), nil
	})
}

// removeAdded removes the labels of rec that still have the value switch
// gave them, and the annotations v2 counts the users of a Secret with.
func removeAdded(ctx context.Context, sc *steps.Context, rec state.LabelRecord) error {
	return update(ctx, sc, rec.Object, func(u *unstructured.Unstructured) (string, error) {
		labels, annotations := u.GetLabels(), u.GetAnnotations()
		var removed []string
		for _, k := range slices.Sorted(maps.Keys(rec.Labels)) {
			if v, ok := labels[k]; ok && v == rec.Labels[k] {
				delete(labels, k)
				removed = append(removed, k)
			}
		}
		for _, k := range []string{common.AttachedStoragesAnnotation, common.AttachedDestinationsAnnotation} {
			if _, ok := annotations[k]; ok {
				delete(annotations, k)
				removed = append(removed, k)
			}
		}
		if len(removed) == 0 {
			return "", nil
		}
		u.SetLabels(labels)
		u.SetAnnotations(annotations)
		return "remove what v2 added: " + strings.Join(removed, ", "), nil
	})
}

// restoreOwnerRefs adds back the owner references of rec whose owner still
// exists.
func restoreOwnerRefs(ctx context.Context, sc *steps.Context, rec state.OwnerRefRecord) error {
	var missing []metav1.OwnerReference
	return update(ctx, sc, rec.Object, func(u *unstructured.Unstructured) (string, error) {
		have := u.GetOwnerReferences()
		var added []string
		for _, ref := range rec.OwnerRefs {
			if slices.ContainsFunc(have, func(h metav1.OwnerReference) bool { return h.UID == ref.UID }) {
				continue
			}
			exists, err := ownerExists(ctx, sc, u.GetNamespace(), ref)
			if err != nil {
				return "", err
			}
			if !exists {
				if !slices.ContainsFunc(missing, func(m metav1.OwnerReference) bool { return m.UID == ref.UID }) {
					missing = append(missing, ref)
					sc.Out.Actionf("skip the owner %s %s of %s: gone", ref.Kind, ref.Name, rec.Object)
				}
				continue
			}
			if isController(ref) && slices.ContainsFunc(have, isController) {
				sc.Out.Actionf("skip the owner %s %s of %s: another controller owns it now", ref.Kind, ref.Name, rec.Object)
				continue
			}
			have = append(have, ref)
			added = append(added, ref.Kind+" "+ref.Name)
		}
		if len(added) == 0 {
			return "", nil
		}
		u.SetOwnerReferences(have)
		return "add the owner references " + strings.Join(added, ", "), nil
	})
}

func isController(ref metav1.OwnerReference) bool {
	return ref.Controller != nil && *ref.Controller
}

// ownerExists reports whether the owner ref names exists, the same object.
func ownerExists(ctx context.Context, sc *steps.Context, namespace string, ref metav1.OwnerReference) (bool, error) {
	gvk := schemaFromRef(ref)
	u, err := kube.Get(ctx, sc.Client, gvk, namespace, ref.Name)
	if err != nil {
		if ignoreGone(err) == nil {
			return false, nil
		}
		return false, fmt.Errorf("read the owner %s %s: %w", ref.Kind, ref.Name, err)
	}
	return u.GetUID() == ref.UID, nil
}

// update applies mutate to the object ref names, if it is still that
// object, and writes it with an optimistic lock, retrying on conflicts.
// mutate returns what it changed, "" for nothing.
func update(ctx context.Context, sc *steps.Context, ref kube.ObjRef, mutate func(*unstructured.Unstructured) (string, error)) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		u, ok, err := getRecorded(ctx, sc, ref)
		if err != nil || !ok {
			return err
		}
		base := u.DeepCopy()
		did, err := mutate(u)
		if err != nil || did == "" {
			return err
		}
		if err := sc.Client.Patch(ctx, u, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
			if apierrors.IsConflict(err) {
				return err //nolint:wrapcheck // RetryOnConflict tells conflicts by their type.
			}
			return fmt.Errorf("patch %s: %w", ref, err)
		}
		sc.Out.Actionf("%s: %s", ref, did)
		return nil
	})
}

// restoreHelmOwnership gives the exported Helm ownership metadata back to
// the namespaces: switch removed it when it took the v1 releases apart,
// and v1 finds its DB namespaces by the label app.kubernetes.io/managed-by.
func (r *rollback) restoreHelmOwnership(ctx context.Context, sc *steps.Context) error {
	for _, exp := range r.o.Export.Namespaces {
		ref := kube.ObjRef{APIVersion: "v1", Kind: "Namespace", Name: exp.GetName()}
		err := update(ctx, sc, ref, func(u *unstructured.Unstructured) (string, error) {
			labels, annotations := u.GetLabels(), u.GetAnnotations()
			if labels == nil {
				labels = make(map[string]string)
			}
			if annotations == nil {
				annotations = make(map[string]string)
			}
			var set []string
			if v, ok := exp.GetLabels()[managedByLabel]; ok && labels[managedByLabel] != v {
				labels[managedByLabel] = v
				set = append(set, managedByLabel+"="+v)
			}
			for _, k := range []string{helmReleaseNameAnnotation, helmReleaseNamespaceAnnotation} {
				if v, ok := exp.GetAnnotations()[k]; ok && annotations[k] != v {
					annotations[k] = v
					set = append(set, k+"="+v)
				}
			}
			if len(set) == 0 {
				return "", nil
			}
			u.SetLabels(labels)
			u.SetAnnotations(annotations)
			return "set " + strings.Join(set, ", "), nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

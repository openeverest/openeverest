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
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// platformNames returns the platform objects of v1's server in the
// system namespace, which switch leaves as they are.
func platformNames() []string {
	return append(names.V1Platform(kindSecret), names.V1Platform(kindConfigMap)...)
}

// v2PlatformNames returns the platform objects of v2's server in the
// system namespace, of kind, which switch creates from v1's or v2 creates
// when it starts.
func v2PlatformNames(kind string) []string {
	return names.V2Platform(kind)
}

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

// resourcePolicyAnnotation is the annotation switch sets on the platform
// objects it keeps, for Helm not to delete them.
const resourcePolicyAnnotation = "helm.sh/resource-policy"

// handedOverMetadata are the labels and annotations switch changes on the
// platform objects it keeps.
var (
	handedOverAnnotations = []string{helmReleaseNameAnnotation, helmReleaseNamespaceAnnotation, resourcePolicyAnnotation} //nolint:gochecknoglobals // a constant list.
	handedOverLabels      = []string{managedByLabel}                                                                      //nolint:gochecknoglobals // a constant list.
)

// restorePlatform gives the platform objects of the system namespace back
// to v1, and deletes v2's. Switch left v1's accounts, JWT key, revoked
// sessions, settings and RBAC policy as they were, so restoring them from
// the export changes nothing unless something changed them since; it
// handed the server's certificate Secret over in place, removing only
// Helm's ownership, which is restored: its data stays. A v1 object that
// is gone is created again from the export. v2's platform objects, those
// switch created and those v2 created since switch started, under v2's
// names, are deleted, and so are the objects of v1's names switch
// created that v1 didn't have. The server's Service, which switch handed
// over to v2, gets v1's labels and annotations back.
func (r *rollback) restorePlatform(ctx context.Context, sc *steps.Context) error {
	exported := make(map[string]bool)
	for _, exp := range r.o.Export.Platform {
		want := r.exportedPlatform(exp)
		exported[want.GetKind()+"/"+want.GetName()] = true
		if err := upsertPlatform(ctx, sc, want); err != nil {
			return err
		}
	}
	for _, kind := range []string{kindSecret, kindConfigMap} {
		for _, name := range platformNames() {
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
	if err := r.deleteV2Platform(ctx, sc); err != nil {
		return err
	}
	return r.restoreServices(ctx, sc)
}

// deleteV2Platform deletes v2's platform objects of the system namespace
// that switch created, or that v2 created since switch started: v2's
// chart keeps its JWT key and settings when uninstalled, and the server
// writes its revoked sessions at run time.
func (r *rollback) deleteV2Platform(ctx context.Context, sc *steps.Context) error {
	for _, kind := range []string{kindSecret, kindConfigMap} {
		for _, name := range v2PlatformNames(kind) {
			u, err := kube.Get(ctx, sc.Client, schemaV1(kind), r.o.SystemNamespace, name)
			if err != nil {
				if ignoreGone(err) == nil {
					continue
				}
				return fmt.Errorf("read %s %s/%s: %w", kind, r.o.SystemNamespace, name, err)
			}
			var why string
			switch {
			case isOurs(u):
				why = "switch created it from v1's"
			case !r.o.SwitchStarted.IsZero() && !u.GetCreationTimestamp().Time.Before(r.o.SwitchStarted.Truncate(time.Second)):
				why = "v2 created it"
			default:
				continue
			}
			uid := u.GetUID()
			if err := sc.Client.Delete(ctx, u, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
				return fmt.Errorf("delete %s: %w", kube.RefOf(u), err)
			}
			sc.Out.Actionf("delete %s: %s", kube.RefOf(u), why)
		}
	}
	return nil
}

// restoreServices gives the Services of the system namespace that switch
// handed over to v2's controller in place, the server's, v1's labels,
// annotations, selector and target ports back from the export, so that
// they select v1's server again and v2's controller, gone with the core
// release by now, no longer would. Switch removed Helm's and the GitOps
// controllers' marks, and v1's reinstall, which adopts them, sets the
// labels its chart renders but leaves the others; it merges its selector
// into the live one, which would keep a key of v2's.
func (r *rollback) restoreServices(ctx context.Context, sc *steps.Context) error {
	for _, exp := range r.o.Export.Services {
		if exp.GetNamespace() != r.o.SystemNamespace {
			continue
		}
		ref := kube.RefOf(exp)
		live, _, err := lookupRecorded(ctx, sc, ref)
		if err != nil {
			return err
		}
		if live == nil {
			continue // remove-v1-release deleted it: v1's reinstall creates it
		}
		if err := update(ctx, sc, ref, serviceMutation(exp)); err != nil {
			return err
		}
	}
	return nil
}

// serviceMutation sets the labels, annotations and selector of the
// exported Service exp, and the target port of each of its ports, by
// port number. The rest is the live Service's: its cluster IP and node
// ports are those it always had.
func serviceMutation(exp *unstructured.Unstructured) mutation {
	meta := metadataMutation(exp)
	return func(u *unstructured.Unstructured) (string, error) {
		var did []string
		if d, err := meta(u); err != nil || d != "" {
			if err != nil {
				return "", err
			}
			did = append(did, d)
		}
		want, _, err := unstructured.NestedStringMap(exp.Object, "spec", "selector")
		if err != nil {
			return "", fmt.Errorf("read the selector of the exported %s: %w", kube.RefOf(exp), err)
		}
		have, _, err := unstructured.NestedStringMap(u.Object, "spec", "selector")
		if err != nil {
			return "", fmt.Errorf("read the selector of %s: %w", kube.RefOf(u), err)
		}
		if !maps.Equal(have, want) {
			if len(want) == 0 {
				unstructured.RemoveNestedField(u.Object, "spec", "selector")
			} else if err := unstructured.SetNestedStringMap(u.Object, want, "spec", "selector"); err != nil {
				return "", fmt.Errorf("set the selector of %s: %w", kube.RefOf(u), err)
			}
			did = append(did, "select v1's server")
		}
		changed, err := restoreTargetPorts(u, exp)
		if err != nil {
			return "", err
		}
		if changed {
			did = append(did, "restore v1's target ports")
		}
		return strings.Join(did, ", "), nil
	}
}

// portNumber returns the number v, a port of an object decoded from JSON,
// is: an int64 or, decoded by encoding/json, a float64.
func portNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

// restoreTargetPorts sets the target port of each port of u that exp has,
// by port number, to exp's, and reports whether it changed one.
func restoreTargetPorts(u, exp *unstructured.Unstructured) (bool, error) {
	wantPorts, _, err := unstructured.NestedSlice(exp.Object, "spec", "ports")
	if err != nil {
		return false, fmt.Errorf("read the ports of the exported %s: %w", kube.RefOf(exp), err)
	}
	target := make(map[int64]any, len(wantPorts))
	for _, p := range wantPorts {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		if n, ok := portNumber(m["port"]); ok {
			target[n] = m["targetPort"]
		}
	}
	ports, _, err := unstructured.NestedSlice(u.Object, "spec", "ports")
	if err != nil {
		return false, fmt.Errorf("read the ports of %s: %w", kube.RefOf(u), err)
	}
	changed := false
	for _, p := range ports {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		n, ok := portNumber(m["port"])
		if !ok {
			continue
		}
		want, ok := target[n]
		if !ok || equality.Semantic.DeepEqual(m["targetPort"], want) {
			continue
		}
		if want == nil {
			delete(m, "targetPort")
		} else {
			m["targetPort"] = want
		}
		changed = true
	}
	if !changed {
		return false, nil
	}
	if err := unstructured.SetNestedSlice(u.Object, ports, "spec", "ports"); err != nil {
		return false, fmt.Errorf("set the ports of %s: %w", kube.RefOf(u), err)
	}
	return true, nil
}

// metadataMutation sets the labels and annotations of the exported object
// exp.
func metadataMutation(exp *unstructured.Unstructured) mutation {
	return func(u *unstructured.Unstructured) (string, error) {
		if maps.Equal(u.GetLabels(), exp.GetLabels()) && maps.Equal(u.GetAnnotations(), exp.GetAnnotations()) {
			return "", nil
		}
		u.SetLabels(exp.GetLabels())
		u.SetAnnotations(exp.GetAnnotations())
		return "restore v1's labels and annotations", nil
	}
}

func (r *rollback) exportedPlatform(exp *unstructured.Unstructured) *unstructured.Unstructured {
	want := cleanObject(exp)
	if want.GetNamespace() == "" {
		want.SetNamespace(r.o.SystemNamespace)
	}
	return want
}

// restoresWhole reports whether restore-platform restores live whole from
// the export, or only the metadata switch changed.
func restoresWhole(live *unstructured.Unstructured) bool {
	return live.GetKind() == kindConfigMap || isOurs(live)
}

// platformRestored returns live as restore-platform makes it from want.
func platformRestored(live, want *unstructured.Unstructured) *unstructured.Unstructured {
	next := live.DeepCopy()
	if restoresWhole(live) {
		next.SetLabels(want.GetLabels())
		next.SetAnnotations(want.GetAnnotations())
		for _, f := range contentFields {
			if v, ok := want.Object[f]; ok {
				next.Object[f] = v
			} else {
				delete(next.Object, f)
			}
		}
		return next
	}
	next.SetLabels(withKeys(live.GetLabels(), want.GetLabels(), handedOverLabels))
	next.SetAnnotations(withKeys(live.GetAnnotations(), want.GetAnnotations(), handedOverAnnotations))
	return next
}

// withKeys returns have with the keys of from as they are in from, absent
// when they are absent from it.
func withKeys(have, from map[string]string, keys []string) map[string]string {
	out := maps.Clone(have)
	for _, k := range keys {
		if v, ok := from[k]; ok {
			if out == nil {
				out = make(map[string]string)
			}
			out[k] = v
		} else {
			delete(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// upsertPlatform creates the object want, or restores it as
// platformRestored says.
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
		if t, _, _ := unstructured.NestedString(want.Object, "type"); t != "" && restoresWhole(live) {
			if lt, _, _ := unstructured.NestedString(live.Object, "type"); lt != "" && lt != t {
				return fmt.Errorf("%s is of type %s, v1's was of type %s: delete it, then run rollback again", kube.RefOf(live), lt, t)
			}
		}
		next := platformRestored(live, want)
		if equality.Semantic.DeepEqual(live.Object, next.Object) {
			return nil
		}
		if err := sc.Client.Update(ctx, next); err != nil {
			return err //nolint:wrapcheck // RetryOnConflict tells conflicts by their type.
		}
		if restoresWhole(live) {
			sc.Out.Actionf("restore %s from the export", kube.RefOf(live))
		} else {
			sc.Out.Actionf("give %s back to v1's release, keeping its data", kube.RefOf(live))
		}
		return nil
	})
}

// platformNotRestored returns, for verify, the platform objects of the
// export that aren't as restore-platform makes them.
func (r *rollback) platformNotRestored(ctx context.Context, sc *steps.Context) ([]string, error) {
	var out []string
	for _, exp := range r.o.Export.Platform {
		want := r.exportedPlatform(exp)
		live, err := kube.Get(ctx, sc.Client, want.GroupVersionKind(), want.GetNamespace(), want.GetName())
		if apierrors.IsNotFound(err) {
			out = append(out, fmt.Sprintf("%s %s/%s is missing", want.GetKind(), want.GetNamespace(), want.GetName()))
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s %s/%s: %w", want.GetKind(), want.GetNamespace(), want.GetName(), err)
		}
		if !equality.Semantic.DeepEqual(live.Object, platformRestored(live, want).Object) {
			out = append(out, kube.RefOf(live).String()+" isn't as v1 had it")
		}
	}
	return out, nil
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
		ops, err := pinOps(u, pin)
		if err != nil || len(ops) == 1 {
			return err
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

// pinOps returns the JSON patch that removes pin from u: a test of its UID
// and nothing else when the pin is removed already. Removing a field the
// pin added also removes the objects it leaves empty, e.g.
// spec.initContainer of a PXC cluster: the pin's server-side apply created
// them.
func pinOps(u *unstructured.Unstructured, pin state.PinRecord) ([]map[string]any, error) {
	ops := []map[string]any{testUID(u.GetUID())}
	path := pointer(pin.Field)
	cur, found, err := unstructured.NestedFieldNoCopy(u.Object, path...)
	if err != nil {
		return nil, fmt.Errorf("read %s of %s: %w", pin.Field, pin.Object, err)
	}
	switch {
	case pin.Previous == "" && found:
		// The outermost parent below spec that holds nothing else.
		remove := len(path)
		for remove > 2 {
			parent, _, _ := unstructured.NestedMap(u.Object, path[:remove-1]...)
			if len(parent) != 1 {
				break
			}
			remove--
		}
		ops = append(ops, removeOp(joinPointer(path[:remove])))
	case pin.Previous != "" && cur != pin.Previous:
		ops = append(ops, addOp(pin.Field, pin.Previous))
	}
	if _, ok := u.GetAnnotations()[state.InitImagePinAnnotation]; ok {
		ops = append(ops, removeOp("/metadata/annotations/"+escapePointer(state.InitImagePinAnnotation)))
	}
	return ops, nil
}

// pinManagers returns the field managers of v2's providers that still own
// the field of pin in u.
func pinManagers(u *unstructured.Unstructured, pin state.PinRecord) []string {
	var out []string
	for _, mf := range u.GetManagedFields() {
		if !strings.HasPrefix(mf.Manager, "provider-") || mf.FieldsV1 == nil {
			continue
		}
		var fields map[string]any
		if err := json.Unmarshal(mf.FieldsV1.GetRawBytes(), &fields); err != nil {
			continue
		}
		owned := true
		for _, t := range pointer(pin.Field) {
			next, ok := fields["f:"+t].(map[string]any)
			if !ok {
				owned = false
				break
			}
			fields = next
		}
		if owned {
			out = append(out, mf.Manager)
		}
	}
	return out
}

// getRecorded returns the object ref names, and false when it is gone or
// another object has its name now: the step then has nothing to do with
// it.
func getRecorded(ctx context.Context, sc *steps.Context, ref kube.ObjRef) (*unstructured.Unstructured, bool, error) {
	u, why, err := lookupRecorded(ctx, sc, ref)
	if why != "" {
		sc.Out.Actionf("skip %s: %s", ref, why)
	}
	return u, u != nil, err
}

// lookupRecorded returns the object ref names, or why there is none.
func lookupRecorded(ctx context.Context, sc *steps.Context, ref kube.ObjRef) (*unstructured.Unstructured, string, error) {
	u, err := kube.Get(ctx, sc.Client, ref.GroupVersionKind(), ref.Namespace, ref.Name)
	if err != nil {
		if ignoreGone(err) == nil {
			return nil, "gone", nil
		}
		return nil, "", fmt.Errorf("read %s: %w", ref, err)
	}
	if ref.UID != "" && u.GetUID() != ref.UID {
		return nil, fmt.Sprintf("another object has its name now (uid %s)", u.GetUID()), nil
	}
	return u, "", nil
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

// joinPointer joins unescaped tokens into a JSON pointer.
func joinPointer(tokens []string) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString("/" + escapePointer(t))
	}
	return b.String()
}

func escapePointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

// restoreOwnership puts back the owner references and the finalizers
// switch removed from v1's objects, removes the labels and the v2
// annotations it added to the credentials Secrets, and puts back the
// marks adopt removed from the Percona operators' backups.
func (r *rollback) restoreOwnership(ctx context.Context, sc *steps.Context) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	for _, rec := range l.StrippedOwnerRefs {
		if err := update(ctx, sc, rec.Object, ownerRefsMutation(ctx, sc, rec, sc.Out.Actionf)); err != nil {
			return err
		}
	}
	for _, rec := range l.StrippedFinalizers {
		if err := update(ctx, sc, rec.Object, finalizersMutation(rec)); err != nil {
			return err
		}
	}
	for _, rec := range l.AddedLabels {
		if err := update(ctx, sc, rec.Object, addedMutation(rec)); err != nil {
			return err
		}
	}
	for _, rec := range l.RemovedMarks {
		if err := update(ctx, sc, rec.Object, marksMutation(rec)); err != nil {
			return err
		}
	}
	return nil
}

// mutation changes an object, and returns what it changed, "" for
// nothing.
type mutation func(*unstructured.Unstructured) (string, error)

// finalizersMutation adds back the finalizers of rec, unless the object is
// being deleted. They go first: they were there before switch, and any
// other is one an operator added since, e.g. PSMDB's release lock on a
// backup.
func finalizersMutation(rec state.FinalizerRecord) mutation {
	return func(u *unstructured.Unstructured) (string, error) {
		if u.GetDeletionTimestamp() != nil {
			return "", nil
		}
		have := u.GetFinalizers()
		var added []string
		for _, f := range rec.Finalizers {
			if !slices.Contains(have, f) {
				added = append(added, f)
			}
		}
		if len(added) == 0 {
			return "", nil
		}
		u.SetFinalizers(append(slices.Clone(added), have...))
		return "add the finalizers " + strings.Join(added, ", "), nil
	}
}

// addedMutation removes the labels of rec that still have the value switch
// gave them, and the annotations v2 counts the users of a Secret with.
func addedMutation(rec state.LabelRecord) mutation {
	return func(u *unstructured.Unstructured) (string, error) {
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
	}
}

// marksMutation puts back the marks adopt removed from a backup of a
// Percona operator, for v1 to find it as it was: the labels that are
// gone, and generateName and schedulerName when unset.
func marksMutation(rec state.MarkRecord) mutation {
	return func(u *unstructured.Unstructured) (string, error) {
		labels := u.GetLabels()
		var added []string
		for _, k := range slices.Sorted(maps.Keys(rec.Labels)) {
			if _, ok := labels[k]; ok {
				continue
			}
			if labels == nil {
				labels = make(map[string]string)
			}
			labels[k] = rec.Labels[k]
			added = append(added, "the label "+k)
		}
		if rec.GenerateName != "" && u.GetGenerateName() == "" {
			u.SetGenerateName(rec.GenerateName)
			added = append(added, "generateName")
		}
		if have, _, _ := unstructured.NestedString(u.Object, "schedulerName"); rec.SchedulerName != "" && have == "" {
			if err := unstructured.SetNestedField(u.Object, rec.SchedulerName, "schedulerName"); err != nil {
				return "", err
			}
			added = append(added, "schedulerName")
		}
		if len(added) == 0 {
			return "", nil
		}
		u.SetLabels(labels)
		return "put back " + strings.Join(added, ", "), nil
	}
}

// ownerRefsMutation adds back the owner references of rec whose owner
// still exists, telling the others once to skipped.
func ownerRefsMutation(ctx context.Context, sc *steps.Context, rec state.OwnerRefRecord, skipped func(format string, args ...any)) mutation {
	var missing []metav1.OwnerReference
	return func(u *unstructured.Unstructured) (string, error) {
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
					skipped("skip the owner %s %s of %s: gone", ref.Kind, ref.Name, rec.Object)
				}
				continue
			}
			if isController(ref) && slices.ContainsFunc(have, isController) {
				skipped("skip the owner %s %s of %s: another controller owns it now", ref.Kind, ref.Name, rec.Object)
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
	}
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
func update(ctx context.Context, sc *steps.Context, ref kube.ObjRef, mutate mutation) error {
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
		ref := kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: exp.GetName()}
		err := update(ctx, sc, ref, helmOwnershipMutation(exp))
		if err != nil {
			return err
		}
	}
	return nil
}

// helmOwnershipMutation sets the Helm ownership metadata of the exported
// namespace exp, and removes the marks switch gave it that v1 didn't
// have: contract.SwitchedAnnotation, common.OriginLabel and v2's DB
// namespace marker, common.ManagedNamespaceLabel.
func helmOwnershipMutation(exp *unstructured.Unstructured) mutation {
	return func(u *unstructured.Unstructured) (string, error) {
		labels, annotations := u.GetLabels(), u.GetAnnotations()
		if labels == nil {
			labels = make(map[string]string)
		}
		if annotations == nil {
			annotations = make(map[string]string)
		}
		var set []string
		if _, ok := annotations[contract.SwitchedAnnotation]; ok {
			delete(annotations, contract.SwitchedAnnotation)
			set = append(set, "no "+contract.SwitchedAnnotation)
		}
		for _, k := range []string{common.OriginLabel, common.ManagedNamespaceLabel} {
			if _, had := exp.GetLabels()[k]; had {
				continue
			}
			if _, ok := labels[k]; ok {
				delete(labels, k)
				set = append(set, "no "+k)
			}
		}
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
	}
}

// pinsNotRemoved returns, for verify, the pins still there, or whose field
// a provider still owns.
func pinsNotRemoved(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]string, error) {
	var diffs []string
	for _, pin := range l.Pins {
		u, _, err := lookupRecorded(ctx, sc, pin.Object)
		if err != nil {
			return nil, err
		}
		if u == nil {
			continue
		}
		ops, err := pinOps(u, pin)
		if err != nil {
			return nil, err
		}
		if len(ops) > 1 {
			diffs = append(diffs, fmt.Sprintf("%s: the pin %s=%s is still there", pin.Object, pin.Field, pin.Image))
		}
		if m := pinManagers(u, pin); len(m) > 0 {
			diffs = append(diffs, fmt.Sprintf("%s: %s still owns %s", pin.Object, strings.Join(m, ", "), pin.Field))
		}
	}
	return diffs, nil
}

// notRestored returns, for verify, what the restore steps would still
// change: an error if anything, wrapping report.ErrVerification.
func (r *rollback) notRestored(ctx context.Context, sc *steps.Context, l *state.Ledger) error {
	var diffs []string
	pending := func(ref kube.ObjRef, m mutation) error {
		u, _, err := lookupRecorded(ctx, sc, ref)
		if err != nil || u == nil {
			return err
		}
		did, err := m(u)
		if did != "" {
			diffs = append(diffs, ref.String()+": would "+did)
		}
		return err
	}
	quiet := func(string, ...any) {}
	pins, err := pinsNotRemoved(ctx, sc, l)
	if err != nil {
		return err
	}
	diffs = append(diffs, pins...)
	for _, rec := range l.StrippedOwnerRefs {
		if err := pending(rec.Object, ownerRefsMutation(ctx, sc, rec, quiet)); err != nil {
			return err
		}
	}
	for _, rec := range l.StrippedFinalizers {
		if err := pending(rec.Object, finalizersMutation(rec)); err != nil {
			return err
		}
	}
	for _, rec := range l.AddedLabels {
		if err := pending(rec.Object, addedMutation(rec)); err != nil {
			return err
		}
	}
	for _, rec := range l.RemovedMarks {
		if err := pending(rec.Object, marksMutation(rec)); err != nil {
			return err
		}
	}
	for _, exp := range r.o.Export.Namespaces {
		if err := pending(kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: exp.GetName()}, helmOwnershipMutation(exp)); err != nil {
			return err
		}
	}
	platform, err := r.platformNotRestored(ctx, sc)
	if err != nil {
		return err
	}
	diffs = append(diffs, platform...)
	if len(diffs) > 0 {
		return fmt.Errorf("%w: what switch changed isn't all restored: %s", report.ErrVerification, strings.Join(diffs, "; "))
	}
	return nil
}

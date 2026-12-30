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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// v2GroupSuffix ends the API groups of v2's CRDs; v1's are
// everest.percona.com and the Percona operators'.
const v2GroupSuffix = ".openeverest.io"

// crdGVK is the kind of a CustomResourceDefinition.
var crdGVK = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"} //nolint:gochecknoglobals // a constant.

// DefaultCRDFreezeTimeout bounds how long deleteV2CRDs tries to prove
// the freeze of a CRD it deletes.
const DefaultCRDFreezeTimeout = time.Minute

// freezeRule is the validation rule that freezes a CRD rollback is
// about to delete: it rejects every create and update of its objects,
// so that none appears between the last count of its objects and its
// deletion. Deletes are not validated, so objects can still be deleted.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var freezeRule = map[string]any{"rule": "false", "message": freezeMessage}

// freezeMessage is the message of freezeRule.
const freezeMessage = "OpenEverest's v1-to-v2 migration is rolling back to v1, which deletes this CRD of v2: its objects can't be created or changed"

// v2CRDs returns the CRDs of v2's API groups, those created at or after
// since only when since is set, but those already being deleted.
func v2CRDs(ctx context.Context, c client.Reader, since time.Time) ([]unstructured.Unstructured, error) {
	crds, err := kube.List(ctx, c, crdGVK, "")
	if err != nil {
		return nil, err
	}
	out := make([]unstructured.Unstructured, 0, len(crds))
	for i := range crds {
		crd := &crds[i]
		group, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
		if !strings.HasSuffix(group, v2GroupSuffix) || crd.GetDeletionTimestamp() != nil ||
			(!since.IsZero() && crd.GetCreationTimestamp().Time.Before(since.Truncate(time.Second))) {
			continue
		}
		out = append(out, *crd)
	}
	return out, nil
}

// listVersion returns the version of crd to list its objects at: its
// storage version when served, else another served one. A CRD with no
// storage version, or that serves no version, is an error.
func listVersion(crd *unstructured.Unstructured) (map[string]any, error) {
	versions, _, _ := unstructured.NestedSlice(crd.Object, "spec", "versions")
	var storage string
	var served map[string]any
	for _, v := range versions {
		m, _ := v.(map[string]any)
		isStorage, _ := m["storage"].(bool)
		isServed, _ := m["served"].(bool)
		if isStorage {
			storage, _ = m["name"].(string)
		}
		if isServed && (served == nil || isStorage) {
			served = m
		}
	}
	switch {
	case storage == "":
		return nil, fmt.Errorf("the CRD %s has no storage version, so its objects can't be counted", crd.GetName())
	case served == nil:
		return nil, fmt.Errorf("the CRD %s serves no version, so its objects can't be counted: serve its version %s again, then run rollback again", crd.GetName(), storage)
	}
	return served, nil
}

// crdObjectList returns the objects of crd, in every namespace. It fails
// closed: a CRD it can't list the objects of, as it has no storage
// version, serves no version or its kind isn't served yet, is an error,
// never an empty list.
func crdObjectList(ctx context.Context, c client.Reader, crd *unstructured.Unstructured) ([]unstructured.Unstructured, error) {
	v, err := listVersion(crd)
	if err != nil {
		return nil, err
	}
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(crdKind(crd, v).GroupVersion().WithKind(crdKind(crd, v).Kind + "List"))
	if err := c.List(ctx, l); err != nil {
		return nil, fmt.Errorf("list the objects of the CRD %s, so as to count them: %w", crd.GetName(), err)
	}
	return l.Items, nil
}

// crdKind returns the kind of crd at its version v.
func crdKind(crd *unstructured.Unstructured, v map[string]any) schema.GroupVersionKind {
	group, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
	kind, _, _ := unstructured.NestedString(crd.Object, "spec", "names", "kind")
	name, _ := v["name"].(string)
	return schema.GroupVersionKind{Group: group, Version: name, Kind: kind}
}

// deleteV2CRDs deletes v2's CRDs, created since switch started, once
// they hold no object. Left behind, they would break v1's next upgrade:
// v1's chart refuses to upgrade while a CRD labelled as Everest's has no
// version label, as v2's have none. It counts each CRD's objects, freezes
// those that hold none so that none can be created, proves the freeze
// holds, counts again and deletes. A CRD that holds objects is an error
// naming it, and is left unfrozen, so that its objects' finalizers can
// still be removed; one whose objects can't be counted is an error too.
func (r *rollback) deleteV2CRDs(ctx context.Context, sc *steps.Context) error {
	if r.o.SwitchStarted.IsZero() {
		return nil
	}
	crds, err := v2CRDs(ctx, sc.Client, r.o.SwitchStarted)
	if err != nil {
		return err
	}
	var held []string
	var heldCRDs, empty []*unstructured.Unstructured
	for i := range crds {
		crd := &crds[i]
		items, err := crdObjectList(ctx, sc.Client, crd)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			held = append(held, fmt.Sprintf("%s (%d)", crd.GetName(), len(items)))
			heldCRDs = append(heldCRDs, crd)
			continue
		}
		if err := freezeCRD(ctx, sc, crd); err != nil {
			return err
		}
		empty = append(empty, crd)
	}
	for _, crd := range empty {
		if err := r.proveFrozen(ctx, sc, crd); err != nil {
			return err
		}
	}
	for _, crd := range empty {
		n, err := deleteIfEmpty(ctx, sc, crd)
		if err != nil {
			return err
		}
		if n > 0 {
			held = append(held, fmt.Sprintf("%s (%d)", crd.GetName(), n))
			heldCRDs = append(heldCRDs, crd)
		}
	}
	if len(held) == 0 {
		return nil
	}
	for _, crd := range heldCRDs {
		if err := unfreezeCRD(ctx, sc, crd); err != nil {
			return err
		}
	}
	return fmt.Errorf("v2's CRDs still hold objects: %s. v1's next upgrade fails while they exist: "+
		"delete those objects, then run rollback again", strings.Join(held, ", "),
	)
}

// deleteIfEmpty counts the objects of crd again, and deletes it when it
// holds none. It returns how many it holds.
func deleteIfEmpty(ctx context.Context, sc *steps.Context, crd *unstructured.Unstructured) (int, error) {
	items, err := crdObjectList(ctx, sc.Client, crd)
	if err != nil || len(items) > 0 {
		return len(items), err
	}
	uid := crd.GetUID()
	if err := sc.Client.Delete(ctx, crd, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
		return 0, fmt.Errorf("delete the CRD %s: %w", crd.GetName(), err)
	}
	sc.Out.Actionf("delete the CRD %s: v2's, and empty", crd.GetName())
	return 0, nil
}

// proveFrozen sends dry-run creates of an object of crd until the API
// server has rejected freezeProbes in a row with freezeRule's message, or
// fails after CRDFreezeTimeout: a load balancer may send each to another
// API server, which may not have seen the freeze yet.
func (r *rollback) proveFrozen(ctx context.Context, sc *steps.Context, crd *unstructured.Unstructured) error {
	v, err := listVersion(crd)
	if err != nil {
		return err
	}
	probe := freezeProbe(crd, v, r.o.SystemNamespace)
	timeout := time.NewTimer(r.o.crdFreezeTimeout())
	defer timeout.Stop()
	rejected := 0
	var last error
	for {
		err := sc.Client.Create(ctx, probe.DeepCopy(), client.DryRunAll)
		switch {
		case err == nil:
			rejected, last = 0, errors.New("a dry-run create passed")
		case apierrors.IsInvalid(err) && strings.Contains(err.Error(), freezeMessage):
			rejected++
		default:
			rejected, last = 0, err
		}
		if rejected == freezeProbes {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return fmt.Errorf("the freeze of the CRD %s doesn't hold after %s, so it isn't deleted: the last dry-run create of %s: %w",
				crd.GetName(), r.o.crdFreezeTimeout(), probe.GetKind(), last,
			)
		case <-time.After(freezeProbeInterval):
		}
	}
}

// freezeProbes is how many dry-run creates in a row the API server must
// reject to prove a freeze, freezeProbeInterval the time between them.
const (
	freezeProbes        = 3
	freezeProbeInterval = 250 * time.Millisecond
)

// freezeProbe returns an object of crd's version v, in namespace when
// namespaced, with what its schema requires, so that schema validation
// doesn't stop the API server before it checks freezeRule: it skips
// validation rules once a value is missing, of the wrong type or not
// among an enum's.
func freezeProbe(crd *unstructured.Unstructured, v map[string]any, namespace string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: make(map[string]any)}
	root, _, _ := unstructured.NestedMap(v, "schema", "openAPIV3Schema")
	if m, ok := sampleValue(root).(map[string]any); ok {
		u.Object = m
	}
	u.SetGroupVersionKind(crdKind(crd, v))
	u.SetName("openeverest-v1-to-v2-freeze-probe")
	if scope, _, _ := unstructured.NestedString(crd.Object, "spec", "scope"); scope == "Namespaced" {
		u.SetNamespace(namespace)
	}
	return u
}

// sampleValue returns a value of the type of the schema s, with the
// properties it requires, the first of its enum if any.
func sampleValue(s map[string]any) any {
	if enum, _ := s["enum"].([]any); len(enum) > 0 {
		return enum[0]
	}
	if s["x-kubernetes-int-or-string"] == true {
		return int64(0)
	}
	switch s["type"] {
	case "object":
		out := make(map[string]any)
		props, _ := s["properties"].(map[string]any)
		required, _ := s["required"].([]any)
		for _, r := range required {
			name, _ := r.(string)
			if name == "metadata" || name == "apiVersion" || name == "kind" {
				continue
			}
			p, _ := props[name].(map[string]any)
			out[name] = sampleValue(p)
		}
		return out
	case "array":
		return []any{}
	case "string":
		return "x"
	case "integer":
		// A value out of range, or not matching a pattern, doesn't stop
		// the validation rules.
		return int64(0)
	case "number":
		return float64(0)
	case "boolean":
		return false
	}
	return make(map[string]any)
}

// freezeCRD adds freezeRule to every version of crd that lacks it, with
// a JSON patch that tests the CRD's UID and the versions' names, so that
// the API server's own updates of the CRD's status don't conflict with
// it.
func freezeCRD(ctx context.Context, sc *steps.Context, crd *unstructured.Unstructured) error {
	versions, _, _ := unstructured.NestedSlice(crd.Object, "spec", "versions")
	ops := []map[string]any{testUID(crd.GetUID())}
	for i, v := range versions {
		m, _ := v.(map[string]any)
		if _, ok, _ := unstructured.NestedMap(m, "schema", "openAPIV3Schema"); !ok {
			return fmt.Errorf("freeze the CRD %s: its version %v has no schema", crd.GetName(), m["name"])
		}
		rules, ok, _ := unstructured.NestedSlice(m, "schema", "openAPIV3Schema", "x-kubernetes-validations")
		if frozen(rules) {
			continue
		}
		path := fmt.Sprintf("/spec/versions/%d/schema/openAPIV3Schema/x-kubernetes-validations", i)
		ops = append(ops, patchOp("test", fmt.Sprintf("/spec/versions/%d/name", i), m["name"]))
		if ok {
			ops = append(ops, addOp(path+"/-", freezeRule))
		} else {
			ops = append(ops, addOp(path, []any{freezeRule}))
		}
	}
	if len(ops) == 1 {
		return nil
	}
	if err := jsonPatch(ctx, sc, crd, ops); err != nil {
		return fmt.Errorf("freeze the CRD %s, so that no object is created before it is deleted: %w", crd.GetName(), err)
	}
	sc.Out.Actionf("freeze the CRD %s: no object of it can be created until it is deleted", crd.GetName())
	return nil
}

// unfreezeCRD removes freezeRule from every version of crd that has it,
// with a JSON patch that tests the CRD's UID and the rule.
func unfreezeCRD(ctx context.Context, sc *steps.Context, crd *unstructured.Unstructured) error {
	versions, _, _ := unstructured.NestedSlice(crd.Object, "spec", "versions")
	ops := []map[string]any{testUID(crd.GetUID())}
	for i, v := range versions {
		m, _ := v.(map[string]any)
		rules, _, _ := unstructured.NestedSlice(m, "schema", "openAPIV3Schema", "x-kubernetes-validations")
		// From the last, so that each index holds once the ones after it
		// are removed.
		for j, rule := range slices.Backward(rules) {
			if !frozen([]any{rule}) {
				continue
			}
			path := fmt.Sprintf("/spec/versions/%d/schema/openAPIV3Schema/x-kubernetes-validations/%d", i, j)
			ops = append(ops, patchOp("test", path, rule), removeOp(path))
		}
	}
	if len(ops) == 1 {
		return nil
	}
	if err := jsonPatch(ctx, sc, crd, ops); err != nil {
		return fmt.Errorf("unfreeze the CRD %s, which still holds objects: %w", crd.GetName(), err)
	}
	sc.Out.Actionf("unfreeze the CRD %s: it still holds objects, which can be changed and deleted again", crd.GetName())
	return nil
}

// frozen reports whether rules hold freezeRule.
func frozen(rules []any) bool {
	for _, r := range rules {
		m, _ := r.(map[string]any)
		if m["rule"] == freezeRule["rule"] && m["message"] == freezeRule["message"] {
			return true
		}
	}
	return false
}

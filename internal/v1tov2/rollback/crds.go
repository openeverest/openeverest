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
	"fmt"
	"strings"
	"time"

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

// DefaultCRDFreezeSettle is how long deleteV2CRDs waits, after it froze
// the CRDs it deletes, for every API server to enforce the freeze.
const DefaultCRDFreezeSettle = 5 * time.Second

// freezeRule is the validation rule that freezes a CRD rollback is
// about to delete: it rejects every create and update of its objects,
// so that none appears between the last count of its objects and its
// deletion. Deletes are not validated, so objects can still be deleted.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var freezeRule = map[string]any{
	"rule":    "false",
	"message": "OpenEverest's v1-to-v2 migration is rolling back to v1, which deletes this CRD of v2: its objects can't be created or changed",
}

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

// crdObjectList returns the objects of crd, in every namespace. It fails
// closed: a CRD it can't list the objects of, as it has no storage
// version, serves no version or its kind isn't served yet, is an error,
// never an empty list.
func crdObjectList(ctx context.Context, c client.Reader, crd *unstructured.Unstructured) ([]unstructured.Unstructured, error) {
	group, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
	kind, _, _ := unstructured.NestedString(crd.Object, "spec", "names", "kind")
	versions, _, _ := unstructured.NestedSlice(crd.Object, "spec", "versions")
	storage, served := "", ""
	for _, v := range versions {
		m, _ := v.(map[string]any)
		name, _ := m["name"].(string)
		isStorage, _ := m["storage"].(bool)
		isServed, _ := m["served"].(bool)
		if isStorage {
			storage = name
		}
		if isServed && (served == "" || isStorage) {
			served = name
		}
	}
	switch {
	case storage == "":
		return nil, fmt.Errorf("the CRD %s has no storage version, so its objects can't be counted", crd.GetName())
	case served == "":
		return nil, fmt.Errorf("the CRD %s serves no version, so its objects can't be counted: serve its version %s again, then run rollback again", crd.GetName(), storage)
	}
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(schema.GroupVersionKind{Group: group, Version: served, Kind: kind + "List"})
	if err := c.List(ctx, l); err != nil {
		return nil, fmt.Errorf("list the objects of the CRD %s, so as to count them: %w", crd.GetName(), err)
	}
	return l.Items, nil
}

// deleteV2CRDs deletes v2's CRDs, created since switch started, once
// they hold no object. Left behind, they would break v1's next upgrade:
// v1's chart refuses to upgrade while a CRD labelled as Everest's has no
// version label, as v2's have none. It counts each CRD's objects, freezes
// those that hold none so that none can be created, waits for the freeze
// to hold, counts again and deletes. A CRD that holds objects is an error
// naming it; one whose objects can't be counted is an error too.
func (r *rollback) deleteV2CRDs(ctx context.Context, sc *steps.Context) error {
	if r.o.SwitchStarted.IsZero() {
		return nil
	}
	crds, err := v2CRDs(ctx, sc.Client, r.o.SwitchStarted)
	if err != nil {
		return err
	}
	var held []string
	empty := make([]*unstructured.Unstructured, 0, len(crds))
	for i := range crds {
		crd := &crds[i]
		items, err := crdObjectList(ctx, sc.Client, crd)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			held = append(held, fmt.Sprintf("%s (%d)", crd.GetName(), len(items)))
			continue
		}
		if err := freezeCRD(ctx, sc, crd); err != nil {
			return err
		}
		empty = append(empty, crd)
	}
	if len(empty) > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.o.crdFreezeSettle()):
		}
	}
	for _, crd := range empty {
		items, err := crdObjectList(ctx, sc.Client, crd)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			held = append(held, fmt.Sprintf("%s (%d)", crd.GetName(), len(items)))
			continue
		}
		uid := crd.GetUID()
		if err := sc.Client.Delete(ctx, crd, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
			return fmt.Errorf("delete the CRD %s: %w", crd.GetName(), err)
		}
		sc.Out.Actionf("delete the CRD %s: v2's, and empty", crd.GetName())
	}
	if len(held) > 0 {
		return fmt.Errorf("v2's CRDs still hold objects: %s. v1's next upgrade fails while they exist: "+
			"delete those objects, then run rollback again", strings.Join(held, ", "),
		)
	}
	return nil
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

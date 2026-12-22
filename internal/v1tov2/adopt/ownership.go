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

package adopt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// The v1 fields v2 doesn't render, such as v1's backup storages and
// schedules, PXC's PITR on a storage that goes, and PMM for a database
// unmonitored under v2, have to leave the custom resource. Removing them
// in the handover patch would have the operator roll the pods for them,
// and again a moment later for the provider's first apply. Instead, adopt
// makes the provider's field manager their only owner before it creates
// the Instance: the provider's first apply leaves them out, so server-side
// apply removes them in that same write, and the pods roll once, whether
// the provider or the handover sets the controller first. switch pins the
// init image the same way.

// providerFieldManager returns the field manager the provider of d applies
// its resources with: provider-<Provider name>, as the provider runtime
// names it (provider-runtime/controller Context.Apply).
func providerFieldManager(d *Database) string {
	return "provider-" + providerOf(d.Instance)
}

// pitrEnabledPath turns PXC's point-in-time recovery on.
const pitrEnabledPath = "/spec/backup/pitr/enabled"

// pmmPath is the PMM block of the custom resource of every engine.
const pmmPath = "/spec/pmm"

// v1Fields returns the v1 fields of cr that v2 doesn't render, as JSON
// pointers. Each is a whole field whose removal
// leaves its parent valid: PMM goes whole, never its enabled field alone,
// which PostgreSQL's CRD requires of a PMM block. What the provider renders
// in it, as PSMDB's image, it applies again in the same write.
func (d *Database) v1Fields(cr *unstructured.Unstructured) []string {
	ops, _ := v1FieldOps(cr, d.Plan.StripPaths, d.pmmOff())
	paths := make([]string, 0, len(ops)+1)
	for _, op := range ops {
		switch {
		case op.Path == pmmEnabledPath:
			paths = append(paths, pmmPath)
		case op.Path == pitrEnabledPath && pointerExists(cr.Object, pitrStoragePath):
			// The provider renders both, or neither: PITR off.
			paths = append(paths, op.Path, pitrStoragePath)
		default:
			paths = append(paths, op.Path)
		}
	}
	return wholeParents(cr.Object, paths)
}

// wholeParents returns paths with the fields of a parent that would be
// left empty replaced by the parent, up to the spec: server-side apply
// leaves an emptied field null, which the CRDs refuse, as PSMDB's
// backup.pitr without its enabled.
func wholeParents(obj map[string]any, paths []string) []string {
	for {
		children := make(map[string][]string)
		for _, p := range paths {
			if parent := parentPointer(p); strings.Count(parent, "/") > 1 {
				children[parent] = append(children[parent], p)
			}
		}
		changed := false
		for parent, given := range children {
			fields, ok := pointerValueOf(obj, parent).(map[string]any)
			if !ok || len(fields) != len(given) {
				continue
			}
			paths = slices.DeleteFunc(paths, func(p string) bool { return parentPointer(p) == parent })
			paths = append(paths, parent)
			changed = true
		}
		if !changed {
			slices.Sort(paths)
			return slices.Compact(paths)
		}
	}
}

// parentPointer returns the JSON pointer of the parent of the field at p.
func parentPointer(p string) string {
	return p[:strings.LastIndex(p, "/")]
}

// pointerValueOf returns the value at the JSON pointer p of obj, nil for
// none.
func pointerValueOf(obj map[string]any, p string) any {
	v, ok, err := unstructured.NestedFieldNoCopy(obj, pointerTokens(p)...)
	if err != nil || !ok {
		return nil
	}
	return v
}

// giveV1Fields makes the provider's field manager the only owner of the
// v1 fields of the custom resource v2 doesn't render, so that its first
// apply removes them. It changes no spec, so no pod rolls for it.
func (a *adoption) giveV1Fields(ctx context.Context, sc *steps.Context) error {
	manager := providerFieldManager(a.db)
	for attempt := 1; ; attempt++ {
		cr, err := a.db.cr(ctx, sc.Client)
		if err != nil {
			return err
		}
		paths := a.db.v1Fields(cr)
		if len(paths) == 0 {
			return nil
		}
		entries, err := giveFields(cr.GetManagedFields(), cr.GetAPIVersion(), manager, paths, metav1.Now())
		if err != nil {
			return fmt.Errorf("give the v1 fields of %s %s to %s: %w", cr.GetKind(), a.db.Key(), manager, err)
		}
		same, err := sameEntries(cr.GetManagedFields(), entries)
		if err != nil {
			return err
		}
		if same {
			return nil
		}
		raw, err := json.Marshal(append(guardOps(cr), patchOp{Op: opReplace, Path: "/metadata/managedFields", Value: entries}))
		if err != nil {
			return fmt.Errorf("encode the managed fields of %s %s: %w", cr.GetKind(), a.db.Key(), err)
		}
		err = sc.Client.Patch(ctx, cr, client.RawPatch(types.JSONPatchType, raw))
		if err == nil {
			for _, p := range paths {
				sc.Out.Actionf("give %s to %s, whose first apply removes what of it v2 doesn't render", p, manager)
			}
			return nil
		}
		if changed(err) && attempt < handoverAttempts {
			if err := retryPause(ctx, attempt); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("give the v1 fields of %s %s to %s: %w", cr.GetKind(), a.db.Key(), manager, err)
	}
}

// sameEntries reports whether a and b record the same ownership.
func sameEntries(a, b []metav1.ManagedFieldsEntry) (bool, error) {
	ra, err := json.Marshal(a)
	if err != nil {
		return false, err
	}
	rb, err := json.Marshal(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ra, rb), nil
}

// giveFields returns entries with the fields at paths owned by manager
// alone, as an apply of apiVersion, at now when manager had no such entry:
// every other manager's ownership of them, and of what they hold, moves to
// manager. An entry left owning nothing is dropped.
func giveFields(entries []metav1.ManagedFieldsEntry, apiVersion, manager string, paths []string, now metav1.Time) ([]metav1.ManagedFieldsEntry, error) {
	given := make(map[string]any)
	for _, p := range paths {
		// Owned by no one yet, as a field the fake client set.
		mergeAt(given, fieldKeys(p), make(map[string]any))
	}
	out := make([]metav1.ManagedFieldsEntry, 0, len(entries)+1)
	target := -1
	for _, e := range entries {
		ours := e.Manager == manager && e.Operation == metav1.ManagedFieldsOperationApply && e.Subresource == "" && e.APIVersion == apiVersion
		set, err := takeFields(e, paths, given)
		if err != nil {
			return nil, err
		}
		if len(set) == 0 && !ours {
			continue
		}
		if len(set) > 0 {
			raw, err := json.Marshal(set)
			if err != nil {
				return nil, err
			}
			e.FieldsV1 = metav1.NewFieldsV1(string(raw))
		}
		if ours {
			target = len(out)
		}
		out = append(out, e)
	}
	if target < 0 {
		out = append(out, metav1.ManagedFieldsEntry{
			Manager: manager, Operation: metav1.ManagedFieldsOperationApply, APIVersion: apiVersion,
			Time: &now, FieldsType: "FieldsV1", FieldsV1: metav1.NewFieldsV1("{}"),
		})
		target = len(out) - 1
	}
	if err := addFields(&out[target], given); err != nil {
		return nil, err
	}
	return out, nil
}

// addFields adds the fields of given to the set of e.
func addFields(e *metav1.ManagedFieldsEntry, given map[string]any) error {
	set := make(map[string]any)
	if e.FieldsV1 != nil {
		if err := json.Unmarshal(e.FieldsV1.GetRawBytes(), &set); err != nil {
			return fmt.Errorf("decode the fields of %s: %w", e.Manager, err)
		}
	}
	merge(set, given)
	raw, err := json.Marshal(set)
	if err != nil {
		return err
	}
	e.FieldsV1 = metav1.NewFieldsV1(string(raw))
	return nil
}

// takeFields removes the fields at paths, and what they hold, from the
// set of e, adds them to given, and returns what is left of the set.
func takeFields(e metav1.ManagedFieldsEntry, paths []string, given map[string]any) (map[string]any, error) {
	set := make(map[string]any)
	if e.FieldsV1 == nil {
		return set, nil
	}
	if err := json.Unmarshal(e.FieldsV1.GetRawBytes(), &set); err != nil {
		return nil, fmt.Errorf("decode the fields of %s: %w", e.Manager, err)
	}
	for _, p := range paths {
		if sub, ok := detach(set, fieldKeys(p)); ok {
			mergeAt(given, fieldKeys(p), sub)
		}
	}
	return set, nil
}

// fieldKeys returns the keys of a managed-fields set that lead to the
// field at the JSON pointer p.
func fieldKeys(p string) []string {
	tokens := pointerTokens(p)
	keys := make([]string, len(tokens))
	for i, t := range tokens {
		keys[i] = "f:" + t
	}
	return keys
}

// detach removes the node at keys from set, with the parents it leaves
// empty, and returns it.
func detach(set map[string]any, keys []string) (map[string]any, bool) {
	if len(keys) == 0 {
		return nil, false
	}
	child, ok := set[keys[0]].(map[string]any)
	if !ok {
		return nil, false
	}
	if len(keys) == 1 {
		delete(set, keys[0])
		return child, true
	}
	sub, ok := detach(child, keys[1:])
	if ok && len(child) == 0 {
		delete(set, keys[0])
	}
	return sub, ok
}

// mergeAt merges sub into the node at keys of set, creating it.
func mergeAt(set map[string]any, keys []string, sub map[string]any) {
	node := set
	for _, k := range keys {
		next, ok := node[k].(map[string]any)
		if !ok {
			next = make(map[string]any)
			node[k] = next
		}
		node = next
	}
	merge(node, sub)
}

// merge adds the fields of src to dst.
func merge(dst, src map[string]any) {
	for _, k := range slices.Sorted(maps.Keys(src)) {
		s, ok := src[k].(map[string]any)
		if !ok {
			dst[k] = src[k]
			continue
		}
		d, ok := dst[k].(map[string]any)
		if !ok {
			d = make(map[string]any)
			dst[k] = d
		}
		merge(d, s)
	}
}

// removeLeftovers removes the v1 fields the provider's apply left on the
// custom resource cr, once the provider applied the Instance in, as when
// its field manager isn't the one adopt gave them to: the operator then
// rolls the pods once more, which beats a cluster left with v1's backups
// or a PMM client v2 doesn't configure. A field the provider's field
// manager owns is the provider's to render, not a leftover: the plan
// predicted wrong. It removes them once per database, so that it never
// fights the provider. It reports whether it removed any.
func (a *adoption) removeLeftovers(ctx context.Context, sc *steps.Context, in, cr *unstructured.Unstructured) (bool, error) {
	if !synced(in) {
		return false, nil
	}
	ops, why := v1FieldOps(cr, a.db.Plan.StripPaths, a.db.pmmOff())
	manager := providerFieldManager(a.db)
	var keep []patchOp
	var said []string
	for i, op := range ops {
		if !ownedBy(cr, manager, op.Path) {
			keep = append(keep, op)
			said = append(said, why[i])
		}
	}
	ops, why = keep, said
	if len(ops) == 0 {
		return false, nil
	}
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return false, err
	}
	if dp := p.Database(a.db.Plan.Namespace, a.db.Plan.Name); dp != nil && dp.LeftoversRemoved {
		return false, nil
	}
	raw, err := json.Marshal(append(guardOps(cr), ops...))
	if err != nil {
		return false, err
	}
	if err := sc.Client.Patch(ctx, cr, client.RawPatch(types.JSONPatchType, raw), client.FieldOwner(handoverFieldManager)); err != nil {
		if changed(err) {
			return false, nil // read again at the next poll.
		}
		return false, fmt.Errorf("remove the v1 fields the provider left on %s %s: %w", cr.GetKind(), a.db.Key(), err)
	}
	if err := updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, _ *state.Progress) {
		dp.LeftoversRemoved = true
	}); err != nil {
		return false, err
	}
	for _, w := range why {
		msg := fmt.Sprintf("%s %s: %s outlived the provider's apply (field manager %s); adopt removed it, and the pods rolled once more",
			cr.GetKind(), a.db.Key(), w, manager,
		)
		sc.Out.Actionf("warning: %s", msg)
		a.res.notef("%s", msg)
	}
	return true, nil
}

// ownedBy reports whether manager owns the field at the JSON pointer p of
// obj, or a field it holds.
func ownedBy(obj *unstructured.Unstructured, manager, p string) bool {
	for _, e := range obj.GetManagedFields() {
		if e.Manager != manager || e.FieldsV1 == nil {
			continue
		}
		var set map[string]any
		if err := json.Unmarshal(e.FieldsV1.GetRawBytes(), &set); err != nil {
			continue
		}
		node, found := set, true
		for _, k := range fieldKeys(p) {
			if node, found = node[k].(map[string]any); !found {
				break
			}
		}
		if found {
			return true
		}
	}
	return false
}

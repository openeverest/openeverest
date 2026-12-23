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
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// isV1Owner reports whether ref names a v1 object.
func isV1Owner(ref metav1.OwnerReference) bool {
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	return err == nil && ledger.IsV1Group(gv.Group)
}

// skippedGroups are groups whose objects the owner audit doesn't read:
// events, and metrics, which aren't objects.
func skippedGroups() []string {
	return []string{"events.k8s.io", "metrics.k8s.io"}
}

// namespacedKinds returns the kinds of namespaced objects the owner audit
// can list and patch, but v1's own and events: v1 objects owned by v1
// objects go with them at finalize.
func namespacedKinds(sc *steps.Context) ([]schema.GroupVersionKind, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(sc.REST)
	if err != nil {
		return nil, fmt.Errorf("discover the API: %w", err)
	}
	lists, err := dc.ServerPreferredNamespacedResources()
	if err != nil {
		var failed *discovery.ErrGroupDiscoveryFailed
		if !errors.As(err, &failed) || len(lists) == 0 {
			return nil, fmt.Errorf("discover the API: %w", err)
		}
		sc.Out.Actionf("warning: part of the API can't be discovered, its objects aren't checked: %v", err)
	}
	var out []schema.GroupVersionKind
	for _, l := range lists {
		gv, err := schema.ParseGroupVersion(l.GroupVersion)
		if err != nil || ledger.IsV1Group(gv.Group) || slices.Contains(skippedGroups(), gv.Group) {
			continue
		}
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") || !slices.Contains(r.Verbs, "list") || !slices.Contains(r.Verbs, "patch") {
				continue
			}
			if gv.Group == "" && r.Kind == "Event" {
				continue
			}
			out = append(out, gv.WithKind(r.Kind))
		}
	}
	return out, nil
}

// ownerChange is the change the owner audit makes to an object: the v1
// owner references it removes, and the labels it adds.
type ownerChange struct {
	ref    kube.ObjRef
	owners []metav1.OwnerReference
	strip  []metav1.OwnerReference
	labels map[string]string
	// hasLabels is set when the object has labels already.
	hasLabels bool
	// planned are the UIDs of the owners the plan removes, for a backup
	// credentials Secret; nil for any other object, whose v1 owners all go.
	planned []types.UID
}

// strips reports whether ch removes the owner reference o: one the plan
// lists, for a backup credentials Secret, else any to a v1 object.
func (ch ownerChange) strips(o metav1.OwnerReference) bool {
	if ch.planned != nil {
		return slices.Contains(ch.planned, o.UID)
	}
	return isV1Owner(o)
}

// ownerChanges returns the changes the owner audit makes: the objects of
// the DB and system namespaces that v1 objects own, and the backup
// credentials Secrets the plan relabels.
func (s *switcher) ownerChanges(ctx context.Context, sc *steps.Context) ([]ownerChange, error) {
	kinds, err := s.kinds(sc)
	if err != nil {
		return nil, err
	}
	relabel := make(map[string]planfile.SecretChange)
	if sc.Plan != nil {
		for _, c := range sc.Plan.Secrets.Changes {
			relabel[c.Namespace+"/"+c.Name] = c
		}
	}
	namespaces := append(slices.Clone(dbNamespaces(sc)), s.o.SystemNamespace)
	slices.Sort(namespaces)
	var out []ownerChange
	for _, ns := range slices.Compact(namespaces) {
		for _, gvk := range kinds {
			changes, err := kindChanges(ctx, sc, gvk, ns, relabel)
			if err != nil {
				return nil, err
			}
			out = append(out, changes...)
		}
	}
	// Credentials Secrets outside the namespaces read above.
	for _, key := range slices.Sorted(maps.Keys(relabel)) {
		c := relabel[key]
		m := &metav1.PartialObjectMetadata{}
		m.SetGroupVersionKind(schema.GroupVersionKind{Version: "v1", Kind: kindSecret})
		if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: c.Name}, m); err != nil {
			return nil, fmt.Errorf("read the backup credentials Secret %s: %w", key, err)
		}
		if ch, ok := changeOf(m, "v1", &c); ok {
			out = append(out, ch)
		}
	}
	return out, nil
}

// kindChanges returns the changes to the objects of kind gvk in namespace
// ns, and takes the Secrets it relabels out of relabel.
func kindChanges(ctx context.Context, sc *steps.Context, gvk schema.GroupVersionKind, ns string, relabel map[string]planfile.SecretChange) ([]ownerChange, error) {
	l := &metav1.PartialObjectMetadataList{}
	l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := sc.Client.List(ctx, l, client.InNamespace(ns)); err != nil {
		if kube.IsNoKind(err) || client.IgnoreNotFound(err) == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("list %s in %s: %w", gvk.Kind, ns, err)
	}
	var out []ownerChange
	for i := range l.Items {
		m := &l.Items[i]
		m.SetGroupVersionKind(gvk)
		var planned *planfile.SecretChange
		if gvk.Group == "" && gvk.Kind == kindSecret {
			key := m.Namespace + "/" + m.Name
			if c, ok := relabel[key]; ok {
				planned = &c
				delete(relabel, key)
			}
		}
		if ch, ok := changeOf(m, gvk.GroupVersion().String(), planned); ok {
			out = append(out, ch)
		}
	}
	return out, nil
}

// changeOf returns the change to m: its owner references to v1 objects
// go, and for a backup credentials Secret, those planned says, and the
// labels of planned it lacks come. It reports whether there is one.
func changeOf(m *metav1.PartialObjectMetadata, apiVersion string, planned *planfile.SecretChange) (ownerChange, bool) {
	ch := ownerChange{
		ref:       kube.ObjRef{APIVersion: apiVersion, Kind: m.Kind, Namespace: m.Namespace, Name: m.Name, UID: m.UID},
		owners:    m.OwnerReferences,
		hasLabels: len(m.Labels) > 0,
	}
	if planned != nil {
		ch.labels = missingLabels(m.Labels, planned.Labels)
		ch.planned = make([]types.UID, 0, len(planned.RemoveOwnerReferences))
		for _, o := range planned.RemoveOwnerReferences {
			ch.planned = append(ch.planned, o.UID)
		}
	}
	for _, o := range m.OwnerReferences {
		if ch.strips(o) {
			ch.strip = append(ch.strip, o)
		}
	}
	return ch, len(ch.strip) > 0 || len(ch.labels) > 0
}

// missingLabels returns the labels of want that have doesn't have with the
// same value.
func missingLabels(have, want map[string]string) map[string]string {
	out := make(map[string]string)
	for k, v := range want {
		if cur, ok := have[k]; !ok || cur != v {
			out[k] = v
		}
	}
	return out
}

// ownerAudit removes the owner references to v1 objects from every object
// of the DB and system namespaces, and adds to the backup credentials
// Secrets the labels v2 gives them. From those Secrets it removes the owner
// references the plan lists, and only those: the plan is what the user
// reviewed. Otherwise the garbage collector would
// delete those objects with v1's: the Percona backup resources, with the
// backup data their finalizers delete (owned by DatabaseClusterBackups),
// the Secrets a DatabaseCluster or BackupStorage controls. It runs once the
// v1 operator is stopped, which would otherwise add them back. It records
// what it removes and adds before it does.
func (s *switcher) ownerAudit(ctx context.Context, sc *steps.Context) error {
	if err := CheckPlannedOwners(ctx, sc.Client, sc.Plan); err != nil {
		return &steps.Failure{Err: err, Next: "Run rollback, then plan and prepare again, and review the plan."}
	}
	changes, err := s.ownerChanges(ctx, sc)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		sc.Out.Actionf("no object has a v1 owner")
		return nil
	}
	if err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		for _, ch := range changes {
			if len(ch.strip) > 0 {
				l.AddStrippedOwnerRefs(ch.ref, ch.strip...)
			}
			if len(ch.labels) > 0 {
				l.AddLabels(ch.ref, ch.labels)
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("record the owner references to remove: %w", err)
	}
	for _, ch := range changes {
		if err := s.applyOwnerChange(ctx, sc, ch); err != nil {
			return err
		}
	}
	return nil
}

// applyOwnerChange removes ch's v1 owner references and adds its labels,
// in one JSON patch that tests the object's UID and owner references. On a
// failed test it reads the object again and tries again, up to three
// times.
func (s *switcher) applyOwnerChange(ctx context.Context, sc *steps.Context, ch ownerChange) error {
	for range 3 {
		tests, ops := ch.patch()
		ok, err := patchRecorded(ctx, sc.Client, ch.ref, tests, ops)
		if !errors.Is(err, errTestFailed) {
			if err == nil && ok {
				for _, o := range ch.strip {
					sc.Out.Actionf("remove the owner reference of %s to %s %s", ch.ref, o.Kind, o.Name)
				}
				if len(ch.labels) > 0 {
					sc.Out.Actionf("label %s for v2: %s", ch.ref, labelList(ch.labels))
				}
			}
			return err
		}
		fresh := &metav1.PartialObjectMetadata{}
		fresh.SetGroupVersionKind(ch.ref.GroupVersionKind())
		if gerr := sc.Client.Get(ctx, client.ObjectKey{Namespace: ch.ref.Namespace, Name: ch.ref.Name}, fresh); gerr != nil || fresh.UID != ch.ref.UID {
			return client.IgnoreNotFound(gerr)
		}
		ch.owners, ch.hasLabels = fresh.OwnerReferences, len(fresh.Labels) > 0
		ch.strip = slices.DeleteFunc(slices.Clone(fresh.OwnerReferences), func(o metav1.OwnerReference) bool { return !ch.strips(o) })
		ch.labels = missingLabels(fresh.Labels, ch.labels)
		if len(ch.strip) == 0 && len(ch.labels) == 0 {
			return nil
		}
	}
	return fmt.Errorf("remove the v1 owner references of %s: %w", ch.ref, errTestFailed)
}

// patch returns the tests and operations of ch's JSON patch.
func (ch ownerChange) patch() ([]testOp, []op) {
	var tests []testOp
	var ops []op
	if len(ch.strip) > 0 {
		tests = append(tests, testOp{Op: opTest, Path: pathOwnerReferences, Value: ch.owners})
		kept := slices.DeleteFunc(slices.Clone(ch.owners), ch.strips)
		if len(kept) == 0 {
			ops = append(ops, op{Op: opRemove, Path: pathOwnerReferences})
		} else {
			ops = append(ops, op{Op: opReplace, Path: pathOwnerReferences, Value: kept})
		}
	}
	if len(ch.labels) > 0 {
		if !ch.hasLabels {
			ops = append(ops, op{Op: opAdd, Path: "/metadata/labels", Value: ch.labels})
		} else {
			for _, k := range slices.Sorted(maps.Keys(ch.labels)) {
				ops = append(ops, op{Op: opAdd, Path: "/metadata/labels/" + pointerEscape(k), Value: ch.labels[k]})
			}
		}
	}
	return tests, ops
}

func labelList(labels map[string]string) string {
	parts := make([]string, 0, len(labels))
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		parts = append(parts, k+"="+labels[k])
	}
	return strings.Join(parts, ", ")
}

// verifyOwnerAudit checks that no object is left with a v1 owner, or
// without the labels of v2.
func (s *switcher) verifyOwnerAudit(ctx context.Context, sc *steps.Context) error {
	if err := CheckPlannedOwners(ctx, sc.Client, sc.Plan); err != nil {
		return err
	}
	changes, err := s.ownerChanges(ctx, sc)
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		left := make([]string, 0, len(changes))
		for _, ch := range changes {
			left = append(left, ch.ref.String())
		}
		return fmt.Errorf("objects still have v1 owners, or lack v2's labels: %s", strings.Join(left, ", "))
	}
	return nil
}

// kinds returns the kinds the owner audit reads; tests replace it.
func (s *switcher) kinds(sc *steps.Context) ([]schema.GroupVersionKind, error) {
	if s.listKinds != nil {
		return s.listKinds(sc)
	}
	return namespacedKinds(sc)
}

// unplannedOwners returns the owner references to v1 objects that the
// backup credentials Secrets of plan have and plan doesn't remove, as
// "Secret ns/name: Kind name". owner-audit removes from those Secrets only
// what the plan lists, so the garbage collector would delete such a Secret
// with its v1 owner at finalize, and v2's storages would lose their
// credentials.
func unplannedOwners(ctx context.Context, c client.Reader, plan *planfile.Plan) ([]string, error) {
	if plan == nil {
		return nil, nil
	}
	var out []string
	for _, ch := range plan.Secrets.Changes {
		m := &metav1.PartialObjectMetadata{}
		m.SetGroupVersionKind(schema.GroupVersionKind{Version: "v1", Kind: kindSecret})
		if err := c.Get(ctx, client.ObjectKey{Namespace: ch.Namespace, Name: ch.Name}, m); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return nil, fmt.Errorf("read the backup credentials Secret %s/%s: %w", ch.Namespace, ch.Name, err)
		}
		for _, o := range m.OwnerReferences {
			planned := slices.ContainsFunc(ch.RemoveOwnerReferences, func(r metav1.OwnerReference) bool { return r.UID == o.UID })
			if isV1Owner(o) && !planned {
				out = append(out, fmt.Sprintf("Secret %s/%s: %s %s", ch.Namespace, ch.Name, o.Kind, o.Name))
			}
		}
	}
	return out, nil
}

// CheckPlannedOwners refuses, as a precondition, backup credentials
// Secrets with unplannedOwners.
func CheckPlannedOwners(ctx context.Context, c client.Reader, plan *planfile.Plan) error {
	unplanned, err := unplannedOwners(ctx, c, plan)
	if err != nil {
		return err
	}
	if len(unplanned) > 0 {
		return fmt.Errorf("%w: backup credentials Secrets have owner references to v1 objects the plan doesn't remove, "+
			"so they would be deleted with them: %s; run plan and prepare again", report.ErrPrecondition, strings.Join(unplanned, ", "),
		)
	}
	return nil
}

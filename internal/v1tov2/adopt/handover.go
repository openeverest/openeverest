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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// pmmEnabledPath is the field that turns PMM on, in the custom resource of
// every Percona engine.
const pmmEnabledPath = "/spec/pmm/enabled"

// backupStoragesPath holds the backup storages of PXC and PSMDB.
const backupStoragesPath = "/spec/backup/storages"

// handoverAttempts bounds the retries of the handover patch when the
// custom resource changes in between.
const handoverAttempts = 5

// InstanceGVK is the kind of the Instance.
func InstanceGVK() schema.GroupVersionKind {
	return corev1alpha1.GroupVersion.WithKind("Instance")
}

// markCreated marks in as created by the migration.
func markCreated(in *unstructured.Unstructured, migrationID string) {
	annotations := in.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[state.CreatedByAnnotation] = migrationID
	in.SetAnnotations(annotations)
}

// createInstance creates the Instance of the database, the point of no
// return. The database is recorded adopting first, so that a crash after
// the creation can't leave rollback looking available.
func (a *adoption) createInstance(ctx context.Context, sc *steps.Context) error {
	if err := updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, p *state.Progress) {
		if dp.State == state.DBv1 || dp.State == "" {
			dp.State = state.DBAdopting
		}
		if p.State == state.StateSwitched {
			p.State = state.StateAdopting
		}
	}); err != nil {
		return err
	}
	// Only before the Instance exists: once it does, the provider may have
	// applied, and fields given then would go in an apply of their own.
	switch _, err := kube.Get(ctx, sc.Client, InstanceGVK(), a.db.Plan.Namespace, a.db.Plan.Name); {
	case apierrors.IsNotFound(err):
		if err := a.giveV1Fields(ctx, sc); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("read the Instance %s: %w", a.db.Key(), err)
	}
	in := a.db.Instance.DeepCopy()
	markCreated(in, a.opts.MigrationID)
	err := sc.Client.Create(ctx, in)
	switch {
	case err == nil:
		sc.Out.Actionf("create Instance %s (provider %s)", a.db.Key(), providerOf(in))
	case apierrors.IsAlreadyExists(err):
		if in, err = a.ours(ctx, sc); err != nil {
			return err
		}
		sc.Out.Actionf("Instance %s exists already", a.db.Key())
	default:
		return fmt.Errorf("create the Instance %s: %w", a.db.Key(), err)
	}
	return updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, _ *state.Progress) {
		dp.InstanceUID = in.GetUID()
	})
}

// ours returns the Instance of the database, if it adopts the
// DatabaseCluster the plan's Instance does: an Instance made by someone
// else must not get the cluster.
func (a *adoption) ours(ctx context.Context, sc *steps.Context) (*unstructured.Unstructured, error) {
	in, err := kube.Get(ctx, sc.Client, InstanceGVK(), a.db.Plan.Namespace, a.db.Plan.Name)
	if err != nil {
		return nil, fmt.Errorf("read the Instance %s: %w", a.db.Key(), err)
	}
	if err := a.db.checkOurs(in); err != nil {
		return nil, err
	}
	return in, nil
}

// checkOurs returns an error unless the Instance in adopts the
// DatabaseCluster d's planned Instance does: the tool created it for d.
func (d *Database) checkOurs(in *unstructured.Unstructured) error {
	want := d.Instance.GetAnnotations()[instance.AnnotationAdoptedFromUID]
	if got := in.GetAnnotations()[instance.AnnotationAdoptedFromUID]; got == "" || got != want {
		return fmt.Errorf("an Instance %s exists that the tool didn't create for this database (annotation %s is %q, not %q): "+
			"adopt never takes over an Instance it didn't create. Rename or delete it, then run adopt again",
			d.Key(), instance.AnnotationAdoptedFromUID, got, want,
		)
	}
	return nil
}

// checkHandoverList returns an error unless the plan's handover list holds
// the Percona custom resource of d: without it, the Instance would never
// control the cluster.
func (d *Database) checkHandoverList() error {
	crGVK, err := d.crGVK()
	if err != nil {
		return err
	}
	for _, ref := range d.Plan.Handover {
		if ref.GroupVersionKind().GroupKind() == crGVK.GroupKind() && ref.Name == d.Plan.Name {
			return nil
		}
	}
	return fmt.Errorf("the plan's handover list doesn't hold the %s %s: run plan again", crGVK.Kind, d.Key())
}

// changed reports whether err is the failure of a patch whose test ops
// failed: the object changed since it was read.
func changed(err error) bool {
	return apierrors.IsInvalid(err) || apierrors.IsConflict(err)
}

// handoverBackoff is the pause before the second attempt at a handover
// patch; each attempt after waits longer, so that the attempts span more
// than one reconcile of the operator.
//
//nolint:gochecknoglobals // a variable so that tests can shorten it.
var handoverBackoff = 200 * time.Millisecond

// retryPause waits before the attempt after attempt.
func retryPause(ctx context.Context, attempt int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(attempt) * handoverBackoff):
		return nil
	}
}

func providerOf(in *unstructured.Unstructured) string {
	p, _, _ := unstructured.NestedString(in.Object, "spec", "providerRef", "name")
	return p
}

// controllerRef returns the owner reference that makes in the controller
// of an object.
func controllerRef(in *unstructured.Unstructured) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion:         corev1alpha1.GroupVersion.String(),
		Kind:               "Instance",
		Name:               in.GetName(),
		UID:                in.GetUID(),
		Controller:         new(true),
		BlockOwnerDeletion: new(true),
	}
}

// handover makes the Instance the controller of each object of the plan's
// handover list. The patch changes no spec: the v1 fields v2 doesn't
// render are the provider's already (giveV1Fields), and its first apply
// removes them with its own changes, so that the operator rolls the pods
// once, whether the provider or the handover sets the controller first.
func (a *adoption) handover(ctx context.Context, sc *steps.Context) error {
	in, err := a.ours(ctx, sc)
	if err != nil {
		return err
	}
	crGVK, err := a.db.crGVK()
	if err != nil {
		return err
	}
	if err := a.db.checkHandoverList(); err != nil {
		return err
	}
	var at time.Time
	for _, ref := range a.db.Plan.Handover {
		isCR := ref.GroupVersionKind().GroupKind() == crGVK.GroupKind() && ref.Name == a.db.Plan.Name
		t, err := a.handOver(ctx, sc, in, ref)
		if err != nil {
			return err
		}
		if isCR {
			at = t
		}
	}
	return a.recordHandover(ctx, sc, in, at)
}

// recordHandover records when the cluster was handed over: at, the API
// server's time of the patch of the custom resource, or of the provider's
// apply when the provider took the cluster over first, or, when the server
// recorded neither, when the Instance was created, which is no later. Never the tool's clock,
// which may be off. A resumed handover keeps the time recorded first.
func (a *adoption) recordHandover(ctx context.Context, sc *steps.Context, in *unstructured.Unstructured, at time.Time) error {
	if at.IsZero() {
		at = in.GetCreationTimestamp().Time
	}
	return updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, _ *state.Progress) {
		if dp.HandoverAt == nil && !at.IsZero() {
			t := metav1.NewTime(at)
			dp.HandoverAt = &t
		}
		a.res.HandoverAt = dp.HandoverAt
	})
}

// handoverFieldManager is the field manager of the handover patch: the
// time the API server records for it is the handover's.
const handoverFieldManager = "everest-v1-to-v2-adopt"

// handOver makes the Instance in the controller of the object ref, and
// returns when the API server recorded the handover patch, or, when the
// provider took the object over first, its apply: zero for neither.
func (a *adoption) handOver(
	ctx context.Context, sc *steps.Context, in *unstructured.Unstructured, ref kube.ObjRef,
) (time.Time, error) {
	for attempt := 1; ; attempt++ {
		obj, err := kube.Get(ctx, sc.Client, ref.GroupVersionKind(), ref.Namespace, ref.Name)
		if err != nil {
			return time.Time{}, fmt.Errorf("read %s: %w", ref, err)
		}
		if ref.UID != "" && obj.GetUID() != ref.UID {
			return time.Time{}, fmt.Errorf("%s %s was re-created since prepare (uid %s): it isn't the cluster v1 ran, so it isn't handed over",
				ref.Kind, ref.Key(), obj.GetUID(),
			)
		}
		if owner := metav1.GetControllerOf(obj); owner != nil {
			if owner.UID == in.GetUID() {
				sc.Out.Actionf("%s %s is controlled by the Instance already", ref.Kind, ref.Key())
				if at := managedAt(obj); !at.IsZero() {
					return at, nil
				}
				return appliedAt(obj, providerFieldManager(a.db)), nil
			}
			return time.Time{}, fmt.Errorf("%s %s is controlled by %s %s (uid %s): it isn't handed over to the Instance",
				ref.Kind, ref.Key(), owner.Kind, owner.Name, owner.UID,
			)
		}
		patch, err := ownerPatch(obj, in)
		if err != nil {
			return time.Time{}, fmt.Errorf("encode the patch of %s: %w", ref, err)
		}
		err = sc.Client.Patch(ctx, obj, patch, client.FieldOwner(handoverFieldManager))
		if err == nil {
			sc.Out.Actionf("make Instance %s the controller of %s %s", in.GetName(), ref.Kind, ref.Key())
			return managedAt(obj), nil
		}
		// The object changed since it was read: the test ops failed.
		if changed(err) && attempt < handoverAttempts {
			if err := retryPause(ctx, attempt); err != nil {
				return time.Time{}, err
			}
			continue
		}
		return time.Time{}, fmt.Errorf("hand %s over: %w", ref, err)
	}
}

// managedAt returns when the API server recorded the last handover
// patch of obj, zero for none.
func managedAt(obj *unstructured.Unstructured) time.Time {
	var at time.Time
	for _, f := range obj.GetManagedFields() {
		if f.Manager == handoverFieldManager && f.Time != nil && f.Time.After(at) {
			at = f.Time.Time
		}
	}
	return at
}

// appliedAt returns when the API server recorded the apply of manager
// that made it own obj's owner references, zero for none: the provider's
// takeover, when it set the controller before the handover did.
func appliedAt(obj *unstructured.Unstructured, manager string) time.Time {
	for _, f := range obj.GetManagedFields() {
		if f.Manager != manager || f.Operation != metav1.ManagedFieldsOperationApply || f.Subresource != "" || f.Time == nil || f.FieldsV1 == nil {
			continue
		}
		var set map[string]any
		if err := json.Unmarshal(f.FieldsV1.GetRawBytes(), &set); err != nil {
			continue
		}
		if meta, ok := set["f:metadata"].(map[string]any); ok {
			if _, ok := meta["f:ownerReferences"]; ok {
				return f.Time.Time
			}
		}
	}
	return time.Time{}
}

// ownerPatch returns the JSON patch that makes the Instance in the
// controller of obj, and changes nothing else.
//
//nolint:ireturn // a raw JSON patch, as client.Patch.
func ownerPatch(obj, in *unstructured.Unstructured) (client.Patch, error) {
	raw, err := json.Marshal(append(guardOps(obj), addOwnerOp(obj, controllerRef(in))))
	if err != nil {
		return nil, err
	}
	return client.RawPatch(types.JSONPatchType, raw), nil
}

// handoverPatch returns the JSON patch that leaves obj as the provider
// takes it over: controlled by the Instance in, and, when isCR, without
// the v1 fields v2 doesn't render. Admission submits it as a dry run. It
// also returns the paths it strips: those of d's plan set on the custom
// resource, when isCR.
//
//nolint:ireturn // a raw JSON patch, as client.Patch.
func handoverPatch(obj, in *unstructured.Unstructured, d *Database, isCR bool) (client.Patch, []string, error) {
	var stripped []string
	var ops []patchOp
	if isCR {
		ops, stripped = handoverOps(obj, in, d.Plan.StripPaths, d.pmmOff())
	} else {
		ops = append(guardOps(obj), addOwnerOp(obj, controllerRef(in)))
	}
	raw, err := json.Marshal(ops)
	if err != nil {
		return nil, nil, err
	}
	return client.RawPatch(types.JSONPatchType, raw), stripped, nil
}

// verifyHandover checks the Instance controls every object of the
// handover list.
func (a *adoption) verifyHandover(ctx context.Context, sc *steps.Context) error {
	in, err := a.ours(ctx, sc)
	if err != nil {
		return err
	}
	for _, ref := range a.db.Plan.Handover {
		obj, err := kube.Get(ctx, sc.Client, ref.GroupVersionKind(), ref.Namespace, ref.Name)
		if err != nil {
			return fmt.Errorf("read %s: %w", ref, err)
		}
		owner := metav1.GetControllerOf(obj)
		if owner == nil || owner.UID != in.GetUID() {
			return fmt.Errorf("%s %s isn't controlled by the Instance", ref.Kind, ref.Key())
		}
	}
	return nil
}

// patchOp is an operation of a JSON patch.
type patchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// MarshalJSON writes value for every op but remove, even when it is a zero
// value such as false.
func (o patchOp) MarshalJSON() ([]byte, error) {
	m := map[string]any{"op": o.Op, "path": o.Path}
	if o.Op != "remove" {
		m["value"] = o.Value
	}
	return json.Marshal(m)
}

// guardOps are the test operations that make a patch of obj fail when obj
// changed since it was read, or is another object.
func guardOps(obj *unstructured.Unstructured) []patchOp {
	return []patchOp{
		{Op: "test", Path: "/metadata/uid", Value: string(obj.GetUID())},
		{Op: "test", Path: "/metadata/resourceVersion", Value: obj.GetResourceVersion()},
	}
}

// addOwnerOp adds ref to the owner references of obj.
func addOwnerOp(obj *unstructured.Unstructured, ref metav1.OwnerReference) patchOp {
	if len(obj.GetOwnerReferences()) == 0 {
		return patchOp{Op: "add", Path: "/metadata/ownerReferences", Value: []metav1.OwnerReference{ref}}
	}
	return patchOp{Op: "add", Path: "/metadata/ownerReferences/-", Value: ref}
}

// handoverOps returns the patch that leaves the custom resource cr as the
// provider takes it over, in one write: guards, the v1 fields v2 doesn't
// render (v1FieldOps), and the controller reference. It also returns the
// paths it removes.
func handoverOps(cr, in *unstructured.Unstructured, stripPaths []string, pmmOff bool) ([]patchOp, []string) {
	ops, removed := v1FieldOps(cr, stripPaths, pmmOff)
	return append(append(guardOps(cr), ops...), addOwnerOp(cr, controllerRef(in))), removed
}

// v1FieldOps returns the operations that rid cr of the v1 fields v2
// doesn't render: the removal of each strip path that is set, PXC's PITR
// turned off when its storage goes, and PMM turned off when pmmOff. It
// also says what each does.
func v1FieldOps(cr *unstructured.Unstructured, stripPaths []string, pmmOff bool) ([]patchOp, []string) {
	var ops []patchOp
	var removed []string
	for _, p := range sortForRemoval(stripPaths) {
		if pointerExists(cr.Object, p) {
			ops = append(ops, patchOp{Op: "remove", Path: p})
			removed = append(removed, p)
		}
	}
	ops, removed = retargetPITR(cr, ops, removed)
	if pmmOff && !covered(pmmEnabledPath, removed) {
		if enabled, _, _ := unstructured.NestedBool(cr.Object, "spec", "pmm", "enabled"); enabled {
			// The provider renders no PMM for an Instance without
			// monitoring, while v1's field manager keeps PMM on: the
			// operator would then render a PMM container without image.
			ops = append(ops, patchOp{Op: opReplace, Path: pmmEnabledPath, Value: false})
			removed = append(removed, pmmEnabledPath+" (set to false: the database isn't monitored under v2)")
		}
	}
	return ops, removed
}

// opReplace is the JSON patch operation that sets a field that exists.
const opReplace = "replace"

// pitrStoragePath is the storage PXC writes its binlogs to.
const pitrStoragePath = "/spec/backup/pitr/storageName"

// retargetPITR keeps cr valid when the patch removes the storage its
// point-in-time recovery writes to, as v1's "<storage>-pitr" of PXC: the
// operator rejects a PITR storage that doesn't exist, and reports the
// cluster in error meanwhile. It turns the PITR off, and the provider
// turns it on again on the storage it renders. Pointing it at another of
// cr's storages instead would have the binlog collector write under v1's
// definition of that storage until the provider renders its own.
func retargetPITR(cr *unstructured.Unstructured, ops []patchOp, removed []string) ([]patchOp, []string) {
	name, ok, _ := unstructured.NestedString(cr.Object, pointerTokens(pitrStoragePath)...)
	if !ok || name == "" || covered(pitrStoragePath, removed) || !covered(backupStoragesPath+"/"+escapePointer(name), removed) {
		return ops, removed
	}
	if enabled, _, _ := unstructured.NestedBool(cr.Object, "spec", "backup", "pitr", "enabled"); enabled {
		ops = append(ops, patchOp{Op: opReplace, Path: "/spec/backup/pitr/enabled", Value: false})
		removed = append(removed, "/spec/backup/pitr/enabled (set to false: its storage is gone; the provider turns it back on, on its own storage)")
	}
	return ops, removed
}

// covered reports whether path or one of its parents is in removed.
func covered(path string, removed []string) bool {
	return slices.ContainsFunc(removed, func(r string) bool {
		return r == path || strings.HasPrefix(path, r+"/")
	})
}

// pmmOff reports whether the plan of d leaves the database unmonitored
// under v2: its Instance has no monitoring destination, or the plan drops
// its monitoring. The provider then renders no PMM, while v1's field
// manager keeps spec.pmm.enabled on, so the handover turns it off.
func (d *Database) pmmOff() bool {
	if slices.ContainsFunc(d.Plan.Dropped, func(n planfile.Note) bool {
		return strings.HasPrefix(strings.TrimPrefix(n.Field, "."), "spec.monitoring")
	}) {
		return true
	}
	dests, _, _ := unstructured.NestedSlice(d.Instance.Object, "spec", "monitoring", "destinations")
	return len(dests) == 0
}

// sortForRemoval orders JSON pointers so that removing them in order
// works: children before their parents, and the higher indices of an
// array first.
func sortForRemoval(paths []string) []string {
	out := slices.Clone(paths)
	slices.SortStableFunc(out, func(a, b string) int { return -comparePointers(a, b) })
	return slices.Compact(out)
}

// comparePointers compares JSON pointers token by token, numbers as
// numbers.
func comparePointers(a, b string) int {
	ta, tb := pointerTokens(a), pointerTokens(b)
	for i := range min(len(ta), len(tb)) {
		na, ea := strconv.Atoi(ta[i])
		nb, eb := strconv.Atoi(tb[i])
		var c int
		if ea == nil && eb == nil {
			c = cmp.Compare(na, nb)
		} else {
			c = strings.Compare(ta[i], tb[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(ta), len(tb))
}

// pointerTokens splits a JSON pointer into its unescaped tokens.
func pointerTokens(p string) []string {
	if p == "" || p == "/" {
		return nil
	}
	tokens := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, t := range tokens {
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return tokens
}

// escapePointer escapes a field for a JSON pointer.
func escapePointer(field string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(field)
}

// pointerExists reports whether the JSON pointer p is set in obj.
func pointerExists(obj map[string]any, p string) bool {
	var cur any = obj
	for _, t := range pointerTokens(p) {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[t]
			if !ok {
				return false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(t)
			if err != nil || i < 0 || i >= len(v) {
				return false
			}
			cur = v[i]
		default:
			return false
		}
	}
	return true
}

// errNotControlled is the error of an Instance whose provider refuses an
// object it doesn't control.
var errNotControlled = errors.New("the provider doesn't take an object over")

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

	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	pkgcommon "github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/inuse/uninstall"
)

// v2Kinds are the kinds of the v2 objects switch creates that use Secrets:
// v2's controller releases a Secret once nothing of these uses it.
func v2Kinds() []schema.GroupVersionKind {
	return []schema.GroupVersionKind{
		backupv1alpha1.GroupVersion.WithKind("BackupStorage"),
		monitoringv1alpha1.GroupVersion.WithKind("MonitoringDestination"),
	}
}

// ignoreGone returns nil for an error that says the object, or its kind,
// is gone.
func ignoreGone(err error) error {
	if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
		return nil
	}
	return err
}

// isOurs reports whether the migration created the object of meta.
func isOurs(meta metav1.Object) bool {
	return meta.GetLabels()[state.ManagedByLabel] == state.ManagedBy || meta.GetAnnotations()[state.CreatedByAnnotation] != ""
}

// ourObjects returns the objects of gvk, in every namespace, that the
// migration created. Secrets that hold the migration's own state are not
// among them.
func ourObjects(ctx context.Context, c client.Reader, gvk schema.GroupVersionKind) ([]client.Object, error) {
	var items []client.Object
	if gvk.Group == "" {
		// Only the metadata of Secrets: there may be many, and large.
		l := &metav1.PartialObjectMetadataList{}
		l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := c.List(ctx, l); err != nil {
			return nil, fmt.Errorf("list %s: %w", gvk.Kind, err)
		}
		for i := range l.Items {
			l.Items[i].SetGroupVersionKind(gvk)
			items = append(items, &l.Items[i])
		}
	} else {
		l, err := kube.List(ctx, c, gvk, "")
		if err != nil {
			return nil, err
		}
		for i := range l {
			items = append(items, &l[i])
		}
	}
	var ours []client.Object
	for _, o := range items {
		if _, blob := o.GetLabels()[state.BlobLabel]; blob || !isOurs(o) {
			continue
		}
		ours = append(ours, o)
	}
	return ours, nil
}

// deleteOurs deletes the objects of kinds the migration created, but
// those keep reports, and returns how many are left.
func deleteOurs(ctx context.Context, sc *steps.Context, printed map[types.UID]bool, keep func(client.Object) bool, kinds ...schema.GroupVersionKind) (int, []string, error) {
	left := 0
	var names []string
	for _, gvk := range kinds {
		objs, err := ourObjects(ctx, sc.Client, gvk)
		if err != nil {
			return 0, nil, err
		}
		for _, o := range objs {
			if keep != nil && keep(o) {
				continue
			}
			left++
			names = append(names, fmt.Sprintf("%s %s/%s", gvk.Kind, o.GetNamespace(), o.GetName()))
			if o.GetDeletionTimestamp() != nil {
				continue
			}
			uid := o.GetUID()
			err := sc.Client.Delete(ctx, o, client.Preconditions{UID: &uid})
			switch {
			case err == nil:
				if !printed[uid] {
					sc.Out.Actionf("delete %s", kube.RefOf(o))
					printed[uid] = true
				}
			case ignoreGone(err) == nil, apierrors.IsConflict(err):
			case apierrors.IsForbidden(err), apierrors.IsInvalid(err):
				// v2's admission policy refuses deleting a Secret in use
				// until its controller releases it: try again.
			default:
				return 0, nil, fmt.Errorf("delete %s: %w", kube.RefOf(o), err)
			}
		}
	}
	return left, names, nil
}

// deleteV2Objects deletes the BackupStorages, MonitoringDestinations and
// Secrets the migration created, while v2's controller still runs: it
// holds in-use finalizers on them and on the Secrets they use, which it
// alone removes, and the core chart's uninstall check refuses while any
// is held.
func (r *rollback) deleteV2Objects(ctx context.Context, sc *steps.Context) error {
	printed := make(map[types.UID]bool)
	// An adopt interrupted before its Instance leaves the imports of v1's
	// backups: their Backups hold the storages in use.
	if err := steps.WaitFor(ctx, sc, "the imports of v1's backups adopt made to be deleted", v2ObjectsTimeout, poll,
		func(ctx context.Context) (bool, string, error) {
			left, names, err := deleteImports(ctx, sc, printed)
			return left == 0, strings.Join(names, ", "), err
		},
	); err != nil {
		if errors.Is(err, steps.ErrStopWaiting) {
			return err
		}
		return fmt.Errorf("%w; is OpenEverest v2's controller running in %s?", err, r.o.SystemNamespace)
	}
	what := "v2's controller to release the BackupStorages and MonitoringDestinations the migration created"
	if err := steps.WaitFor(ctx, sc, what, v2ObjectsTimeout, poll, func(ctx context.Context) (bool, string, error) {
		left, names, err := deleteOurs(ctx, sc, printed, nil, v2Kinds()...)
		return left == 0, strings.Join(names, ", "), err
	}); err != nil {
		return fmt.Errorf("%w; is OpenEverest v2's controller running in %s?", err, r.o.SystemNamespace)
	}
	what = "the Secrets the migration created to be deleted, and v2 to release every Secret"
	err := steps.WaitFor(ctx, sc, what, v2ObjectsTimeout, poll, func(ctx context.Context) (bool, string, error) {
		left, names, err := deleteOurs(ctx, sc, printed, r.isPlatform, corev1.SchemeGroupVersion.WithKind("Secret"))
		if err != nil || left > 0 {
			return false, strings.Join(names, ", "), err
		}
		if err := uninstall.Check(ctx, sc.Client); err != nil {
			if held, ok := errors.AsType[*uninstall.HeldError](err); ok {
				return false, heldSummary(held), nil
			}
			return false, "", err
		}
		return true, "", nil
	})
	if err != nil {
		return fmt.Errorf("%w. v2 holds these objects with finalizers that only its controller removes, and the uninstall of v2 is refused until it releases them; "+
			"those the migration didn't create were created through v2 since switch: delete them, then run rollback again",
			err,
		)
	}
	return nil
}

// Kinds of the imports of v1's backups adopt makes.
const (
	kindBackupImport = "BackupImport"
	kindBackup       = "Backup"
)

// deleteImports deletes the BackupImports adopt made, and first the
// Backups they made, which are External and Retain: deleting them keeps
// v1's backups in the storage. It returns how many are left. A Backup
// that would delete its data is an error, never deleted.
func deleteImports(ctx context.Context, sc *steps.Context, printed map[types.UID]bool) (int, []string, error) {
	imports, err := ourObjects(ctx, sc.Client, backupv1alpha1.GroupVersion.WithKind(kindBackupImport))
	if err != nil {
		return 0, nil, ignoreGone(err)
	}
	ours := make(map[string]bool, len(imports))
	for _, o := range imports {
		ours[o.GetNamespace()+"/"+o.GetName()] = true
	}
	if len(ours) == 0 {
		return 0, nil, nil
	}
	backups, err := kube.List(ctx, sc.Client, backupv1alpha1.GroupVersion.WithKind(kindBackup), "", client.HasLabels{pkgcommon.BackupImportNameLabel})
	if err != nil {
		return 0, nil, ignoreGone(err)
	}
	var imported []client.Object
	for i := range backups {
		b := &backups[i]
		if !ours[b.GetNamespace()+"/"+b.GetLabels()[pkgcommon.BackupImportNameLabel]] {
			continue
		}
		origin, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "type")
		policy, _, _ := unstructured.NestedString(b.Object, "spec", "deletionPolicy")
		if origin != string(backupv1alpha1.BackupOriginTypeExternal) || policy != string(backupv1alpha1.BackupDeletionPolicyRetain) {
			return 0, nil, steps.StopWaiting(fmt.Errorf("the Backup %s/%s an import of adopt made isn't External and Retain: deleting it would delete a backup of v1's. "+
				"Set its spec.deletionPolicy to Retain, then run rollback again",
				b.GetNamespace(), b.GetName(),
			))
		}
		imported = append(imported, b)
	}
	// The Backups first: once its import is gone, nothing marks a Backup
	// as adopt's.
	if len(imported) > 0 {
		return deleteObjects(ctx, sc, printed, imported)
	}
	return deleteObjects(ctx, sc, printed, imports)
}

// deleteObjects deletes objs, those not being deleted already, and
// returns how many are left.
func deleteObjects(ctx context.Context, sc *steps.Context, printed map[types.UID]bool, objs []client.Object) (int, []string, error) {
	names := make([]string, 0, len(objs))
	for _, o := range objs {
		names = append(names, kube.RefOf(o).String())
		if o.GetDeletionTimestamp() != nil {
			continue
		}
		uid := o.GetUID()
		err := sc.Client.Delete(ctx, o, client.Preconditions{UID: &uid})
		switch {
		case err == nil:
			if !printed[uid] {
				sc.Out.Actionf("delete %s", kube.RefOf(o))
				printed[uid] = true
			}
		case ignoreGone(err) == nil, apierrors.IsConflict(err):
		default:
			return 0, nil, fmt.Errorf("delete %s: %w", kube.RefOf(o), err)
		}
	}
	return len(objs), names, nil
}

// isPlatform reports whether o is a platform object of the system
// namespace, which restore-platform restores rather than deletes.
func (r *rollback) isPlatform(o client.Object) bool {
	if o.GetNamespace() != r.o.SystemNamespace {
		return false
	}
	if slices.Contains(platformNames, o.GetName()) {
		return true
	}
	return slices.ContainsFunc(r.o.Export.Platform, func(u *unstructured.Unstructured) bool {
		return u.GetKind() == kindSecret && u.GetName() == o.GetName()
	})
}

func heldSummary(h *uninstall.HeldError) string {
	parts := make([]string, 0, len(h.Held))
	for _, k := range h.Held {
		names := make([]string, len(k.Objects))
		for i, o := range k.Objects {
			names[i] = o.String()
		}
		parts = append(parts, k.Kind+" "+strings.Join(names, ", "))
	}
	return "v2 still protects " + strings.Join(parts, "; ")
}

// recordedUIDs returns the UIDs of the record Secrets of the releases switch
// installed.
func recordedUIDs(l *state.Ledger) []types.UID {
	var uids []types.UID
	for _, rr := range l.V2Releases {
		for _, r := range rr.Records {
			uids = append(uids, r.UID)
		}
	}
	return uids
}

// uninstallProviders uninstalls the releases of providers, and of
// monitoring-pmm, that switch installed. The Percona CRDs and custom
// resources stay: Helm never deletes a chart's crds/.
func (r *rollback) uninstallProviders(ctx context.Context, sc *steps.Context) error {
	return r.uninstallV2(ctx, sc, false)
}

// uninstallCore uninstalls the release of OpenEverest v2 that switch
// installed, with its hooks, so that its uninstall check runs: it passes
// once delete-v2-objects has had v2 release what it protects. The system
// namespace stays: switch installed the release without creating it.
func (r *rollback) uninstallCore(ctx context.Context, sc *steps.Context) error {
	return r.uninstallV2(ctx, sc, true)
}

// uninstallV2 uninstalls the releases switch installed, those of the core
// chart when core is set, the others otherwise. A release is uninstalled
// only when switch recorded one of its record Secrets' UIDs, or switch
// recorded it about to be installed and Helm created it since switch
// started: v1 and v2 may both name their release everest-system, so the
// name proves nothing.
func (r *rollback) uninstallV2(ctx context.Context, sc *steps.Context, core bool) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	h, err := r.o.helm(sc)
	if err != nil {
		return err
	}
	recorded := recordedUIDs(l)
	namespaces := []string{r.o.SystemNamespace}
	for _, rr := range l.V2Releases {
		if !slices.Contains(namespaces, rr.Namespace) {
			namespaces = append(namespaces, rr.Namespace)
		}
		if (rr.Chart == helmx.CoreChart) != core {
			continue
		}
		if err := r.uninstallRelease(ctx, sc, h, rr, recorded); err != nil {
			return err
		}
	}
	return r.recoverInterrupted(ctx, sc, h, l, namespaces, core)
}

func (r *rollback) uninstallRelease(ctx context.Context, sc *steps.Context, h HelmClient, rr state.ReleaseRecord, recorded []types.UID) error {
	records, err := helmx.Records(ctx, sc.Client, rr.Namespace, rr.Name)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		sc.Out.Actionf("release %s/%s: not installed", rr.Namespace, rr.Name)
		return nil
	}
	last := records[len(records)-1]
	if slices.ContainsFunc(records, helmx.Record.IsV1) {
		// rollback reinstalled v1 under the name already, or v1's release
		// still has a record under it: never ours to uninstall.
		sc.Out.Actionf("release %s/%s: a v1 release, kept", rr.Namespace, rr.Name)
		return nil
	}
	if last.Chart != rr.Chart {
		return fmt.Errorf("%w: the release %s/%s is of chart %s %s, not %s as switch installed it", helmx.ErrNotOurs, rr.Namespace, rr.Name, last.Chart, last.Version, rr.Chart)
	}
	if !slices.ContainsFunc(records, func(rec helmx.Record) bool { return slices.Contains(recorded, rec.Secret.UID) }) {
		since, err := r.createdSinceSwitch(h, rr.Namespace, rr.Name)
		if err != nil {
			return err
		}
		if !since {
			return fmt.Errorf("%w: the release %s/%s (%s %s) is neither one switch recorded nor one it created; uninstall it yourself if it should go, then run rollback again",
				helmx.ErrNotOurs, rr.Namespace, rr.Name, last.Chart, last.Version,
			)
		}
		recorded = append(slices.Clone(recorded), helmx.UIDs(records)...)
	}
	if rr.Chart == helmx.CoreChart {
		// The core chart's pre-delete hook runs this check in a Job of v2's
		// controller image. Run it here instead, and the uninstall without
		// hooks: when switch failed because v2's images can't be pulled,
		// the hook can't run either, and the uninstall would never pass.
		if err := uninstall.Check(ctx, sc.Client); err != nil {
			return fmt.Errorf("%w; v2 still protects these objects, so it can't be uninstalled yet: see the step %s, then run rollback again", err, StepDeleteV2Objects)
		}
	}
	sc.Out.Actionf("uninstall release %s/%s (%s %s, revision %d, %s), without hooks", rr.Namespace, rr.Name, last.Chart, last.Version, last.Revision, last.Status)
	return h.Uninstall(ctx, rr.Namespace, rr.Name, helmx.UninstallOpts{DisableHooks: true, Wait: true, Timeout: r.o.installTimeout(), Recorded: recorded})
}

// createdSinceSwitch reports whether Helm first deployed the release
// namespace/name since switch started.
func (r *rollback) createdSinceSwitch(h HelmClient, namespace, name string) (bool, error) {
	rel, err := h.Get(namespace, name)
	if err != nil {
		return false, fmt.Errorf("read the release %s/%s: %w", namespace, name, err)
	}
	if rel == nil || rel.Info == nil || r.o.SwitchStarted.IsZero() {
		return false, nil
	}
	return !rel.Info.FirstDeployed.Time.Before(r.o.SwitchStarted.Truncate(time.Second)), nil
}

// recoverInterrupted uninstalls, without hooks, the releases of
// namespaces whose install switch started but never completed, and never
// recorded: of the core chart when core is set, of another chart
// otherwise. A release Helm created before switch started is never
// touched.
func (r *rollback) recoverInterrupted(ctx context.Context, sc *steps.Context, h HelmClient, l *state.Ledger, namespaces []string, core bool) error {
	for _, ns := range namespaces {
		records, err := helmx.Records(ctx, sc.Client, ns, "")
		if err != nil {
			return err
		}
		for _, last := range helmx.Latest(records) {
			if last.IsV1() || (last.Chart == helmx.CoreChart) != core {
				continue
			}
			if slices.ContainsFunc(l.V2Releases, func(rr state.ReleaseRecord) bool { return rr.Namespace == ns && rr.Name == last.Name }) {
				continue
			}
			if s := release.Status(last.Status); s != release.StatusPendingInstall && s != release.StatusFailed {
				continue
			}
			since, err := r.createdSinceSwitch(h, ns, last.Name)
			if err != nil {
				return err
			}
			if !since {
				continue
			}
			msg, err := h.Recover(ctx, ns, last.Name, recordedUIDs(l))
			if err != nil {
				return err
			}
			if msg != "" {
				sc.Out.Actionf("%s", msg)
			}
		}
	}
	return nil
}

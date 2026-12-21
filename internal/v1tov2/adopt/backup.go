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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// The kinds of the v2 backups and of the v1 backups adopt counts.
//
//nolint:gochecknoglobals // constants.
var (
	backupGVK       = backupv1alpha1.GroupVersion.WithKind("Backup")
	backupImportGVK = backupv1alpha1.GroupVersion.WithKind("BackupImport")
	v1BackupGVK     = schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseClusterBackup"}
)

// v1BackupSucceeded is the state of a v1 backup that succeeded.
const v1BackupSucceeded = "Succeeded"

// backupStorages returns the storages adopt backs d up to.
func backupStorages(d *Database) []string {
	if d.Plan.Backup == nil {
		return nil
	}
	return d.Plan.Backup.Storages
}

// importStorages returns the storages adopt imports v1's backups of d
// from: those the plan lists, or every storage it backs d up to.
func importStorages(d *Database) []string {
	if d.Plan.Backup == nil {
		return nil
	}
	if len(d.Plan.Backup.Imports) > 0 {
		return d.Plan.Backup.Imports
	}
	return d.Plan.Backup.Storages
}

// backupClass returns the BackupClass of the Instance of d.
func backupClass(d *Database) string {
	c, _, _ := unstructured.NestedString(d.Instance.Object, "spec", "backup", "classRef", "name")
	return c
}

// objectName returns name, or a shortened name ending in a hash of name
// when it is too long for a label value, which operators make of the names
// of backups.
func objectName(name string) string {
	if len(name) <= validation.LabelValueMaxLength {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return name[:validation.LabelValueMaxLength-9] + "-" + hex.EncodeToString(sum[:4])
}

// BackupName returns the name of the backup adopt takes of the database
// name to storage.
func BackupName(name, storage string) string {
	return objectName(name + "-post-adoption-" + storage)
}

// ImportName returns the name of the import of v1's backups made with the
// BackupClass class in storage. The databases of a namespace that share
// both share the import.
func ImportName(class, storage string) string {
	return objectName("v1-" + class + "-" + storage)
}

// backup takes a full backup of the database to each of its storages, and
// waits for each to succeed.
func (a *adoption) backup(ctx context.Context, sc *steps.Context) error {
	storages := backupStorages(a.db)
	if len(storages) == 0 {
		sc.Out.Actionf("%s has no backup storage", a.db.Key())
		return nil
	}
	class := backupClass(a.db)
	if class == "" {
		return fmt.Errorf("the Instance %s has no backup class", a.db.Key())
	}
	for _, storage := range storages {
		b := &unstructured.Unstructured{Object: map[string]any{
			"spec": map[string]any{
				"origin":     map[string]any{"type": "Instance", "instanceRef": map[string]any{"name": a.db.Plan.Name}},
				"classRef":   map[string]any{"name": class},
				"storageRef": map[string]any{"name": storage},
			},
		}}
		b.SetGroupVersionKind(backupGVK)
		b.SetNamespace(a.db.Plan.Namespace)
		name, err := a.createOrReplace(ctx, sc, b, BackupName(a.db.Plan.Name, storage))
		if err != nil {
			return err
		}
		sc.Out.Actionf("back %s up to %s: Backup %s", a.db.Key(), storage, name)
		if err := a.waitSucceeded(ctx, sc, backupGVK, name, "the backup "+name); err != nil {
			return err
		}
		a.res.Backups = append(a.res.Backups, name)
	}
	return nil
}

// importBackups imports v1's backups of each storage of the database, and
// says how many the import found against how many the database had.
func (a *adoption) importBackups(ctx context.Context, sc *steps.Context) error {
	storages := importStorages(a.db)
	if len(storages) == 0 {
		sc.Out.Actionf("%s has no backup storage", a.db.Key())
		return nil
	}
	class := backupClass(a.db)
	if class == "" {
		return fmt.Errorf("the Instance %s has no backup class", a.db.Key())
	}
	for _, storage := range storages {
		bi := &unstructured.Unstructured{Object: map[string]any{
			"spec": map[string]any{
				"classRef":   map[string]any{"name": class},
				"storageRef": map[string]any{"name": storage},
			},
		}}
		bi.SetGroupVersionKind(backupImportGVK)
		bi.SetNamespace(a.db.Plan.Namespace)
		name, err := a.createOrReplace(ctx, sc, bi, ImportName(class, storage))
		if err != nil {
			return err
		}
		sc.Out.Actionf("import v1's backups from %s: BackupImport %s", storage, name)
		if err := a.waitSucceeded(ctx, sc, backupImportGVK, name, "the import "+name); err != nil {
			return err
		}
		done, err := kube.Get(ctx, sc.Client, backupImportGVK, a.db.Plan.Namespace, name)
		if err != nil {
			return fmt.Errorf("read the import %s: %w", name, err)
		}
		discovered, _, _ := unstructured.NestedInt64(done.Object, "status", "discoveredCount")
		v1, err := v1Backups(ctx, sc.Client, a.db, storage)
		if err != nil {
			return err
		}
		a.res.Imports = append(a.res.Imports, ImportResult{Name: name, Storage: storage, Discovered: discovered, V1Backups: v1})
		sc.Out.Actionf("found %d backups in %s; %s had %d there under v1", discovered, storage, a.db.Key(), v1)
		if discovered < int64(v1) {
			a.res.notef("the import %s found %d backups in %s, fewer than the %d of %s under v1: those are missing from the list of backups",
				name, discovered, storage, v1, a.db.Key(),
			)
			sc.Out.Actionf("warning: %s", a.res.Notes[len(a.res.Notes)-1])
		}
	}
	return nil
}

// v1Backups returns how many v1 backups of the database to storage
// succeeded.
func v1Backups(ctx context.Context, c client.Reader, d *Database, storage string) (int, error) {
	l, err := kube.List(ctx, c, v1BackupGVK, d.Plan.Namespace)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range l {
		db, _, _ := unstructured.NestedString(l[i].Object, "spec", "dbClusterName")
		st, _, _ := unstructured.NestedString(l[i].Object, "spec", "backupStorageName")
		phase, _, _ := unstructured.NestedString(l[i].Object, "status", "state")
		if db == d.Plan.Name && st == storage && phase == v1BackupSucceeded {
			n++
		}
	}
	return n, nil
}

// maxAttempts is how many Backups or BackupImports of one name adopt makes
// before it gives up: each failed one takes a new name.
const maxAttempts = 10

// attemptName returns the name of the attempt n, counted from 1, at the
// object base.
func attemptName(base string, n int) string {
	if n == 1 {
		return base
	}
	return objectName(fmt.Sprintf("%s-%d", base, n))
}

// createOrReplace creates obj as base, and returns the name it has. A
// Backup or BackupImport the tool created already is kept, unless it
// failed: the tool deletes its own failed object and creates the next
// attempt, base-2, base-3 and so on, so that a re-run takes the backup
// again. An object the tool didn't create is an error, and the tool never
// deletes one.
func (a *adoption) createOrReplace(ctx context.Context, sc *steps.Context, obj *unstructured.Unstructured, base string) (string, error) {
	last := 0
	for n := 1; n <= maxAttempts; n++ {
		name := attemptName(base, n)
		have, err := kube.Get(ctx, sc.Client, obj.GroupVersionKind(), obj.GetNamespace(), name)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), name, err)
		}
		if !createdByTool(have) {
			return "", fmt.Errorf("a %s %s/%s exists that the tool didn't create: rename or delete it, then run adopt again",
				obj.GetKind(), obj.GetNamespace(), name,
			)
		}
		last = n
		if have.GetDeletionTimestamp() != nil {
			continue
		}
		if s, _, _ := unstructured.NestedString(have.Object, "status", "state"); !failed(s) {
			return name, nil
		}
		uid := have.GetUID()
		if err := sc.Client.Delete(ctx, have, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) {
			return "", fmt.Errorf("delete the failed %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), name, err)
		}
		sc.Out.Actionf("deleted the failed %s %s, which the tool created", obj.GetKind(), name)
	}
	if last == maxAttempts {
		return "", fmt.Errorf("%d attempts at %s %s/%s failed: see why in their status, then delete them and run adopt again",
			maxAttempts, obj.GetKind(), obj.GetNamespace(), base,
		)
	}
	name := attemptName(base, last+1)
	obj.SetName(name)
	obj.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
	obj.SetAnnotations(map[string]string{state.CreatedByAnnotation: a.opts.MigrationID})
	if err := sc.Client.Create(ctx, obj); err != nil {
		return "", fmt.Errorf("create %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), name, err)
	}
	return name, nil
}

// failed says whether a Backup or a BackupImport in the state s failed:
// adopt stops waiting for it, and a re-run replaces it.
func failed(s string) bool {
	switch s {
	case string(backupv1alpha1.BackupStateFailed), string(backupv1alpha1.BackupStateError):
		return true
	}
	return false
}

// createdByTool says whether the tool created obj: it has both the tool's
// label and the annotation naming the migration.
func createdByTool(obj *unstructured.Unstructured) bool {
	return obj.GetLabels()[state.ManagedByLabel] == state.ManagedBy && obj.GetAnnotations()[state.CreatedByAnnotation] != ""
}

// waitSucceeded waits for the Backup or BackupImport name to succeed.
func (a *adoption) waitSucceeded(ctx context.Context, sc *steps.Context, gvk schema.GroupVersionKind, name, what string) error {
	return steps.WaitFor(ctx, sc, what, a.opts.BackupTimeout, a.opts.Poll, func(ctx context.Context) (bool, string, error) {
		obj, err := kube.Get(ctx, sc.Client, gvk, a.db.Plan.Namespace, name)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return false, "", steps.StopWaiting(fmt.Errorf("%s is gone", what))
			}
			return false, err.Error(), nil
		}
		s, _, _ := unstructured.NestedString(obj.Object, "status", "state")
		msg, _, _ := unstructured.NestedString(obj.Object, "status", "message")
		switch {
		case s == string(backupv1alpha1.BackupStateSucceeded):
			return true, s, nil
		case failed(s):
			return false, "", steps.StopWaiting(fmt.Errorf("%s is %s: %s; run adopt again to take it again", what, s, msg))
		case s == "":
			return false, "pending", nil
		default:
			return false, s, nil
		}
	})
}

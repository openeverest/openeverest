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
		name := BackupName(a.db.Plan.Name, storage)
		b := &unstructured.Unstructured{Object: map[string]any{
			"spec": map[string]any{
				"origin":     map[string]any{"type": "Instance", "instanceRef": map[string]any{"name": a.db.Plan.Name}},
				"classRef":   map[string]any{"name": class},
				"storageRef": map[string]any{"name": storage},
			},
		}}
		b.SetGroupVersionKind(backupGVK)
		b.SetNamespace(a.db.Plan.Namespace)
		b.SetName(name)
		b.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
		b.SetAnnotations(map[string]string{state.CreatedByAnnotation: a.opts.MigrationID})
		if err := createOurs(ctx, sc.Client, b); err != nil {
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
		name := ImportName(class, storage)
		bi := &unstructured.Unstructured{Object: map[string]any{
			"spec": map[string]any{
				"classRef":   map[string]any{"name": class},
				"storageRef": map[string]any{"name": storage},
			},
		}}
		bi.SetGroupVersionKind(backupImportGVK)
		bi.SetNamespace(a.db.Plan.Namespace)
		bi.SetName(name)
		bi.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
		bi.SetAnnotations(map[string]string{state.CreatedByAnnotation: a.opts.MigrationID})
		if err := createOurs(ctx, sc.Client, bi); err != nil {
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

// createOurs creates obj, unless the tool created it already: an object of
// that name the tool didn't create is an error.
func createOurs(ctx context.Context, c client.Client, obj *unstructured.Unstructured) error {
	err := c.Create(ctx, obj)
	if err == nil {
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	have, err := kube.Get(ctx, c, obj.GroupVersionKind(), obj.GetNamespace(), obj.GetName())
	if err != nil {
		return fmt.Errorf("read %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	if have.GetLabels()[state.ManagedByLabel] != state.ManagedBy {
		return fmt.Errorf("a %s %s/%s exists that the tool didn't create: rename or delete it, then run adopt again",
			obj.GetKind(), obj.GetNamespace(), obj.GetName(),
		)
	}
	return nil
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
		switch s {
		case string(backupv1alpha1.BackupStateSucceeded):
			return true, s, nil
		case string(backupv1alpha1.BackupStateFailed), string(backupv1alpha1.BackupStateError):
			return false, "", steps.StopWaiting(fmt.Errorf("%s is %s: %s", what, s, msg))
		case "":
			return false, "pending", nil
		default:
			return false, s, nil
		}
	})
}

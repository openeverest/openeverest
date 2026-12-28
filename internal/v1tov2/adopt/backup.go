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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// The kinds of the v2 backups and storages, and of the v1 backups adopt
// converts.
//
//nolint:gochecknoglobals // constants.
var (
	backupGVK        = backupv1alpha1.GroupVersion.WithKind("Backup")
	backupStorageGVK = backupv1alpha1.GroupVersion.WithKind("BackupStorage")
	v1BackupGVK      = schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseClusterBackup"}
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
	handover, err := a.handoverTime(ctx, sc)
	if err != nil {
		return err
	}
	if !handover.IsZero() && a.res.HandoverAt == nil {
		at := metav1.NewTime(handover)
		a.res.HandoverAt = &at
	}
	var repo1 string
	if a.db.Engine() == inventory.EnginePostgreSQL {
		if repo1, err = a.pgRepo1Storage(ctx, sc); err != nil {
			return err
		}
	}
	var first time.Time
	for _, storage := range storages {
		var done time.Time
		if storage == repo1 && slices.Contains(pitrStorages(a.db.Instance), storage) {
			// The operator takes a full backup to repo1 as soon as the
			// provider configured it, to create replicas from: a backup
			// of the tool's would only delay PITR. Other repositories
			// get none, so the tool takes one.
			done, err = a.waitPITRWindow(ctx, sc, storage, handover)
		} else {
			done, err = a.backupTo(ctx, sc, class, storage)
		}
		if err != nil {
			return err
		}
		first = latest(first, done)
	}
	if first.IsZero() {
		return nil
	}
	at := metav1.NewTime(first)
	a.res.FirstV2BackupAt = &at
	if !handover.IsZero() {
		sc.Out.Actionf("v2 recovers %s to any point from %s on; to none between its handover at %s and then",
			a.db.Key(), first.UTC().Format(time.RFC3339), handover.UTC().Format(time.RFC3339),
		)
	}
	return updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, _ *state.Progress) {
		dp.FirstV2BackupAt = &at
	})
}

// backupTo takes a Backup of the database to storage and waits for it. It
// returns when the backup completed, zero when the Backup doesn't say.
func (a *adoption) backupTo(ctx context.Context, sc *steps.Context, class, storage string) (time.Time, error) {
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
		return time.Time{}, err
	}
	sc.Out.Actionf("back %s up to %s: Backup %s", a.db.Key(), storage, name)
	if err := a.waitSucceeded(ctx, sc, backupGVK, name, "the backup "+name, "run adopt again to take it again"); err != nil {
		return time.Time{}, err
	}
	a.res.Backups = append(a.res.Backups, name)
	done, err := kube.Get(ctx, sc.Client, backupGVK, a.db.Plan.Namespace, name)
	if err != nil {
		return time.Time{}, fmt.Errorf("read the backup %s: %w", name, err)
	}
	return timeField(done, "status", "completedAt"), nil
}

// waitPITRWindow waits until the Instance can be recovered to a point in
// time from storage on, from after handover: the operator's first full
// backup to the repository v2 configured has completed. It returns the
// earliest point.
//
// The provider reports the window once the operator has a restorable time
// after that backup, which is the time of the last transaction committed:
// an idle database commits none, and its window doesn't open until it
// does. A full backup completed after the handover IdleGrace ago is taken
// as the start of v2's backups then, as the window would be.
func (a *adoption) waitPITRWindow(ctx context.Context, sc *steps.Context, storage string, handover time.Time) (time.Time, error) {
	var earliest time.Time
	var idle string
	what := "point-in-time recovery of " + a.db.Key() + " from " + storage
	err := steps.WaitFor(ctx, sc, what, a.opts.BackupTimeout, a.opts.Poll, func(ctx context.Context) (bool, string, error) {
		in, err := kube.Get(ctx, sc.Client, InstanceGVK(), a.db.Plan.Namespace, a.db.Plan.Name)
		if err != nil {
			return false, err.Error(), nil //nolint:nilerr // a read that fails is tried again.
		}
		pitr := storagePITRStatus(in, storage)
		st, _, _ := unstructured.NestedString(pitr, "state")
		earliest = timeField(&unstructured.Unstructured{Object: pitr}, "earliestRestorableTime")
		if st == "Available" && !earliest.IsZero() && !earliest.Before(handover) {
			return true, "from " + earliest.UTC().Format(time.RFC3339), nil
		}
		name, done, err := a.pgBackupAfter(ctx, sc, pgRepo1, handover)
		if err != nil {
			return false, err.Error(), nil //nolint:nilerr // a read that fails is tried again.
		}
		switch {
		case !done.IsZero() && time.Since(done) >= a.opts.IdleGrace:
			earliest, idle = done, name
			return true, "the full backup " + name + " completed at " + done.UTC().Format(time.RFC3339), nil
		case st != "Available":
			msg, _, _ := unstructured.NestedString(pitr, "message")
			return false, strings.TrimSpace(cmp.Or(st, "not reported") + " " + msg), nil
		default:
			return false, "the earliest point is from v1's stream, waiting for v2's first full backup", nil
		}
	})
	if err == nil && idle != "" {
		sc.Out.Actionf("%s committed no transaction since its first v2 full backup, %s: its point-in-time recovery from %s opens with the next one",
			a.db.Key(), idle, storage,
		)
	}
	return earliest, err
}

// pgRepo1 is the pgBackRest repository the PostgreSQL operator takes its
// first full backup to.
const pgRepo1 = "repo1"

// pgBackupGVK is the kind of the PostgreSQL operator's backups.
func pgBackupGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "pgv2.percona.com", Version: "v2", Kind: "PerconaPGBackup"}
}

// pgBackupAfter returns the operator's earliest backup of the database to
// repo that succeeded after since, and when it completed; zero for none.
func (a *adoption) pgBackupAfter(ctx context.Context, sc *steps.Context, repo string, since time.Time) (string, time.Time, error) {
	backups, err := kube.List(ctx, sc.Client, pgBackupGVK(), a.db.Plan.Namespace)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("list the PostgreSQL operator's backups: %w", err)
	}
	var name string
	var first time.Time
	for i := range backups {
		b := &backups[i]
		cluster, _, _ := unstructured.NestedString(b.Object, "spec", "pgCluster")
		r, _, _ := unstructured.NestedString(b.Object, "spec", "repoName")
		st, _, _ := unstructured.NestedString(b.Object, "status", "state")
		done := timeField(b, "status", "completed") // the operator's name for it
		if cluster != a.db.Plan.Name || r != repo || st != "Succeeded" || !done.After(since) {
			continue
		}
		if first.IsZero() || done.Before(first) {
			name, first = b.GetName(), done
		}
	}
	return name, first, nil
}

// pgRepoSlotMapAnnotation is the annotation of the PerconaPGCluster in
// which the PostgreSQL provider records the pgBackRest repository slot,
// from 0, of each storage.
const pgRepoSlotMapAnnotation = "migration.openeverest.io/repo-slot-map"

// pgRepo1Storage returns the storage of the PostgreSQL database that is
// pgBackRest's repo1: the provider's slot 0, or, before it records the
// slots, the Instance's first storage.
func (a *adoption) pgRepo1Storage(ctx context.Context, sc *steps.Context) (string, error) {
	cr, err := a.db.cr(ctx, sc.Client)
	if err != nil {
		return "", err
	}
	return repo1Storage(cr, a.db.Instance), nil
}

// repo1Storage returns the storage of slot 0 in the slot map of the
// PerconaPGCluster cr, or else the first storage of the Instance in.
func repo1Storage(cr, in *unstructured.Unstructured) string {
	var slots map[string]int
	if raw := cr.GetAnnotations()[pgRepoSlotMapAnnotation]; raw != "" && json.Unmarshal([]byte(raw), &slots) == nil {
		for storage, slot := range slots {
			if slot == 0 {
				return storage
			}
		}
	}
	storages, _, _ := unstructured.NestedSlice(in.Object, "spec", "backup", "storages")
	if len(storages) == 0 {
		return ""
	}
	m, _ := storages[0].(map[string]any)
	name, _, _ := unstructured.NestedString(m, "storageRef", "name")
	return name
}

// storagePITRStatus returns the point-in-time recovery status the provider
// reports on the Instance in for storage, nil for none.
func storagePITRStatus(in *unstructured.Unstructured, storage string) map[string]any {
	storages, _, _ := unstructured.NestedSlice(in.Object, "status", "backup", "storages")
	for _, s := range storages {
		m, ok := s.(map[string]any)
		if !ok || m["name"] != storage {
			continue
		}
		pitr, _, _ := unstructured.NestedMap(m, "pitr")
		return pitr
	}
	return nil
}

// pitrStorages returns the storages of the Instance in with point-in-time
// recovery enabled.
func pitrStorages(in *unstructured.Unstructured) []string {
	var out []string
	storages, _, _ := unstructured.NestedSlice(in.Object, "spec", "backup", "storages")
	for _, s := range storages {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if enabled, _, _ := unstructured.NestedBool(m, "pitr", "enabled"); !enabled {
			continue
		}
		if name, _, _ := unstructured.NestedString(m, "storageRef", "name"); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// timeField returns the RFC 3339 time at fields of obj, zero when unset or
// malformed.
func timeField(obj *unstructured.Unstructured, fields ...string) time.Time {
	s, _, _ := unstructured.NestedString(obj.Object, fields...)
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// latest returns the later of a and b.
func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// handoverTime returns when the database was handed over to its Instance,
// as the progress record says; zero when it doesn't.
func (a *adoption) handoverTime(ctx context.Context, sc *steps.Context) (time.Time, error) {
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if dp := p.Database(a.db.Plan.Namespace, a.db.Plan.Name); dp != nil && dp.HandoverAt != nil {
		return dp.HandoverAt.Time, nil
	}
	return time.Time{}, nil
}

// maxAttempts is how many Backups of one name adopt makes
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
// Backup the tool created already is kept, unless it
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

// failed says whether a Backup in the state s failed:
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

// waitSucceeded waits for the Backup name to succeed; remedy says what to
// do when it fails.
func (a *adoption) waitSucceeded(ctx context.Context, sc *steps.Context, gvk schema.GroupVersionKind, name, what, remedy string) error {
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
			return false, "", steps.StopWaiting(fmt.Errorf("%s is %s: %s; %s", what, s, msg, remedy))
		case s == "":
			return false, "pending", nil
		default:
			return false, s, nil
		}
	})
}

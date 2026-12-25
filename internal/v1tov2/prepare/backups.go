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

package prepare

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Backup states of v1.
const (
	backupSucceeded = "Succeeded"
	backupFailed    = "Failed"
	backupError     = "Error"
)

// BackupCheck is where a database stands with its backups.
type BackupCheck struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Latest is the most recent successful backup, "" for none, and
	// CompletedAt when it completed.
	Latest      string     `json:"latest,omitempty"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	// Recent is set when Latest is newer than the maximum age.
	Recent bool `json:"recent"`
	// Storage is the v1 BackupStorage a backup can be taken to, "" for
	// none, and NoStorage why there is none.
	Storage   string `json:"storage,omitempty"`
	NoStorage string `json:"noStorage,omitempty"`
	// Taken is the backup prepare took, if any.
	Taken string `json:"taken,omitempty"`
}

// Key returns namespace/name.
func (b BackupCheck) Key() string { return b.Namespace + "/" + b.Name }

// v1Backup is the part of a DatabaseClusterBackup prepare reads.
type v1Backup struct {
	name, database, storage, state string
	completed                      *time.Time
	createdBy                      string
}

// CheckBackups returns, for each database of inv, its latest successful
// backup, whether it is newer than maxAge, and the storage a backup can be
// taken to: that of its first enabled schedule, else of PITR, else of its
// latest backup, else the namespace's only BackupStorage. With a plan, only
// a storage whose v1 backups of the database adopt converts qualifies, so
// that the backup prepare takes is in v2.
func CheckBackups(ctx context.Context, c client.Reader, inv *inventory.Inventory, plan *planfile.Plan, maxAge time.Duration,
	now time.Time,
) ([]BackupCheck, error) {
	byDB := make(map[string][]v1Backup)
	for _, ns := range inv.DBNamespaces {
		list, err := kube.List(ctx, c, inventory.DatabaseClusterBackupGVK(), ns)
		if err != nil {
			return nil, err
		}
		for i := range list {
			b := readBackup(&list[i])
			byDB[ns+"/"+b.database] = append(byDB[ns+"/"+b.database], b)
		}
	}
	out := make([]BackupCheck, 0, len(inv.Databases))
	for _, db := range inv.Databases {
		chk := BackupCheck{Namespace: db.Namespace, Name: db.Name}
		var last *v1Backup
		for i, b := range byDB[db.Key()] {
			if b.state == backupSucceeded && b.completed != nil && (last == nil || b.completed.After(*last.completed)) {
				last = &byDB[db.Key()][i]
			}
		}
		if last != nil {
			chk.Latest, chk.CompletedAt = last.name, last.completed
			chk.Recent = now.Sub(*last.completed) <= maxAge
		}
		chk.Storage, chk.NoStorage = storageOf(&db, last, inv.BackupStoragesOf(db.Namespace), convertsOf(plan, db.Key()))
		out = append(out, chk)
	}
	return out, nil
}

// TakenBackups returns the DatabaseClusterBackups prepare took in the
// migration migrationID, as namespace/name, in the namespaces.
func TakenBackups(ctx context.Context, c client.Reader, namespaces []string, migrationID string) (map[string]bool, error) {
	out := make(map[string]bool)
	if migrationID == "" {
		return out, nil
	}
	for _, ns := range namespaces {
		list, err := kube.List(ctx, c, inventory.DatabaseClusterBackupGVK(), ns)
		if err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].GetAnnotations()[state.CreatedByAnnotation] == migrationID {
				out[ns+"/"+list[i].GetName()] = true
			}
		}
	}
	return out, nil
}

// convertsOf returns the storages whose v1 backups of the database key
// adopt converts, nil without a plan.
func convertsOf(plan *planfile.Plan, key string) []string {
	if plan == nil {
		return nil
	}
	for _, d := range plan.Databases {
		if d.Key() == key {
			if d.Backup == nil {
				return []string{}
			}
			return d.Backup.Converts
		}
	}
	return []string{}
}

func readBackup(u *unstructured.Unstructured) v1Backup {
	b := v1Backup{name: u.GetName(), createdBy: u.GetAnnotations()[state.CreatedByAnnotation]}
	b.database, _, _ = unstructured.NestedString(u.Object, "spec", "dbClusterName")
	b.storage, _, _ = unstructured.NestedString(u.Object, "spec", "backupStorageName")
	b.state, _, _ = unstructured.NestedString(u.Object, "status", "state")
	if s, _, _ := unstructured.NestedString(u.Object, "status", "completed"); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			t = t.UTC()
			b.completed = &t
		}
	}
	return b
}

// storageOf returns the storage to take a backup of db to, or why there
// is none: the first of its storages, its latest backup's and its
// namespace's whose backups adopt converts, every one without converts.
func storageOf(db *inventory.Database, last *v1Backup, namespace, converts []string) (string, string) {
	candidates := db.BackupTargets(namespace)
	if last != nil && last.storage != "" {
		// Before the namespace's only storage, which is last.
		at := len(candidates)
		if len(namespace) == 1 && at > 0 && candidates[at-1] == namespace[0] {
			at--
		}
		candidates = slices.Insert(candidates, at, last.storage)
	}
	for _, s := range candidates {
		if converts == nil || slices.Contains(converts, s) {
			return s, ""
		}
	}
	switch {
	case len(candidates) > 0:
		return "", fmt.Sprintf("its storage %s isn't one whose backups adopt converts to v2", candidates[0])
	case len(namespace) == 0:
		return "", "its namespace has no BackupStorage"
	default:
		return "", fmt.Sprintf("its namespace has %d BackupStorages and it uses none of them", len(namespace))
	}
}

// BackupName returns the name of the backup prepare takes of database at
// now.
func BackupName(database string, now time.Time) string {
	name := database + "-pre-v2-" + now.UTC().Format("20060102150405")
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-")
	}
	return name
}

// takeBackups takes a backup of each database of checks that has no
// recent one, through v1, which still runs, and waits for them all. A
// backup prepare took earlier in this migration, and not failed, is
// waited for rather than taken again.
func takeBackups(ctx context.Context, sc *steps.Context, o *Options, checks []BackupCheck) ([]BackupCheck, error) {
	var pending []BackupCheck
	for _, chk := range checks {
		if chk.Recent || chk.Storage == "" {
			continue
		}
		name, err := ensureBackup(ctx, sc, o, chk)
		if err != nil {
			return nil, err
		}
		chk.Taken = name
		pending = append(pending, chk)
	}
	if len(pending) == 0 {
		return nil, nil
	}
	what := fmt.Sprintf("%d backup(s) to succeed", len(pending))
	err := steps.WaitFor(ctx, sc, what, o.BackupTimeout, o.poll(), func(ctx context.Context) (bool, string, error) {
		var states []string
		done := 0
		for _, p := range pending {
			u, err := kube.Get(ctx, sc.Client, inventory.DatabaseClusterBackupGVK(), p.Namespace, p.Taken)
			if apierrors.IsNotFound(err) {
				return false, "", steps.StopWaiting(fmt.Errorf("the backup %s/%s is gone", p.Namespace, p.Taken))
			}
			if err != nil {
				return false, "", err // shown, and retried at the next poll
			}
			st := readBackup(u).state
			switch st {
			case backupSucceeded:
				done++
			case backupFailed, backupError:
				return false, "", steps.StopWaiting(fmt.Errorf(
					"the backup %s/%s of %s failed; look at it with kubectl describe, fix it in v1, and run prepare again",
					p.Namespace, p.Taken, p.Key(),
				))
			}
			if st == "" {
				st = "not started"
			}
			states = append(states, p.Key()+": "+st)
		}
		return done == len(pending), strings.Join(states, ", "), nil
	})
	return pending, err
}

// ensureBackup returns the backup of chk prepare takes: one it took earlier
// in this migration and that didn't fail, or a new one.
func ensureBackup(ctx context.Context, sc *steps.Context, o *Options, chk BackupCheck) (string, error) {
	list, err := kube.List(ctx, sc.Client, inventory.DatabaseClusterBackupGVK(), chk.Namespace)
	if err != nil {
		return "", err
	}
	var ours []v1Backup
	for i := range list {
		b := readBackup(&list[i])
		if b.database == chk.Name && b.createdBy == o.MigrationID && b.state != backupFailed && b.state != backupError {
			ours = append(ours, b)
		}
	}
	if len(ours) > 0 {
		slices.SortFunc(ours, func(a, b v1Backup) int { return cmp.Compare(b.name, a.name) })
		sc.Out.Actionf("wait for DatabaseClusterBackup %s/%s, taken earlier", chk.Namespace, ours[0].name)
		return ours[0].name, nil
	}
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(inventory.DatabaseClusterBackupGVK())
	u.SetNamespace(chk.Namespace)
	u.SetName(BackupName(chk.Name, o.now()))
	u.SetAnnotations(map[string]string{state.CreatedByAnnotation: o.MigrationID})
	u.SetLabels(map[string]string{"clusterName": chk.Name})
	if err := unstructured.SetNestedField(u.Object, chk.Name, "spec", "dbClusterName"); err != nil {
		return "", err
	}
	if err := unstructured.SetNestedField(u.Object, chk.Storage, "spec", "backupStorageName"); err != nil {
		return "", err
	}
	sc.Out.Actionf("create DatabaseClusterBackup %s/%s of %s to %s", chk.Namespace, u.GetName(), chk.Key(), chk.Storage)
	if err := sc.Client.Create(ctx, u); err != nil {
		return "", fmt.Errorf("create DatabaseClusterBackup %s/%s: %w", chk.Namespace, u.GetName(), err)
	}
	return u.GetName(), nil
}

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
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// The marks of the Percona operators' backups that the providers mirror
// to a Backup, and that the operators' schedules count the backups they
// keep by.
const (
	// backupAncestorLabel names the schedule that took a PXC or PSMDB
	// backup. The PSMDB provider mirrors a backup that has it, and both
	// operators delete the oldest backups that have it beyond what the
	// schedule keeps.
	backupAncestorLabel = "percona.com/backup-ancestor"
	// pxcBackupTypeLabel is cron on a PXC backup a schedule took, which
	// the PXC provider mirrors.
	pxcBackupTypeLabel = "percona.com/backup-type"
	pxcBackupTypeCron  = "cron"
)

// perconaBackupGVK is the kind of the backups of the engine's operator.
func perconaBackupGVK(engine inventory.Engine) (schema.GroupVersionKind, bool) {
	if engine == inventory.EnginePXC {
		return schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBClusterBackup"}, true
	}
	return operatorBackupGVK(engine)
}

// backupCluster is the cluster the backup u of the engine's operator is
// of.
func backupCluster(engine inventory.Engine, u *unstructured.Unstructured) string {
	var name string
	switch engine {
	case inventory.EnginePXC:
		name, _, _ = unstructured.NestedString(u.Object, "spec", "pxcCluster")
	case inventory.EnginePSMDB:
		name, _, _ = unstructured.NestedString(u.Object, "spec", "clusterName")
	case inventory.EnginePostgreSQL:
		name, _, _ = unstructured.NestedString(u.Object, "spec", "pgCluster")
	}
	return name
}

// marksOf returns the marks the backup u of the engine's operator has,
// those its provider mirrors it to a Backup by and its schedule keeps it
// by, empty when it has none: PSMDB's ancestor label; PXC's ancestor
// label, its backup-type label when cron, and its schedulerName; PG's
// generateName, which its operator gives the backups its schedules take.
func marksOf(engine inventory.Engine, u *unstructured.Unstructured) state.MarkRecord {
	rec := state.MarkRecord{Object: kube.RefOf(u)}
	labels := u.GetLabels()
	keep := func(k string) {
		if v, ok := labels[k]; ok {
			if rec.Labels == nil {
				rec.Labels = make(map[string]string)
			}
			rec.Labels[k] = v
		}
	}
	switch engine {
	case inventory.EnginePSMDB:
		keep(backupAncestorLabel)
	case inventory.EnginePXC:
		keep(backupAncestorLabel)
		if labels[pxcBackupTypeLabel] == pxcBackupTypeCron {
			keep(pxcBackupTypeLabel)
		}
		rec.SchedulerName, _, _ = unstructured.NestedString(u.Object, "schedulerName")
	case inventory.EnginePostgreSQL:
		rec.GenerateName = u.GetGenerateName()
	}
	return rec
}

// marked says whether rec holds a mark.
func marked(rec state.MarkRecord) bool {
	return len(rec.Labels) > 0 || rec.GenerateName != "" || rec.SchedulerName != ""
}

// describeMarks lists the marks of rec.
func describeMarks(rec state.MarkRecord) string {
	parts := make([]string, 0, len(rec.Labels)+2)
	for _, k := range slices.Sorted(maps.Keys(rec.Labels)) {
		parts = append(parts, "the label "+k)
	}
	if rec.GenerateName != "" {
		parts = append(parts, "generateName")
	}
	if rec.SchedulerName != "" {
		parts = append(parts, "schedulerName")
	}
	return strings.Join(parts, ", ")
}

// unmarkOps are the JSON patch operations that remove the marks of rec,
// after guardOps.
func unmarkOps(rec state.MarkRecord) []patchOp {
	ops := make([]patchOp, 0, len(rec.Labels)+2)
	for _, k := range slices.Sorted(maps.Keys(rec.Labels)) {
		ops = append(ops, patchOp{Op: opRemove, Path: "/metadata/labels/" + escapePointer(k)})
	}
	if rec.GenerateName != "" {
		ops = append(ops, patchOp{Op: opRemove, Path: "/metadata/generateName"})
	}
	if rec.SchedulerName != "" {
		ops = append(ops, patchOp{Op: opRemove, Path: "/schedulerName"})
	}
	return ops
}

// unmarkAttempts bounds the attempts at unmarking one backup that changes
// between its read and its patch.
const unmarkAttempts = 5

// unmarkOperatorBackups removes, from every backup of the database's
// Percona operator, the marks by which v2's provider would mirror it to
// a Backup of the same name and the operator's schedule would count it.
// v1's backups stay where v1's operator wrote them: a Backup the provider
// mirrored one to would have origin Instance and deletionPolicy Delete,
// so deleting it, or the operator's schedule rotating it, would delete
// v1's data, of a converted backup, or of one that isn't converted. The
// provider can mirror a backup once the Instance exists, so this comes
// before. It records each object's marks in the ledger before it
// removes them, for rollback to put them back.
func (a *adoption) unmarkOperatorBackups(ctx context.Context, sc *steps.Context) error {
	engine := a.db.Engine()
	gvk, ok := perconaBackupGVK(engine)
	if !ok {
		return nil
	}
	l, err := kube.List(ctx, sc.Client, gvk, a.db.Plan.Namespace)
	if kube.IsNoKind(err) {
		sc.Out.Actionf("no %s to unmark: the kind isn't served", gvk.Kind)
		return nil
	}
	if err != nil {
		return fmt.Errorf("list the %ss of %s: %w", gvk.Kind, a.db.Key(), err)
	}
	n := 0
	for i := range l {
		u := &l[i]
		if backupCluster(engine, u) != a.db.Plan.Name {
			continue
		}
		did, err := a.unmark(ctx, sc, engine, u)
		if err != nil {
			return err
		}
		if did {
			n++
		}
	}
	if n == 0 {
		sc.Out.Actionf("no backup of the operator of %s is marked for v2's provider to mirror or its schedule to keep", a.db.Key())
	}
	return nil
}

// unmark removes the marks of the operator's backup u, reading it again
// when it changed since it was read, and returns whether it removed any.
func (a *adoption) unmark(ctx context.Context, sc *steps.Context, engine inventory.Engine, u *unstructured.Unstructured) (bool, error) {
	ref := kube.RefOf(u)
	for attempt := 1; ; attempt++ {
		rec := marksOf(engine, u)
		if !marked(rec) {
			return false, nil
		}
		if err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
			l.AddRemovedMarks(rec)
			return nil
		}); err != nil {
			return false, fmt.Errorf("record the marks of %s: %w", ref, err)
		}
		raw, err := json.Marshal(append(guardOps(u), unmarkOps(rec)...))
		if err != nil {
			return false, fmt.Errorf("encode the patch of %s: %w", ref, err)
		}
		err = sc.Client.Patch(ctx, u, client.RawPatch(types.JSONPatchType, raw))
		switch {
		case err == nil:
			sc.Out.Actionf("remove %s of %s, so that v2 neither mirrors nor rotates it", describeMarks(rec), ref)
			return true, nil
		case apierrors.IsNotFound(err):
			return false, nil
		case !changed(err) || attempt == unmarkAttempts:
			return false, fmt.Errorf("remove the marks of %s: %w", ref, err)
		}
		if err := retryPause(ctx, attempt); err != nil {
			return false, err
		}
		got, err := kube.Get(ctx, sc.Client, ref.GroupVersionKind(), ref.Namespace, ref.Name)
		if apierrors.IsNotFound(err) || (err == nil && got.GetUID() != ref.UID) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read %s again: %w", ref, err)
		}
		u = got
	}
}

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

package plan

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blang/semver/v4"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// backupPaths are the fields of v1's backups in the Percona custom
// resource of each engine: its storages, its schedules and its
// point-in-time recovery. PostgreSQL has none: it keeps its pgBackRest
// repositories, which its CRD requires.
//
//nolint:gochecknoglobals // immutable lookup table
var backupPaths = map[inventory.Engine]struct{ storages, schedules, pitr string }{
	inventory.EnginePXC:   {"/spec/backup/storages", "/spec/backup/schedule", "/spec/backup/pitr"},
	inventory.EnginePSMDB: {"/spec/backup/storages", "/spec/backup/tasks", "/spec/backup/pitr/enabled"},
}

// initContainers are the StatefulSet and init container whose image switch
// pins, per engine, as a suffix of the cluster's name and a container name.
//
//nolint:gochecknoglobals // immutable lookup table
var initContainers = map[inventory.Engine]struct{ suffix, container string }{
	inventory.EnginePXC:   {"-pxc", "pxc-init"},
	inventory.EnginePSMDB: {"-rs0", "mongo-init"},
}

// databasePlan returns what the migration does with db, whose Instance is
// inst and which provider, the chosen release of its engine's provider,
// adopts.
func databasePlan(ctx context.Context, c client.Reader, db *inventory.Database, inst *oecorev1.Instance,
	provider string, inv *inventory.Inventory, converted []string,
) (planfile.DatabasePlan, error) {
	p := planfile.DatabasePlan{
		Namespace: db.Namespace, Name: db.Name, Engine: string(db.Engine),
		Instance: planfile.InstancePath(db.Namespace, db.Name), Handover: []kube.ObjRef{},
	}
	if db.Percona != nil && db.Percona.Object != nil {
		cr := db.Percona.Object
		p.Handover = append(p.Handover, kube.RefOf(cr))
		p.StripPaths = stripPaths(db.Engine, cr, inst)
	}
	if field := ledger.InitImageField(db.Engine); field != "" {
		image, err := initImage(ctx, c, db)
		if err != nil {
			return p, err
		}
		p.InitImagePin = &planfile.PinPlan{Field: field, Image: image}
	}
	p.Restarts = restarts(db, provider)
	p.Backup = backupPlan(db, inst, inv.Backups, inv.BackupStoragesOf(db.Namespace), converted)
	p.PITR = pitrPlan(db, inv.Backups)
	return p, nil
}

// pitrPlan returns what adoption does to the point-in-time recovery of db,
// nil when v1 has none: v2 starts a stream of its own, from its first full
// backup, which takes about as long as v1's last successful backup of db.
func pitrPlan(db *inventory.Database, backups []inventory.DatabaseClusterBackup) *planfile.PITRPlan {
	if !db.Backup.PITR.Enabled {
		return nil
	}
	p := &planfile.PITRPlan{Storage: db.Backup.PITR.BackupStorageName}
	var last *inventory.DatabaseClusterBackup
	for i := range backups {
		b := &backups[i]
		if b.Namespace != db.Namespace || b.Database != db.Name || b.State != "Succeeded" || b.Duration() == 0 {
			continue
		}
		if last == nil || b.Completed.After(*last.Completed) {
			last = b
		}
	}
	if last != nil {
		p.LastBackupSeconds = int64(last.Duration().Round(time.Second) / time.Second)
	}
	return p
}

// stripPaths returns the fields of v1's backups in cr, the Percona custom
// resource of an engine, that the provider doesn't render for inst: adopt
// removes them as it hands cr over, or v1's operator configuration would
// stay, e.g. its schedules running next to the provider's. It leaves out
// every field the provider renders, which removing would roll the
// database twice, and v1's PMM: adopt turns it off when inst has no
// monitoring, and the provider renders it otherwise.
func stripPaths(engine inventory.Engine, cr *unstructured.Unstructured, inst *oecorev1.Instance) []string {
	bp, ok := backupPaths[engine]
	if !ok {
		return nil
	}
	storages, schedules, pitr := renderedBackup(engine, inst)
	var paths []string
	if storages == nil {
		paths = append(paths, bp.storages)
	} else {
		// The provider renders the storages of inst, by name: v1's other
		// storages are left to remove.
		v1, _, _ := unstructured.NestedMap(cr.Object, pointerFields(bp.storages)...)
		for _, name := range slices.Sorted(maps.Keys(v1)) {
			if !slices.Contains(storages, name) {
				paths = append(paths, bp.storages+"/"+escapePointer(name))
			}
		}
	}
	if !schedules {
		paths = append(paths, bp.schedules)
	}
	// PXC renders its point-in-time recovery, enabled or not, with every
	// backup configuration; PSMDB renders whether it's enabled only when it
	// is.
	if (engine == inventory.EnginePXC && storages == nil) || (engine == inventory.EnginePSMDB && !pitr) {
		paths = append(paths, bp.pitr)
	}
	return slices.DeleteFunc(paths, func(path string) bool {
		_, ok, _ := unstructured.NestedFieldNoCopy(cr.Object, pointerFields(path)...)
		return !ok
	})
}

// renderedBackup returns the backup configuration the provider of engine
// renders for inst: the names of its storages, nil for none, and whether
// it has a schedule and point-in-time recovery. PSMDB's provider renders
// a disabled schedule too, as a disabled task, so that turning it off
// keeps it; PXC's renders only the enabled ones.
func renderedBackup(engine inventory.Engine, inst *oecorev1.Instance) ([]string, bool, bool) {
	if inst == nil || inst.Spec.Backup == nil || !inst.Spec.Backup.Enabled {
		return nil, false, false
	}
	var storages []string
	schedules, pitr := false, false
	for _, s := range inst.Spec.Backup.Storages {
		storages = append(storages, s.StorageRef.Name)
		schedules = schedules || slices.ContainsFunc(s.Schedules, func(s oecorev1.InstanceBackupSchedule) bool {
			return s.Enabled || engine == inventory.EnginePSMDB
		})
		pitr = pitr || (s.PITR != nil && s.PITR.Enabled)
	}
	return storages, schedules, pitr
}

// pointerFields returns the fields of a JSON pointer.
func pointerFields(pointer string) []string {
	fields := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	for i, f := range fields {
		fields[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(f)
	}
	return fields
}

// escapePointer escapes a field for a JSON pointer.
func escapePointer(field string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(field)
}

// backupPlan returns the backups adopt takes of db and converts, nil for
// none. adopt converts the v1 backups of db in the storages of its
// successful backups, and in those prepare may take one to, among the
// storages the migration converts.
func backupPlan(db *inventory.Database, inst *oecorev1.Instance, backups []inventory.DatabaseClusterBackup,
	namespaceStorages, converted []string,
) *planfile.BackupPlan {
	bp := &planfile.BackupPlan{}
	if inst != nil && inst.Spec.Backup != nil {
		for _, s := range inst.Spec.Backup.Storages {
			bp.Storages = append(bp.Storages, s.StorageRef.Name)
		}
	}
	for _, b := range backups {
		if b.Namespace == db.Namespace && b.Database == db.Name && b.State == "Succeeded" && b.BackupStorageName != "" {
			bp.Converts = append(bp.Converts, b.BackupStorageName)
		}
	}
	bp.Converts = append(bp.Converts, db.BackupTargets(namespaceStorages)...)
	bp.Converts = slices.DeleteFunc(bp.Converts, func(s string) bool { return !slices.Contains(converted, s) })
	if len(bp.Storages)+len(bp.Converts) == 0 {
		return nil
	}
	slices.Sort(bp.Converts)
	bp.Converts = slices.Compact(bp.Converts)
	return bp
}

// initImage returns the init image the cluster of db runs, "" when its
// StatefulSet isn't found: switch reads it then.
func initImage(ctx context.Context, c client.Reader, db *inventory.Database) (string, error) {
	ic, ok := initContainers[db.Engine]
	if !ok {
		return "", nil
	}
	var sts appsv1.StatefulSet
	err := c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: db.Name + ic.suffix}, &sts)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get the StatefulSet of %s: %w", db.Key(), err)
	}
	for _, ctr := range sts.Spec.Template.Spec.InitContainers {
		if ctr.Name == ic.container {
			return ctr.Image, nil
		}
	}
	return "", nil
}

// restartReason is a change adoption makes to the pod templates of an
// engine's clusters, which restarts their pods, until a release of the
// provider fixes it.
type restartReason struct {
	// Reason says what changes.
	Reason string
	// Issue is the provider's issue about it.
	Issue string
	// FixedIn is the first release of the provider that no longer makes
	// the change. It is empty while no release has the fix: set it when
	// one ships, and the plan of a database adopted by that release or a
	// later one leaves the reason out.
	FixedIn string
}

// restartReasons are the changes adoption makes to the pod templates of each
// engine's clusters, besides the provider's labels, which every release
// sets.
//
//nolint:gochecknoglobals // immutable lookup table
var restartReasons = map[inventory.Engine][]restartReason{
	inventory.EnginePostgreSQL: {
		{
			Reason: "the provider sets the requests from the limits",
			Issue:  "https://github.com/openeverest/provider-percona-postgresql/issues/150",
		},
		{
			Reason: "the pgBackRest image changes",
			Issue:  "https://github.com/openeverest/provider-percona-postgresql/issues/151",
		},
	},
}

// appliesTo reports whether provider, a release of the engine's provider,
// makes the change: it is older than FixedIn, or FixedIn is empty. A
// release that isn't a SemVer version makes it, to be safe.
func (r restartReason) appliesTo(provider string) bool {
	if r.FixedIn == "" {
		return true
	}
	fixed, err := semver.Parse(r.FixedIn)
	if err != nil {
		return true
	}
	v, err := semver.ParseTolerant(provider)
	return err != nil || v.LT(fixed)
}

// restarts returns what adopting db restarts, with provider the chosen
// release of its engine's provider: every pod of the cluster, once, as
// the provider relabels them.
func restarts(db *inventory.Database, provider string) planfile.RestartImpact {
	r := planfile.RestartImpact{Replicas: int(db.Replicas), Reasons: []string{"the provider sets its own labels on the pods"}}
	pods := int(db.Replicas)
	if db.Sharding != nil {
		pods = int(db.Replicas)*int(max(db.Sharding.Shards, 1)) + int(db.Sharding.ConfigServerReplicas)
	}
	if db.Proxy.Replicas != nil {
		pods += int(*db.Proxy.Replicas)
	}
	r.Pods = pods
	for _, reason := range restartReasons[db.Engine] {
		if reason.appliesTo(provider) {
			r.Reasons = append(r.Reasons, reason.Reason)
		}
	}
	if db.Engine == inventory.EnginePSMDB && db.Sharding != nil {
		r.Reasons = append(r.Reasons, "the config servers get a mongod.conf ConfigMap")
		// A release with a default of its own gets the operator's
		// anti-affinity written out by the conversion.
		if !providers.SchedulingAt(providers.PSMDB, provider).OwnDefault {
			r.Reasons = append(r.Reasons, "mongos loses v1's required pod anti-affinity")
		}
	}
	r.SingleReplica = db.Replicas == 1
	return r
}

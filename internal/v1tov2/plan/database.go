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
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
)

// stripPaths are the fields of each engine's Percona custom resource that
// adopt removes as it hands the resource over: those of v1's backups and
// PMM, which v1's operator wrote and the provider's server-side apply
// wouldn't remove. PostgreSQL keeps its pgBackRest repositories, which its
// CRD requires, and spec.users[].secretName
// (provider-percona-postgresql#138).
//
//nolint:gochecknoglobals // immutable lookup table
var stripPaths = map[inventory.Engine][]string{
	inventory.EnginePXC:        {"/spec/backup/storages", "/spec/backup/schedule", "/spec/backup/pitr", pmmPath},
	inventory.EnginePSMDB:      {"/spec/backup/storages", "/spec/backup/tasks", "/spec/backup/pitr", pmmPath},
	inventory.EnginePostgreSQL: {pmmPath},
}

// pmmPath is the field of v1's PMM client in every Percona custom resource.
const pmmPath = "/spec/pmm"

// initContainers are the StatefulSet and init container whose image switch
// pins, per engine, as a suffix of the cluster's name and a container name.
//
//nolint:gochecknoglobals // immutable lookup table
var initContainers = map[inventory.Engine]struct{ suffix, container string }{
	inventory.EnginePXC:   {"-pxc", "pxc-init"},
	inventory.EnginePSMDB: {"-rs0", "mongo-init"},
}

// databasePlan returns what the migration does with db, whose Instance is
// inst.
func databasePlan(ctx context.Context, c client.Reader, db *inventory.Database, inst *corev1alpha1.Instance,
	backups []inventory.DatabaseClusterBackup,
) (planfile.DatabasePlan, error) {
	p := planfile.DatabasePlan{
		Namespace: db.Namespace, Name: db.Name, Engine: string(db.Engine),
		Instance: planfile.InstancePath(db.Namespace, db.Name), Handover: []kube.ObjRef{},
	}
	if db.Percona != nil && db.Percona.Object != nil {
		cr := db.Percona.Object
		p.Handover = append(p.Handover, kube.RefOf(cr))
		for _, path := range stripPaths[db.Engine] {
			fields := strings.Split(strings.TrimPrefix(path, "/"), "/")
			if _, ok, _ := unstructured.NestedFieldNoCopy(cr.Object, fields...); ok {
				p.StripPaths = append(p.StripPaths, path)
			}
		}
	}
	if field := ledger.InitImageField(db.Engine); field != "" {
		image, err := initImage(ctx, c, db)
		if err != nil {
			return p, err
		}
		p.InitImagePin = &planfile.PinPlan{Field: field, Image: image}
	}
	p.Restarts = restarts(db)
	p.Backup = backupPlan(db, inst, backups)
	return p, nil
}

// backupPlan returns the backups adopt takes of db and imports, nil for
// none.
func backupPlan(db *inventory.Database, inst *corev1alpha1.Instance, backups []inventory.DatabaseClusterBackup) *planfile.BackupPlan {
	bp := &planfile.BackupPlan{}
	if inst != nil && inst.Spec.Backup != nil {
		for _, s := range inst.Spec.Backup.Storages {
			bp.Storages = append(bp.Storages, s.StorageRef.Name)
		}
	}
	for _, b := range backups {
		if b.Namespace == db.Namespace && b.Database == db.Name && b.State == "Succeeded" && b.BackupStorageName != "" {
			bp.Imports = append(bp.Imports, ImportName(b.BackupStorageName))
		}
	}
	if len(bp.Storages)+len(bp.Imports) == 0 {
		return nil
	}
	slices.Sort(bp.Imports)
	bp.Imports = slices.Compact(bp.Imports)
	return bp
}

// ImportName returns the name of the BackupImport of the v1 backups of
// storage.
func ImportName(storage string) string {
	return "v1-" + storage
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

// restarts returns what adopting db restarts: every pod of the cluster,
// once, as the provider relabels them.
func restarts(db *inventory.Database) planfile.RestartImpact {
	r := planfile.RestartImpact{Replicas: int(db.Replicas), Reasons: []string{"the provider sets its own labels on the pods"}}
	pods := int(db.Replicas)
	if db.Sharding != nil {
		pods = int(db.Replicas)*int(max(db.Sharding.Shards, 1)) + int(db.Sharding.ConfigServerReplicas)
	}
	if db.Proxy.Replicas != nil {
		pods += int(*db.Proxy.Replicas)
	}
	r.Pods = pods
	switch db.Engine {
	case inventory.EnginePostgreSQL:
		r.Reasons = append(r.Reasons, "the provider sets the requests from the limits", "the pgBackRest image changes")
	case inventory.EnginePSMDB:
		if db.Sharding != nil {
			r.Reasons = append(r.Reasons, "the config servers get a mongod.conf ConfigMap", "mongos loses v1's required pod anti-affinity")
		}
	case inventory.EnginePXC:
	}
	r.SingleReplica = db.Replicas == 1
	return r
}

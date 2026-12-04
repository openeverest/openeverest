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

package rbac

import (
	"context"
	"errors"
	"fmt"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	apicommon "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// GetRestore returns a specific restore by namespace and name, gated by RBAC
// on the instance it targets. A restore not found and a restore the caller
// isn't authorized for are answered alike, so a name cannot be probed for
// existence.
func (h *rbacHandler) GetRestore(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.Restore, error) {
	if err := h.requireDeclared(ctx, cluster, namespace, rbac.ResourceRestores, rbac.ActionRead); err != nil {
		return nil, err
	}
	restore, err := h.next.GetRestore(ctx, cluster, namespace, name)
	if err != nil {
		return nil, h.fetchError(ctx, fmt.Errorf("GetRestore failed: %w", err), cluster, rbac.ActionRead, rbac.ResourceRestores)
	}
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, restore.Spec.InstanceRef.Name)
	if err := h.requireFetched(ctx, rbac.ResourceRestores, rbac.ActionRead, object); err != nil {
		return nil, err
	}
	return restore, nil
}

// CreateRestore creates a new restore, gated by RBAC on the instance it targets.
// InstanceRef is a value, not a pointer, so a request body with no instanceRef decodes to an empty name.
// Fail closed on that rather than build an object like "cluster/ns/" that a namespace-wide wildcard grant
// would match despite naming no real instance.
func (h *rbacHandler) CreateRestore(ctx context.Context, cluster string, restore *backupv1alpha1.Restore) (*backupv1alpha1.Restore, error) {
	if restore.Spec.InstanceRef.Name == "" {
		return nil, noInstanceNamed("spec.instanceRef.name")
	}
	object := rbac.ClusterNamespacedObjectName(cluster, restore.GetNamespace(), restore.Spec.InstanceRef.Name)
	if err := h.require(ctx, rbac.ResourceRestores, rbac.ActionCreate, object); err != nil {
		return nil, err
	}
	if err := h.ensureDataSourceReadable(ctx, cluster, restore.GetNamespace(), restore.Spec.InstanceRef.Name, restore.Spec.DataSource); err != nil {
		return nil, err
	}
	return h.next.CreateRestore(ctx, cluster, restore)
}

// DeleteRestore deletes a restore by namespace and name, gated by RBAC on the
// instance it targets. Same not-found/denied collapsing as GetRestore.
func (h *rbacHandler) DeleteRestore(ctx context.Context, cluster, namespace, name string) error {
	if err := h.requireDeclared(ctx, cluster, namespace, rbac.ResourceRestores, rbac.ActionDelete); err != nil {
		return err
	}
	restore, err := h.next.GetRestore(ctx, cluster, namespace, name)
	if err != nil {
		return h.fetchError(ctx, fmt.Errorf("GetRestore failed: %w", err), cluster, rbac.ActionDelete, rbac.ResourceRestores)
	}
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, restore.Spec.InstanceRef.Name)
	if err := h.requireFetched(ctx, rbac.ResourceRestores, rbac.ActionDelete, object); err != nil {
		return err
	}
	return h.next.DeleteRestore(ctx, cluster, namespace, name)
}

// dataSourceField is the path of the data source in the restores and
// instances that have one.
const dataSourceField = "spec.dataSource"

// noInstanceNamed is the denial of an empty instance reference at field: a
// namespace-wide grant would match it, but it names no instance.
func noInstanceNamed(field string) error {
	return NewDeniedError(handlers.Cause{
		Reason:  handlers.ReasonReferenceNotPermitted,
		Message: "names no instance",
		Field:   field,
	})
}

// ensureDataSourceReadable checks the caller may read the backups a restore or
// a new instance is seeded from. Backups are keyed by the instance they belong
// to, so a backup reference is resolved through GetBackup, which also answers
// a missing backup as denied. A PITR source with no instanceRef recovers
// target's own stream, as StreamSource defaults it.
// Seeding target from another instance also needs read-connection on it.
// Presets pass an empty target, so their PITR source must name an instance.
// Every check runs, and the denial names all that fail.
func (h *rbacHandler) ensureDataSourceReadable(ctx context.Context, cluster, namespace, target string, dataSource backupv1alpha1.DataSource) error {
	var denied denials
	if dataSource.Backup != nil {
		const field = dataSourceField + ".backup.backupRef.name"
		backup, err := h.GetBackup(ctx, cluster, namespace, dataSource.Backup.BackupRef.Name)
		switch {
		case errors.Is(err, ErrInsufficientPermissions):
			denied.errs = append(denied.errs, withField(err, field))
		case err != nil:
			return err
		default:
			if ref := backup.Spec.Origin.InstanceRef; ref != nil {
				if err := denied.add(h.ensureBackupSourceReadable(ctx, cluster, namespace, target, ref.Name, field)); err != nil {
					return err
				}
			}
		}
	}
	if pitr := dataSource.PointInTime; pitr != nil {
		if err := denied.add(h.ensurePointInTimeReadable(ctx, cluster, namespace, target, *pitr)); err != nil {
			return err
		}
	}
	return denied.err()
}

// ensurePointInTimeReadable checks the caller may read the storage and the
// stream a PITR data source recovers from. It reads nothing, so reviews of
// a preset copy run it too.
func (h *rbacHandler) ensurePointInTimeReadable(ctx context.Context, cluster, namespace, target string, pitr backupv1alpha1.DataSourcePointInTime) error {
	const source = dataSourceField + ".pointInTime.source"
	var denied denials
	storageObject := rbac.ClusterNamespacedObjectName(cluster, namespace, pitr.Source.StorageRef.Name)
	if err := denied.add(h.requireRef(ctx, source+".storageRef.name", rbac.ResourceBackupStorages, rbac.ActionRead, storageObject)); err != nil {
		return err
	}
	if err := denied.add(h.ensureStreamReadable(ctx, cluster, namespace, target, pitr.Source.InstanceRef)); err != nil {
		return err
	}
	return denied.err()
}

// ensureBackupSourceReadable checks the caller may read the connection details
// of source, the instance a backup referenced at field was taken from, when
// target is seeded from a different instance. The source's data and DB
// users end up in target, and some providers copy its users secret too, so
// this follows the same reasoning as ensureUserSecretReadable. Restoring an
// instance from its own backups needs no extra permission. The source is
// read from the backup, not from the request, so a denial does not name it.
func (h *rbacHandler) ensureBackupSourceReadable(ctx context.Context, cluster, namespace, target, source, field string) error {
	// An empty source names no instance, but a namespace-wide grant would match it.
	if source == "" {
		return noInstanceNamed(field)
	}
	if source == target {
		return nil
	}
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, source)
	unnamed := grant{reason: handlers.ReasonReferenceNotPermitted, field: field, unnamed: true}
	return h.check(ctx, unnamed, rbac.ResourceInstances, rbac.ActionReadConnection, object)
}

// ensureStreamReadable checks the caller may read the backups of the
// instance whose stream a PITR source recovers, ref or, without one, target.
func (h *rbacHandler) ensureStreamReadable(ctx context.Context, cluster, namespace, target string, ref *apicommon.ObjectRef) error {
	const field = dataSourceField + ".pointInTime.source.instanceRef.name"
	sourceInstance := target
	if ref != nil {
		sourceInstance = ref.Name
	}
	// An empty source names no instance, but a namespace-wide grant would match it.
	if sourceInstance == "" {
		return noInstanceNamed(field)
	}
	backupsObject := rbac.ClusterNamespacedObjectName(cluster, namespace, sourceInstance)
	if sourceInstance == target {
		// The instance's own stream needs no reference.
		return h.requireAt(ctx, dataSourceField+".pointInTime", rbac.ResourceBackups, rbac.ActionRead, backupsObject)
	}
	// Seeding target from another instance also needs read-connection on
	// it, as for ensureBackupSourceReadable.
	var denied denials
	if err := denied.add(h.requireRef(ctx, field, rbac.ResourceInstances, rbac.ActionReadConnection, backupsObject)); err != nil {
		return err
	}
	if err := denied.add(h.requireRef(ctx, field, rbac.ResourceBackups, rbac.ActionRead, backupsObject)); err != nil {
		return err
	}
	return denied.err()
}

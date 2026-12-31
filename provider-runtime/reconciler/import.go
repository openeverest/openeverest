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

package reconciler

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	"github.com/openeverest/openeverest/api/v2/contract"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// backupImportReconciler reconciles BackupImport CRs and creates
// Backup CR deduped on (storageRef, path) so re-running BackupImport is
// idempotent.
type backupImportReconciler struct {
	client       client.Client
	importer     controller.BackupImporter
	providerName string
}

func setupBackupImportReconciler(mgr ctrl.Manager, bi controller.BackupImporter, providerName string) error {
	r := &backupImportReconciler{
		client:       mgr.GetClient(),
		importer:     bi,
		providerName: providerName,
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&backupv1.BackupImport{}).
		Watches(&backupv1.BackupClass{},
			handler.EnqueueRequestsFromMapFunc(r.importsForClass),
			builder.WithPredicates(existenceChanged()),
		).
		Watches(&backupv1.BackupStorage{},
			handler.EnqueueRequestsFromMapFunc(r.importsForStorage),
			builder.WithPredicates(acceptanceChanged()),
		).
		WatchesMetadata(&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.importsForSecret),
			builder.WithPredicates(existenceChanged()),
		).
		Named(providerName + "-backup-import").
		Complete(r)
}

func (r *backupImportReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	imp := &backupv1.BackupImport{}
	if err := r.client.Get(ctx, req.NamespacedName, imp); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}

	if !imp.DeletionTimestamp.IsZero() {
		return reconcile.Result{}, nil
	}

	ours, err := resolveImportOwnership(ctx, r.client, imp, r.providerName)
	if err != nil {
		return reconcile.Result{}, err
	}
	if !ours {
		return reconcile.Result{}, nil
	}

	// Succeeded and Failed are terminal states, so we don't re-run the import.
	if imp.Status.State == backupv1.BackupImportStateSucceeded ||
		imp.Status.State == backupv1.BackupImportStateFailed {
		return reconcile.Result{}, nil
	}

	missing, err := missingBackupStorage(ctx, r.client, imp.Namespace, imp.Spec.StorageRef.Name)
	if err != nil {
		return r.updateErrorStatus(ctx, imp, err)
	}
	if missing.reason != "" {
		imp.Status.State = backupv1.BackupImportStatePending
		imp.Status.Message = missing.message
		imp.Status.ObservedGeneration = imp.Generation
		return reconcile.Result{}, r.client.Status().Update(ctx, imp)
	}

	storage := &backupv1.BackupStorage{}
	if err := r.client.Get(ctx, client.ObjectKey{
		Namespace: imp.Namespace,
		Name:      imp.Spec.StorageRef.Name,
	}, storage,
	); err != nil {
		return r.updateErrorStatus(ctx, imp, fmt.Errorf("failed to get BackupStorage %q: %w", imp.Spec.StorageRef.Name, err))
	}

	// Listing a large bucket takes a while: say so before it starts.
	if imp.Status.State != backupv1.BackupImportStateRunning {
		imp.Status.State = backupv1.BackupImportStateRunning
		imp.Status.Message = fmt.Sprintf("discovering backups in BackupStorage %s", storage.Name)
		imp.Status.ObservedGeneration = imp.Generation
		if err := r.client.Status().Update(ctx, imp); err != nil {
			return reconcile.Result{}, err
		}
	}

	result, err := r.importer.ImportBackups(ctx, imp, storage)
	if err != nil {
		return r.updateErrorStatus(ctx, imp, fmt.Errorf("failed to import backups: %w", err))
	}

	return r.applyImportResult(ctx, imp, storage, result)
}

// applyImportResult records a terminal failure or creates the discovered
// Backups and marks the import Succeeded.
func (r *backupImportReconciler) applyImportResult(
	ctx context.Context,
	imp *backupv1.BackupImport,
	storage *backupv1.BackupStorage,
	result controller.BackupImportExecutionStatus,
) (reconcile.Result, error) {
	switch result.State {
	case backupv1.BackupImportStateError:
		return r.updateErrorStatus(ctx, imp, fmt.Errorf("importer returned transient error: %s", result.Message))
	case backupv1.BackupImportStateFailed:
		// The provider observed a terminal, non-retryable condition.
		// Record it and stop; the spec is immutable, so the import
		// re-runs only if the CR is recreated.
		imp.Status.State = result.State
		imp.Status.Message = result.Message
		imp.Status.ObservedGeneration = imp.Generation
		if err := r.client.Status().Update(ctx, imp); err != nil {
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	case backupv1.BackupImportStateSucceeded:
		imp.Status.DiscoveredCount = int32(len(result.Backups)) //nolint:gosec // count is bounded by storage listing

		toCreate, err := r.dedupBackups(ctx, storage, result.Backups)
		if err != nil {
			return r.updateErrorStatus(ctx, imp, fmt.Errorf("failed to dedup backups: %w", err))
		}

		created, err := r.createBackups(ctx, imp, toCreate)
		if err != nil {
			imp.Status.CreatedCount = int32(created) //nolint:gosec // count is bounded by discovered
			return r.updateErrorStatus(ctx, imp, fmt.Errorf("failed to create backups: %w", err))
		}

		imp.Status.State = result.State
		imp.Status.Message = result.Message
		imp.Status.CreatedCount = int32(created) //nolint:gosec // count is bounded by discovered
		imp.Status.ObservedGeneration = imp.Generation
		if err := r.client.Status().Update(ctx, imp); err != nil {
			return reconcile.Result{}, err
		}

		log.FromContext(ctx).Info("backup import completed", "discovered", len(result.Backups), "created", created)
		return reconcile.Result{}, nil
	default:
		// The unknown state is reported as an error.
		return r.updateErrorStatus(ctx, imp, fmt.Errorf("importer returned unknown state %q", result.State))
	}
}

// updateErrorStatus records a transient error on the BackupImport status and returns
// the cause so the controller requeues with backoff.
func (r *backupImportReconciler) updateErrorStatus(
	ctx context.Context,
	imp *backupv1.BackupImport,
	cause error,
) (reconcile.Result, error) {
	imp.Status.State = backupv1.BackupImportStateError
	imp.Status.Message = cause.Error()
	imp.Status.ObservedGeneration = imp.Generation
	_ = r.client.Status().Update(ctx, imp)
	return reconcile.Result{}, cause
}

type storageIdentity struct {
	namespace string
	name      string
}

// dedupBackups filters out the discovered backups whose data the storage's
// namespace already tracks: an external Backup with the same (storageRef,
// external.path) pair, or data under a directory an Instance backs up to on
// the storage.
//
// While the Instance exists, everything under its directory is skipped. That
// includes backups no Backup records, such as those the engine took on its
// own and those of a Backup deleted with deletionPolicy Retain: in the bucket
// the two look the same.
//
// Once the Instance is gone, its directory is still skipped as a whole as
// long as one of its Backups is left, because a Backup records only that
// directory in status.path and not where its own data is. The data is
// imported when none of them are left.
func (r *backupImportReconciler) dedupBackups(
	ctx context.Context,
	storage *backupv1.BackupStorage,
	backups []*backupv1.Backup,
) ([]*backupv1.Backup, error) {
	style := controller.BackupPathStyleOf(r.importer)
	sharedStorages, err := r.sharedStorageIdentities(ctx, storage)
	if err != nil {
		return nil, err
	}
	seen, instanceDirs, err := r.existingBackups(ctx, storage, style, sharedStorages)
	if err != nil {
		return nil, err
	}
	dirs, err := r.instanceBackupDirs(ctx, storage, style, sharedStorages)
	if err != nil {
		return nil, err
	}
	instanceDirs = append(instanceDirs, dirs...)
	keyPrefix := backupv1.BackupKeyPrefix(style, storage.Spec.Location)

	toCreate := make([]*backupv1.Backup, 0, len(backups))
	for _, backup := range backups {
		if backup == nil {
			continue
		}

		ext := backup.Spec.Origin.External
		if ext != nil && isOtherNamespacePath(ext.Path, style, storage.Namespace) {
			continue
		}
		if ext != nil && backup.Spec.StorageRef.Name == storage.Name && underAny(keyPrefix+ext.Path, instanceDirs) {
			continue
		}

		key := externalBackupKey(backup.Spec.StorageRef.Name, ext)
		if key != "" {
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
		}

		toCreate = append(toCreate, backup)
	}
	return toCreate, nil
}

// sharedStorageIdentities lists the BackupStorages in every namespace that
// point at the same bucket and prefix as storage. A BackupImport must not
// import the data of an Instance that backs up to one of these shared
// storages, even when that Instance lives in another namespace.
func (r *backupImportReconciler) sharedStorageIdentities(
	ctx context.Context,
	storage *backupv1.BackupStorage,
) ([]storageIdentity, error) {
	list := &backupv1.BackupStorageList{}
	if err := r.client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list BackupStorages: %w", err)
	}

	identities := make([]storageIdentity, 0, 1)
	found := false
	for i := range list.Items {
		s := &list.Items[i]
		if !sameStorageLocation(s.Spec.Location, storage.Spec.Location) {
			continue
		}
		identities = append(identities, storageIdentity{namespace: s.Namespace, name: s.Name})
		if s.Namespace == storage.Namespace && s.Name == storage.Name {
			found = true
		}
	}
	if !found {
		identities = append(identities, storageIdentity{namespace: storage.Namespace, name: storage.Name})
	}
	return identities, nil
}

func sameStorageLocation(a, b backupv1.BackupStorageLocation) bool {
	if a.ObjectStore == nil || b.ObjectStore == nil {
		return a.ObjectStore == b.ObjectStore
	}
	return a.ObjectStore.Bucket == b.ObjectStore.Bucket && a.ObjectStore.Prefix == b.ObjectStore.Prefix
}

func hasStorageIdentity(identities []storageIdentity, namespace, name string) bool {
	for _, id := range identities {
		if id.namespace == namespace && id.name == name {
			return true
		}
	}
	return false
}

// existingBackups lists the Backups already present in the storage's
// namespace. It indexes the external ones by their (storageRef,
// external.path) identity, and returns the directories that the Instances'
// Backups on the shared storages write to, laid out in style, so dedupBackups
// can skip data that is already tracked.
func (r *backupImportReconciler) existingBackups(
	ctx context.Context,
	storage *backupv1.BackupStorage,
	style backupv1.BackupPathStyle,
	sharedStorages []storageIdentity,
) (map[string]struct{}, []string, error) {
	list := &backupv1.BackupList{}
	if err := r.client.List(ctx, list); err != nil {
		return nil, nil, fmt.Errorf("list existing Backups: %w", err)
	}

	index := make(map[string]struct{}, len(list.Items))
	var instanceDirs []string
	for i := range list.Items {
		b := &list.Items[i]
		if key := externalBackupKey(b.Spec.StorageRef.Name, b.Spec.Origin.External); key != "" {
			if b.Namespace == storage.Namespace {
				index[key] = struct{}{}
			}
			continue
		}
		if b.Status.Path != "" && hasStorageIdentity(sharedStorages, b.Namespace, b.Spec.StorageRef.Name) {
			instanceDirs = append(instanceDirs, style.Apply(b.Status.Path))
		}
	}
	return index, instanceDirs, nil
}

// instanceBackupDirs returns the directories the Instances on the shared
// storages back up to: the location each reports in status.backup.storages,
// and the path core assigns it there, which also covers an Instance that has
// not reported one yet. Both are laid out in style.
func (r *backupImportReconciler) instanceBackupDirs(
	ctx context.Context,
	storage *backupv1.BackupStorage,
	style backupv1.BackupPathStyle,
	sharedStorages []storageIdentity,
) ([]string, error) {
	list := &oecorev1.InstanceList{}
	if err := r.client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list Instances: %w", err)
	}

	dirs := make([]string, 0, len(list.Items))
	for i := range list.Items {
		in := &list.Items[i]
		for _, shared := range sharedStorages {
			if shared.namespace != in.Namespace {
				continue
			}
			dirs = append(dirs, backupv1.BackupPathFor(style, storage.Spec.Location, in.Namespace, in.Name, in.UID, shared.name))
			if in.Status.Backup == nil {
				continue
			}
			for _, s := range in.Status.Backup.Storages {
				if s.Name == shared.name && s.Location != "" {
					dirs = append(dirs, style.Apply(s.Location))
				}
			}
		}
	}
	return dirs, nil
}

// isOtherNamespacePath reports whether a discovered external path belongs to a
// different namespace's Instance backup directory. BackupPath places the
// namespace right after "backups/" (or "backups_" in the flat layout), so this
// works even when that namespace's Instance or BackupStorage no longer exists,
// or when its storage prefix is nested below the importing storage's prefix.
// Legacy paths without that segment are left to the normal dedup rules.
func isOtherNamespacePath(relPath string, style backupv1.BackupPathStyle, namespace string) bool {
	if style == backupv1.BackupPathFlat {
		rest, ok := strings.CutPrefix(relPath, "backups_")
		if !ok {
			return false
		}
		other, _, found := strings.Cut(rest, "_")
		return found && other != "" && other != namespace
	}
	rest, ok := strings.CutPrefix(relPath, "backups/")
	if !ok {
		return false
	}
	other, _, found := strings.Cut(rest, "/")
	return found && other != "" && other != namespace
}

// underAny reports whether p is one of dirs or lies under one of them.
func underAny(p string, dirs []string) bool {
	for _, dir := range dirs {
		if p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/") {
			return true
		}
	}
	return false
}

// externalBackupKey builds the dedup identity for an external Backup from its
// storage name and path. It returns the empty string when the backup is not
// external (nil origin), so non-external backups never collide in the index.
func externalBackupKey(storageName string, external *backupv1.BackupOriginExternal) string {
	if external == nil {
		return ""
	}
	return storageName + "\x00" + external.Path
}

// createBackups creates the given Backup CRs, adding the originating
// BackupImport name label. It returns the number of Backup CRs created.
func (r *backupImportReconciler) createBackups(
	ctx context.Context,
	imp *backupv1.BackupImport,
	backups []*backupv1.Backup,
) (int, error) {
	count := 0
	for _, backup := range backups {
		if backup.Labels == nil {
			backup.Labels = make(map[string]string)
		}

		// Imported Backups always live alongside the BackupImport; override
		// namespace the importer set so imports stay in-namespace.
		backup.Namespace = imp.Namespace
		backup.Labels[contract.BackupImportNameLabel] = imp.Name

		if err := r.client.Create(ctx, backup); err != nil {
			if apierrors.IsAlreadyExists(err) {
				continue
			}

			return count, fmt.Errorf("create Backup %q: %w", backup.Name, err)
		}

		count++
	}
	return count, nil
}

// resolveImportOwnership checks the referenced BackupClass has
// backupImport: Supported and is executed by this provider.
func resolveImportOwnership(
	ctx context.Context,
	c client.Client,
	imp *backupv1.BackupImport,
	providerName string,
) (bool, error) {
	bc := &backupv1.BackupClass{}
	if err := c.Get(ctx, client.ObjectKey{Name: imp.Spec.ClassRef.Name}, bc); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("failed to get BackupClass: %w", err)
	}

	// Only the classes this provider claims are imported here; any other
	// class is left to its executor, never rejected.
	return bc.Spec.SupportsImport() && bc.Spec.ExecutorProvider() == providerName, nil
}

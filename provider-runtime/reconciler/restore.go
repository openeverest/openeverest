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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	"github.com/openeverest/openeverest/api/v2/contract/referents"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// restoreRuntimeReconciler dispatches Restore CRs to the provider's
// BackupProvider implementation. Restores whose resolved BackupClass is
// executed by anyone else or whose Instance belongs to a different provider
// are skipped, mirroring the backup reconciler's behavior.
type restoreRuntimeReconciler struct {
	client       client.Client
	reader       client.Reader
	provider     controller.BackupProvider
	providerName string
}

func setupRestoreReconciler(mgr ctrl.Manager, bp controller.BackupProvider, providerName string) error {
	r := &restoreRuntimeReconciler{
		client:       mgr.GetClient(),
		reader:       mgr.GetAPIReader(),
		provider:     bp,
		providerName: providerName,
	}
	b := ctrl.NewControllerManagedBy(mgr).
		For(&backupv1.Restore{}).
		Watches(&backupv1.BackupClass{},
			handler.EnqueueRequestsFromMapFunc(r.restoresForClass),
			builder.WithPredicates(existenceChanged()),
		).
		Watches(&backupv1.Backup{},
			handler.EnqueueRequestsFromMapFunc(r.restoresForSource),
			builder.WithPredicates(existenceChanged()),
		).
		Watches(&oecorev1.Instance{},
			handler.EnqueueRequestsFromMapFunc(r.restoresForInstance),
			builder.WithPredicates(predicate.Or(existenceChanged(), lifecycleChanged())),
		).
		Watches(&backupv1.BackupStorage{},
			handler.EnqueueRequestsFromMapFunc(r.restoresForStorage),
			builder.WithPredicates(acceptanceChanged()),
		).
		Named(providerName + "-restore-controller")

	if rw, ok := bp.(controller.RestoreWatcher); ok {
		applyWatchConfigs(b, rw.RestoreWatches())
	}
	return b.Complete(r)
}

func (r *restoreRuntimeReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	logger := log.FromContext(ctx).WithValues("provider", r.providerName, "restore", req.NamespacedName)

	restore := &backupv1.Restore{}
	if err := r.client.Get(ctx, req.NamespacedName, restore); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}

	if !restore.DeletionTimestamp.IsZero() {
		return r.reconcileDeletion(ctx, restore)
	}

	instance, bc, ours, err := resolveRestoreOwnership(ctx, r.client, restore, r.providerName)
	if err != nil {
		return reconcile.Result{}, err
	}
	if !ours {
		return reconcile.Result{}, nil
	}
	if instance == nil {
		return r.reconcileWithoutInstance(ctx, restore, bc)
	}

	// Reject PITR requests the resolved BackupClass does not support before
	// any provider code runs. The Restore is terminally Failed: retrying
	// cannot succeed until the user picks a different class or drops the
	// PITR options.
	if pitrErr := referents.ValidateRestorePITR(restore, bc); pitrErr != nil {
		logger.Info("Rejecting restore", "reason", pitrErr.Error())
		restore.Status.State = backupv1.RestoreStateFailed
		restore.Status.Message = pitrErr.Error()
		if err := r.updateStatus(ctx, restore, bc); err != nil {
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	}

	inCtx := newContext(ctx, r.client, r.reader, instance, r.provider, r.providerName)

	if restoreFinalizer.ensure(restore) {
		if err := r.client.Update(ctx, restore); err != nil {
			return reconcile.Result{}, err
		}
		return reconcile.Result{Requeue: true}, nil
	}

	// A not-yet-started Restore may still complete during a stop request:
	// the Instance controller waits for it before rendering the stop. Once
	// the engine is actually stopped, a Restore that slipped past admission
	// is terminally rejected instead of deadlocking the providers.
	if err := referents.ValidateInstanceNotStopped(instance); err != nil &&
		restoreNotStarted(restore) && instanceStopped(instance) {
		logger.Info("Rejecting restore", "reason", err.Error())
		restore.Status.State = backupv1.RestoreStateFailed
		restore.Status.Message = fmt.Sprintf("InstanceStopped: %v", err)
		return reconcile.Result{}, r.updateStatus(ctx, restore, bc)
	}

	if pitr := restore.Spec.DataSource.PointInTime; pitr != nil &&
		(restore.Status.State == "" || restore.Status.State == backupv1.RestoreStatePending) {
		missing, err := missingBackupStorage(ctx, r.client, restore.Namespace, pitr.Source.StorageRef.Name)
		if err != nil {
			return reconcile.Result{}, err
		}
		if missing.reason != "" {
			restore.Status.State = backupv1.RestoreStatePending
			restore.Status.Message = missing.message
			return reconcile.Result{}, r.updateStatus(ctx, restore, bc)
		}
	}

	// A wait message the runtime set, e.g. while the Instance was stopped,
	// is stale once the provider takes over.
	if restoreNotStarted(restore) {
		restore.Status.Message = ""
	}
	exec, err := r.provider.SyncRestore(inCtx, restore)
	if err != nil {
		if controller.IsWaitError(err) {
			logger.Info("SyncRestore waiting", "reason", err.Error())
			return reconcile.Result{RequeueAfter: controller.GetWaitDuration(err)}, nil
		}
		restore.Status.State = backupv1.RestoreStateError
		restore.Status.Message = err.Error()
		_ = r.updateStatus(ctx, restore, bc)
		return reconcile.Result{}, err
	}

	applyRestoreExecutionStatus(restore, bc, exec)
	if err := r.updateStatus(ctx, restore, bc); err != nil {
		return reconcile.Result{}, err
	}

	if restore.Status.State == backupv1.RestoreStateRunning ||
		restore.Status.State == backupv1.RestoreStatePending {
		return reconcile.Result{RequeueAfter: defaultBackupRequeue}, nil
	}
	return reconcile.Result{}, nil
}

// reconcileDeletion runs the provider's cleanup of a Restore that is being
// deleted and then removes the shared finalizer.
func (r *restoreRuntimeReconciler) reconcileDeletion(ctx context.Context, restore *backupv1.Restore) (reconcile.Result, error) {
	if !restoreFinalizer.held(restore) {
		return reconcile.Result{}, nil
	}
	// Every provider runtime watches every Restore and the finalizer is
	// shared, so a runtime must leave the cleanup of a Restore that another
	// provider executes to that provider. When the BackupClass can no longer
	// be resolved, fall back to the target Instance's provider.
	foreign, err := restoreOwnedByAnotherProvider(ctx, r.client, restore, r.providerName)
	if err != nil {
		return reconcile.Result{}, err
	}
	if foreign {
		return reconcile.Result{}, nil
	}
	// Build a minimal context using the Restore's namespace. CleanupRestore
	// only performs namespace-scoped Get/Delete and does not access Instance fields.
	cleanupInst := &oecorev1.Instance{}
	cleanupInst.Namespace = restore.Namespace
	inCtx := newContext(ctx, r.client, r.reader, cleanupInst, r.provider, r.providerName)
	done, cerr := r.provider.CleanupRestore(inCtx, restore)
	if cerr != nil {
		if controller.IsWaitError(cerr) {
			return reconcile.Result{RequeueAfter: controller.GetWaitDuration(cerr)}, nil
		}
		return reconcile.Result{}, cerr
	}
	if !done {
		return reconcile.Result{RequeueAfter: defaultBackupRequeue}, nil
	}
	restoreFinalizer.release(restore)
	if err := r.client.Update(ctx, restore); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{}, nil
}

// restoreOwnedByAnotherProvider reports whether another provider is responsible
// for cleaning up a deleted Restore: it checks the BackupClass executor first
// and falls back to the target Instance when the class cannot be resolved.
func restoreOwnedByAnotherProvider(
	ctx context.Context,
	c client.Client,
	restore *backupv1.Restore,
	providerName string,
) (bool, error) {
	_, bc, _, err := resolveRestoreOwnership(ctx, c, restore, providerName)
	if err != nil {
		return false, err
	}
	if bc != nil {
		return bc.Spec.ExecutorProvider() != providerName, nil
	}
	instance := &oecorev1.Instance{}
	key := client.ObjectKey{Namespace: restore.Namespace, Name: restore.Spec.InstanceRef.Name}
	if err := c.Get(ctx, key, instance); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return instance.Spec.ProviderRef.Name != providerName, nil
}

// resolveRestoreOwnership resolves the BackupClass and Instance for a Restore
// and reports whether this provider should handle it. The BackupClass is the
// read class of the Restore's data source, which for point-in-time recovery
// comes from the Instance owning the stream rather than from a Backup CR.
func resolveRestoreOwnership(
	ctx context.Context,
	c client.Client,
	restore *backupv1.Restore,
	providerName string,
) (*oecorev1.Instance, *backupv1.BackupClass, bool, error) {
	bcName, err := backupClassNameForRestore(ctx, c, restore)
	if err != nil {
		return nil, nil, false, err
	}
	if bcName == "" {
		return nil, nil, false, nil
	}
	bc := &backupv1.BackupClass{}
	if err := c.Get(ctx, client.ObjectKey{Name: bcName}, bc); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, false, nil
		}
		return nil, nil, false, fmt.Errorf("failed to get BackupClass: %w", err)
	}
	// Only the classes this provider claims are executed here; any other
	// class is left to its executor, never rejected.
	if bc.Spec.ExecutorProvider() != providerName {
		return nil, bc, false, nil
	}
	instance := &oecorev1.Instance{}
	if err := c.Get(ctx, client.ObjectKey{
		Namespace: restore.Namespace,
		Name:      restore.Spec.InstanceRef.Name,
	}, instance); err != nil {
		if apierrors.IsNotFound(err) {
			// The class names its executor, so it names the owner while
			// the Instance is missing.
			return nil, bc, true, nil
		}
		return nil, bc, false, fmt.Errorf("failed to get Instance: %w", err)
	}
	if instance.Spec.ProviderRef.Name != providerName {
		return instance, bc, false, nil
	}
	return instance, bc, true, nil
}

// backupClassNameForRestore resolves the name of the class that describes how
// the data being restored was written, which is what selects the reconciler via
// the executor it names:
//
//   - type=Backup      -> the source Backup's classRef.
//   - type=PointInTime -> the classRef of the Instance owning the stream, since
//     a stream has no Backup CR of its own.
//
// An empty name means no class could be resolved, and the Restore is left
// alone: this reconciler must stay silent about Restores that are not its own.
func backupClassNameForRestore(ctx context.Context, c client.Client, restore *backupv1.Restore) (string, error) {
	ds := restore.Spec.DataSource
	switch ds.Type {
	case backupv1.DataSourceTypeBackup:
		if ds.Backup == nil {
			return "", nil
		}
		backup := &backupv1.Backup{}
		if err := c.Get(ctx, client.ObjectKey{
			Namespace: restore.Namespace,
			Name:      ds.Backup.BackupRef.Name,
		}, backup); err != nil {
			if apierrors.IsNotFound(err) {
				return "", nil
			}
			return "", fmt.Errorf("failed to get referenced Backup: %w", err)
		}
		return backup.Spec.ClassRef.Name, nil

	case backupv1.DataSourceTypePointInTime:
		name := referents.RestoreStreamInstanceName(restore)
		instance := &oecorev1.Instance{}
		if err := c.Get(ctx, client.ObjectKey{
			Namespace: restore.Namespace,
			Name:      name,
		}, instance); err != nil {
			if apierrors.IsNotFound(err) {
				return "", nil
			}
			return "", fmt.Errorf("failed to get Instance %q owning the stream: %w", name, err)
		}
		if instance.Spec.Backup == nil {
			return "", nil
		}
		return instance.Spec.Backup.ClassRef.Name, nil

	default:
		// A data source type this build does not know is not ours to claim.
		return "", nil
	}
}

func (r *restoreRuntimeReconciler) updateStatus(
	ctx context.Context,
	restore *backupv1.Restore,
	bc *backupv1.BackupClass,
) error {
	if bc != nil {
		restore.Status.ExecutionMode = bc.Spec.ExecutionMode
	}
	restore.Status.ObservedGeneration = restore.Generation
	return r.client.Status().Update(ctx, restore)
}

func applyRestoreExecutionStatus(restore *backupv1.Restore, bc *backupv1.BackupClass, exec controller.RestoreExecutionStatus) {
	if bc != nil {
		restore.Status.ExecutionMode = bc.Spec.ExecutionMode
	}
	if exec.State != "" {
		restore.Status.State = exec.State
	}
	if exec.Message != "" {
		restore.Status.Message = exec.Message
	}
	if exec.OperatorRestoreRef != nil {
		restore.Status.OperatorRestoreRef = exec.OperatorRestoreRef
	}
	if exec.StartedAt != nil && restore.Status.StartedAt == nil {
		restore.Status.StartedAt = exec.StartedAt
	}
	if exec.CompletedAt != nil {
		restore.Status.CompletedAt = exec.CompletedAt
	}
}

// restoreNotStarted reports whether the operator has not started the Restore,
// whether or not the provider has already requested it.
func restoreNotStarted(restore *backupv1.Restore) bool {
	state := restore.Status.State
	waiting := state == "" || state == backupv1.RestoreStatePending || state == backupv1.RestoreStateError
	return waiting && restore.Status.StartedAt == nil
}

func instanceStopped(in *oecorev1.Instance) bool {
	return meta.IsStatusConditionTrue(in.Status.Conditions, oecorev1.ConditionStopped)
}

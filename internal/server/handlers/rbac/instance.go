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

// Package rbac provides the RBAC handler.
package rbac

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	jsonpatch "github.com/evanphx/json-patch/v5"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// ListInstances returns instances filtered by RBAC permissions.
func (h *rbacHandler) ListInstances(ctx context.Context, cluster, namespace string) (*corev1alpha1.InstanceList, error) {
	list, err := h.next.ListInstances(ctx, cluster, namespace)
	if err != nil {
		return hideUnknownCluster(ctx, h, fmt.Errorf("ListInstances failed: %w", err), &corev1alpha1.InstanceList{}, cluster, rbac.ActionRead, rbac.ResourceInstances)
	}
	filtered := make([]corev1alpha1.Instance, 0, len(list.Items))
	for _, inst := range list.Items {
		object := rbac.ClusterNamespacedObjectName(cluster, inst.GetNamespace(), inst.GetName())
		if err := h.enforce(ctx, rbac.ResourceInstances, rbac.ActionRead, object); errors.Is(err, ErrInsufficientPermissions) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("enforce failed: %w", err)
		}
		filtered = append(filtered, inst)
	}
	list.Items = filtered
	return list, nil
}

// GetInstance returns an instance, gated by RBAC.
func (h *rbacHandler) GetInstance(ctx context.Context, cluster, namespace, name string) (*corev1alpha1.Instance, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceInstances, rbac.ActionRead, object); err != nil {
		return nil, err
	}
	return h.next.GetInstance(ctx, cluster, namespace, name)
}

// CreateInstance creates an instance, gated by RBAC.
func (h *rbacHandler) CreateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, instance.GetNamespace(), instance.GetName())

	// If user has create permission on Instance, allow any customization
	user, d, err := h.decide(ctx, rbac.Request{Resource: rbac.ResourceInstances, Action: rbac.ActionCreate, Object: object})
	if err != nil {
		return nil, fmt.Errorf("enforce create permission failed: %w", err)
	}
	if !d.Allowed {
		required := handlers.NewRequirement(rbac.ResourceInstances, rbac.ActionCreate, object)
		createDenied := denialOf(user, d, grant{reason: handlers.ReasonMissingPermission}, required)
		return h.createInstanceFromPreset(ctx, cluster, instance, object, createDenied)
	}

	var denied denials
	if err := denied.add(h.enforceReadMonitoringDestinations(ctx, cluster, instance.GetNamespace(), instance.Spec.Monitoring, nil)); err != nil {
		return nil, err
	}
	if err := denied.add(h.ensureInstanceReferencesAuthorized(ctx, cluster, instance.GetNamespace(), instance.GetName(), nil, instance.Spec, true)); err != nil {
		return nil, err
	}
	if refsDenied := denied.err(); refsDenied != nil {
		// A reference is denied, but create also opens the preset path: an exact
		// copy of a preset the user can read needs no read on what the preset pins.
		if err := h.authorizeFromPreset(ctx, cluster, instance); err != nil {
			if errors.Is(err, ErrInsufficientPermissions) {
				return nil, refsDenied
			}
			return nil, err
		}
	}
	return h.next.CreateInstance(ctx, cluster, instance)
}

// createInstanceFromPreset creates an instance the caller may not create
// with instances:create: it must be an exact copy of a preset, and the caller
// needs instances:create-from-preset. createDenied is the denial of instances:create.
func (h *rbacHandler) createInstanceFromPreset(
	ctx context.Context,
	cluster string,
	instance *corev1alpha1.Instance,
	object string,
	createDenied error,
) (*corev1alpha1.Instance, error) {
	// Without a preset, create-from-preset allows nothing.
	annotations := instance.GetAnnotations()
	if annotations[common.InstancePresetAnnotation] == "" && annotations[common.ClusterInstancePresetAnnotation] == "" {
		return nil, createDenied
	}
	if err := h.require(ctx, rbac.ResourceInstances, rbac.ActionCreateFromPreset, object); err != nil {
		return nil, err
	}

	if err := h.authorizeFromPreset(ctx, cluster, instance); err != nil {
		return nil, err
	}
	return h.next.CreateInstance(ctx, cluster, instance)
}

// authorizeFromPreset checks that the instance is an exact copy of a preset the
// user can read. The caller has already checked create or create-from-preset.
// Either one then implies backups:create and restores:create on the new
// instance for the schedules, PITR and data source the preset pins: they are
// keyed on the instance, which does not exist when the preset is written.
// An instance that names no preset is denied.
func (h *rbacHandler) authorizeFromPreset(ctx context.Context, cluster string, instance *corev1alpha1.Instance) error {
	var instancePreset, clusterInstancePreset string
	if annotations := instance.GetAnnotations(); annotations != nil {
		instancePreset = annotations[common.InstancePresetAnnotation]
		clusterInstancePreset = annotations[common.ClusterInstancePresetAnnotation]
	}
	if instancePreset == "" && clusterInstancePreset == "" {
		return ErrInsufficientPermissions
	}

	var denied denials
	if err := denied.add(h.enforceReadMonitoringDestinations(ctx, cluster, instance.GetNamespace(), instance.Spec.Monitoring, nil)); err != nil {
		return err
	}
	// The preset vouches for the references it pins, but not for the user
	// secret: whose credentials to seed is the requester's own choice.
	if err := denied.add(h.ensureUserSecretReadable(ctx, cluster, instance.GetNamespace(), nil, instance.Spec)); err != nil {
		return err
	}
	if err := denied.add(h.ensureCopiesPreset(ctx, cluster, instance, instancePreset, clusterInstancePreset)); err != nil {
		return err
	}
	return denied.err()
}

// ensureCopiesPreset checks the instance is an exact copy of the preset it
// names, instancePreset or else clusterInstancePreset. Reading the preset
// comes first, so only users who may see it learn how the instance differs
// from it.
func (h *rbacHandler) ensureCopiesPreset(ctx context.Context, cluster string, instance *corev1alpha1.Instance, instancePreset, clusterInstancePreset string) error {
	if instancePreset != "" {
		presetObj := rbac.ClusterNamespacedObjectName(cluster, instance.GetNamespace(), instancePreset)
		field := fmt.Sprintf("metadata.annotations[%s]", common.InstancePresetAnnotation)
		if err := h.requireRef(ctx, field, rbac.ResourceInstancePresets, rbac.ActionRead, presetObj); err != nil {
			return err
		}
		return h.ensureMatchesInstancePreset(ctx, cluster, instance, instancePreset)
	}

	var denied denials
	clusterPresetObj := rbac.ClusterObjectName(cluster, clusterInstancePreset)
	field := fmt.Sprintf("metadata.annotations[%s]", common.ClusterInstancePresetAnnotation)
	readable := h.requireRef(ctx, field, rbac.ResourceClusterInstancePresets, rbac.ActionRead, clusterPresetObj)
	if readable == nil {
		readable = h.ensureMatchesClusterInstancePreset(ctx, cluster, instance, clusterInstancePreset)
	}
	if err := denied.add(readable); err != nil {
		return err
	}
	// Cluster presets aren't written through the API, so nothing has
	// checked their data source; the caller must be able to read it.
	if dataSource := instance.Spec.DataSource; dataSource != nil {
		if err := denied.add(h.ensureDataSourceReadable(ctx, cluster, instance.GetNamespace(), instance.GetName(), *dataSource)); err != nil {
			return err
		}
	}
	return denied.err()
}

// UpdateInstance updates an instance, gated by RBAC.
func (h *rbacHandler) UpdateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, instance.GetNamespace(), instance.GetName())
	if err := h.require(ctx, rbac.ResourceInstances, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	current, err := h.next.GetInstance(ctx, cluster, instance.GetNamespace(), instance.GetName())
	if err != nil {
		return nil, err
	}
	if err := h.ensureInstanceChangeAuthorized(ctx, cluster, instance, current); err != nil {
		return nil, err
	}
	// Pin the write to the version the checks ran against, so a reference
	// added concurrently can't ride in unchecked. A caller-supplied version is
	// left alone: the API server rejects it if it is not the one checked here.
	if instance.GetResourceVersion() == "" {
		instance.SetResourceVersion(current.GetResourceVersion())
	}
	return h.next.UpdateInstance(ctx, cluster, instance)
}

// PatchInstance patches an instance, gated by RBAC. A patch is authorised as an
// update on the instance rather than as a permission of its own. The patch is
// merged onto the stored instance first, so references it introduces get the
// same checks as an update.
func (h *rbacHandler) PatchInstance(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1alpha1.Instance, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceInstances, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	current, err := h.next.GetInstance(ctx, cluster, namespace, name)
	if err != nil {
		return nil, err
	}
	patched, err := mergePatchInstance(current, patch)
	if err != nil {
		return nil, err
	}
	if err := h.ensureInstanceChangeAuthorized(ctx, cluster, patched, current); err != nil {
		return nil, err
	}
	// Same pin as UpdateInstance. patched carries the caller's version if the
	// patch named one, and the stored one otherwise.
	pin, err := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": patched.GetResourceVersion()}})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal resource version: %w", err)
	}
	if patch, err = jsonpatch.MergePatch(patch, pin); err != nil {
		return nil, fmt.Errorf("failed to pin resource version: %w", err)
	}
	return h.next.PatchInstance(ctx, cluster, namespace, name, patch)
}

// ensureInstanceChangeAuthorized checks the caller may use what updated
// references and current does not. Only what the request adds or changes is
// checked, so every object a denial names is one the request sent.
func (h *rbacHandler) ensureInstanceChangeAuthorized(ctx context.Context, cluster string, updated, current *corev1alpha1.Instance) error {
	var denied denials
	if err := denied.add(h.enforceReadMonitoringDestinations(ctx, cluster, updated.GetNamespace(), updated.Spec.Monitoring, current.Spec.Monitoring)); err != nil {
		return err
	}
	if err := denied.add(h.ensureInstanceReferencesAuthorized(ctx, cluster, updated.GetNamespace(), updated.GetName(), &current.Spec, updated.Spec, true)); err != nil {
		return err
	}
	return denied.err()
}

// mergePatchInstance returns the instance a JSON merge patch would produce.
func mergePatchInstance(current *corev1alpha1.Instance, patch []byte) (*corev1alpha1.Instance, error) {
	// RBAC runs before validation, so reject what validateMergePatch would:
	// MergePatch returns a non-object patch unchanged, and a null one decodes
	// to an empty Instance that passes every check.
	var doc map[string]any
	if err := json.Unmarshal(patch, &doc); err != nil || doc == nil {
		return nil, errors.Join(valhandler.ErrInvalidRequest, errors.New("patch must be a JSON object"))
	}
	original, err := json.Marshal(current)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal instance: %w", err)
	}
	merged, err := jsonpatch.MergePatch(original, patch)
	if err != nil {
		return nil, errors.Join(valhandler.ErrInvalidRequest, err)
	}
	patched := &corev1alpha1.Instance{}
	if err := json.Unmarshal(merged, patched); err != nil {
		return nil, errors.Join(valhandler.ErrInvalidRequest, err)
	}
	return patched, nil
}

// DeleteInstance deletes an instance, gated by RBAC.
func (h *rbacHandler) DeleteInstance(ctx context.Context, cluster, namespace, name string, params *api.DeleteInstanceParams) error {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceInstances, rbac.ActionDelete, object); err != nil {
		return err
	}
	return h.next.DeleteInstance(ctx, cluster, namespace, name, params)
}

// GetInstanceConnection returns connection details, gated by the read-connection action.
func (h *rbacHandler) GetInstanceConnection(ctx context.Context, cluster, namespace, name string) (*api.InstanceConnectionDetails, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceInstances, rbac.ActionReadConnection, object); err != nil {
		return nil, err
	}
	return h.next.GetInstanceConnection(ctx, cluster, namespace, name)
}

// enforceReadMonitoringDestinations requires read on every MonitoringDestination
// the instance sends to and stored does not, since the instance's monitoring data is sent there.
func (h *rbacHandler) enforceReadMonitoringDestinations(ctx context.Context, cluster, namespace string, monitoring, stored *corev1alpha1.InstanceMonitoringSpec) error {
	if monitoring == nil {
		return nil
	}
	var denied denials
	for i, destination := range monitoring.Destinations {
		if stored != nil && slices.ContainsFunc(stored.Destinations, func(kept corev1alpha1.InstanceMonitoringDestination) bool {
			return kept.DestinationRef.Name == destination.DestinationRef.Name
		}) {
			continue
		}
		field := fmt.Sprintf("spec.monitoring.destinations[%d].destinationRef.name", i)
		object := rbac.ClusterNamespacedObjectName(cluster, namespace, destination.DestinationRef.Name)
		if err := denied.add(h.requireRef(ctx, field, rbac.ResourceMonitoringDestinations, rbac.ActionRead, object)); err != nil {
			return err
		}
	}
	return denied.err()
}

// ensureMatchesInstancePreset checks the instance is an exact copy of the instance preset it names.
func (h *rbacHandler) ensureMatchesInstancePreset(ctx context.Context, cluster string, instance *corev1alpha1.Instance, presetName string) error {
	preset, err := h.next.GetInstancePreset(ctx, cluster, instance.GetNamespace(), presetName)
	if err != nil {
		return fmt.Errorf("failed to get preset %s: %w", presetName, err)
	}
	return h.logMismatch(presetMismatch(instance, preset.Spec.InstanceSpec, "InstancePreset", presetName, common.InstancePresetAnnotation))
}

// ensureMatchesClusterInstancePreset checks the instance is an exact copy of the cluster instance preset it names.
func (h *rbacHandler) ensureMatchesClusterInstancePreset(ctx context.Context, cluster string, instance *corev1alpha1.Instance, presetName string) error {
	preset, err := h.next.GetClusterInstancePreset(ctx, cluster, presetName)
	if err != nil {
		return fmt.Errorf("failed to get cluster preset %s: %w", presetName, err)
	}
	return h.logMismatch(presetMismatch(instance, preset.Spec.InstanceSpec, "ClusterInstancePreset", presetName, common.ClusterInstancePresetAnnotation))
}

func (h *rbacHandler) logMismatch(err error) error {
	if err != nil {
		h.log.Warnf("Permission denied: %s", err)
	}
	return err
}

// ensureInstanceReferencesAuthorized checks the caller may use every resource the instance spec points at.
// On update, current is the stored instance spec and only references the request adds or changes are checked,
// so losing a grant on an untouched reference doesn't lock the caller out of editing unrelated fields.
// requireBackupAndRestoreCreate also checks backups:create and restores:create on the instance.
// Presets pass an empty name and false: there is no instance yet, and creating from a preset implies both.
// Every check runs, and the denial names all that fail.
func (h *rbacHandler) ensureInstanceReferencesAuthorized(
	ctx context.Context,
	cluster, namespace, name string,
	current *corev1alpha1.InstanceSpec,
	spec corev1alpha1.InstanceSpec,
	requireBackupAndRestoreCreate bool,
) error {
	if current == nil {
		current = &corev1alpha1.InstanceSpec{}
	}
	var denied denials
	if provider := spec.ProviderRef.Name; provider != current.ProviderRef.Name {
		err := h.requireRef(ctx, "spec.providerRef.name", rbac.ResourceProviders, rbac.ActionRead, rbac.ClusterObjectName(cluster, provider))
		if err := denied.add(err); err != nil {
			return err
		}
	}
	if err := denied.add(h.ensureUserSecretReadable(ctx, cluster, namespace, current, spec)); err != nil {
		return err
	}
	if err := denied.add(h.ensureInstanceBackupAuthorized(ctx, cluster, namespace, name, current.Backup, spec.Backup, requireBackupAndRestoreCreate)); err != nil {
		return err
	}
	if dataSource := spec.DataSource; dataSource != nil && !reflect.DeepEqual(dataSource, current.DataSource) {
		if requireBackupAndRestoreCreate {
			object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
			if err := denied.add(h.requireAt(ctx, dataSourceField, rbac.ResourceRestores, rbac.ActionCreate, object)); err != nil {
				return err
			}
		}
		if err := denied.add(h.ensureDataSourceReadable(ctx, cluster, namespace, name, *dataSource)); err != nil {
			return err
		}
	}
	return denied.err()
}

// ensureUserSecretReadable checks the caller may read a user secret the
// instance newly references, so they cannot seed it with credentials they
// could not otherwise see.
func (h *rbacHandler) ensureUserSecretReadable(ctx context.Context, cluster, namespace string, current *corev1alpha1.InstanceSpec, spec corev1alpha1.InstanceSpec) error {
	secret := spec.UserSecretRef
	if secret == nil {
		return nil
	}
	if current != nil && current.UserSecretRef != nil && current.UserSecretRef.Name == secret.Name {
		return nil
	}
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, secret.Name)
	return h.requireRef(ctx, "spec.userSecretRef.name", rbac.ResourceSecrets, rbac.ActionRead, object)
}

// ensureInstanceBackupAuthorized checks the backup class and storages the
// instance spec newly references, and, when requireBackupCreate is set, that the
// caller may create backups of it when it adds or changes a schedule or PITR.
func (h *rbacHandler) ensureInstanceBackupAuthorized(
	ctx context.Context,
	cluster, namespace, name string,
	current, backup *corev1alpha1.InstanceBackupSpec,
	requireBackupCreate bool,
) error {
	if backup == nil {
		return nil
	}
	if current == nil {
		current = &corev1alpha1.InstanceBackupSpec{}
	}
	var denied denials
	if name := backup.ClassRef.Name; name != current.ClassRef.Name {
		err := h.requireRef(ctx, "spec.backup.classRef.name", rbac.ResourceBackupClasses, rbac.ActionRead, rbac.ClusterObjectName(cluster, name))
		if err := denied.add(err); err != nil {
			return err
		}
	}

	currentStorages := make(map[string]corev1alpha1.InstanceBackupStorage, len(current.Storages))
	for _, storage := range current.Storages {
		currentStorages[storage.StorageRef.Name] = storage
	}
	// The first storage that adds, changes or switches on a schedule or PITR.
	startsBackupsAt := ""
	for i, storage := range backup.Storages {
		currentStorage, referenced := currentStorages[storage.StorageRef.Name]
		if !referenced {
			field := fmt.Sprintf("spec.backup.storages[%d].storageRef.name", i)
			object := rbac.ClusterNamespacedObjectName(cluster, namespace, storage.StorageRef.Name)
			if err := denied.add(h.requireRef(ctx, field, rbac.ResourceBackupStorages, rbac.ActionRead, object)); err != nil {
				return err
			}
		}
		// Enabling backups turns on schedules that are already defined.
		if startsBackupsAt == "" && startsBackups(storage, currentStorage, backup.Enabled && !current.Enabled) {
			startsBackupsAt = fmt.Sprintf("spec.backup.storages[%d]", i)
		}
	}
	// Volume snapshot schedules sit outside any storage entry.
	if startsBackupsAt == "" && volumeSnapshotBackupsChanged(backup, current) {
		startsBackupsAt = "spec.backup.volumeSnapshot"
	}
	if requireBackupCreate && startsBackupsAt != "" {
		object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
		if err := denied.add(h.requireAt(ctx, startsBackupsAt, rbac.ResourceBackups, rbac.ActionCreate, object)); err != nil {
			return err
		}
	}
	return denied.err()
}

func volumeSnapshotBackupsChanged(backup, current *corev1alpha1.InstanceBackupSpec) bool {
	schedules := volumeSnapshotSchedules(backup)
	return len(schedules) > 0 &&
		((backup.Enabled && !current.Enabled) || !reflect.DeepEqual(schedules, volumeSnapshotSchedules(current)))
}

func volumeSnapshotSchedules(backup *corev1alpha1.InstanceBackupSpec) []corev1alpha1.InstanceVolumeSnapshotSchedule {
	if backup.VolumeSnapshot == nil {
		return nil
	}
	return backup.VolumeSnapshot.Schedules
}

// startsBackups reports whether storage adds, changes or switches on a
// schedule or PITR, compared with what current had for the same storage.
func startsBackups(storage, current corev1alpha1.InstanceBackupStorage, enabling bool) bool {
	if len(storage.Schedules) == 0 && storage.PITR == nil {
		return false
	}
	return enabling ||
		!reflect.DeepEqual(storage.Schedules, current.Schedules) ||
		!reflect.DeepEqual(storage.PITR, current.PITR)
}

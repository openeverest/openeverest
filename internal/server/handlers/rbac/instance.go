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
	"maps"
	"reflect"
	"slices"

	jsonpatch "github.com/evanphx/json-patch/v5"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
)

// monitoringDestinationsReadable is a hook of createInstance, also when it
// creates from a preset: the caller must read every MonitoringDestination
// the instance sends to.
func (h *rbacHandler) monitoringDestinationsReadable(ctx context.Context, cluster, namespace string, instance *oecorev1.Instance) error {
	return h.enforceReadMonitoringDestinations(ctx, cluster, namespace, instance.Spec.Monitoring, nil)
}

// instanceReferencesAuthorized is a hook of createInstance, see
// ensureInstanceReferencesAuthorized.
func (h *rbacHandler) instanceReferencesAuthorized(ctx context.Context, cluster, namespace string, instance *oecorev1.Instance) error {
	return h.ensureInstanceReferencesAuthorized(ctx, cluster, namespace, instance.GetName(), nil, instance.Spec, true)
}

// userSecretReadable is a hook of createInstance from a preset. The preset
// vouches for the references it pins, but not for the user secret: whose
// credentials to seed is the requester's own choice, so the requester needs
// use on it, see ensureUserSecretUsable. The hook's name predates that rule
// and is kept: hook names are in http-api.yaml, which the contract
// fingerprint covers, so renaming it would change the contract version.
func (h *rbacHandler) userSecretReadable(ctx context.Context, cluster, namespace string, instance *oecorev1.Instance) error {
	return h.ensureUserSecretUsable(ctx, cluster, namespace, nil, instance.Spec)
}

// copiesPreset is a hook of createInstance from a preset: the instance must
// be an exact copy of the preset it names. The preset path is open to
// instances:create-from-preset, and to instances:create when the create
// path denies a reference. Either one then implies backups:create and
// restores:create on the new instance for the schedules, PITR and data
// source the preset pins: they are keyed on the instance, which does not
// exist when the preset is written.
func (h *rbacHandler) copiesPreset(ctx context.Context, cluster, _ string, instance *oecorev1.Instance) error {
	annotations := instance.GetAnnotations()
	return h.ensureCopiesPreset(ctx, cluster, instance, annotations[common.InstancePresetAnnotation], annotations[common.ClusterInstancePresetAnnotation])
}

// ensureCopiesPreset checks the instance is an exact copy of the preset it
// names, instancePreset or else clusterInstancePreset. Reading the preset
// comes first, so only users who may see it learn how the instance differs
// from it.
func (h *rbacHandler) ensureCopiesPreset(ctx context.Context, cluster string, instance *oecorev1.Instance, instancePreset, clusterInstancePreset string) error {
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
func (h *rbacHandler) UpdateInstance(ctx context.Context, cluster string, instance *oecorev1.Instance) (*oecorev1.Instance, error) {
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
// same checks as an update. The write is pinned to the version the checks ran
// against and, when the patch names no version, retried on a conflict; see
// patchPinned.
func (h *rbacHandler) PatchInstance(ctx context.Context, cluster, namespace, name string, patch []byte) (*oecorev1.Instance, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceInstances, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	return patchPinned(patch, func(version string) (*oecorev1.Instance, error) {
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
		pinned, err := pinResourceVersion(patch, version, current.GetResourceVersion())
		if err != nil {
			return nil, err
		}
		return h.next.PatchInstance(ctx, cluster, namespace, name, pinned)
	})
}

// ensureInstanceChangeAuthorized checks the caller may use what updated
// references and current does not. Only what the request adds or changes is
// checked, so every object a denial names is one the request sent.
func (h *rbacHandler) ensureInstanceChangeAuthorized(ctx context.Context, cluster string, updated, current *oecorev1.Instance) error {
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
func mergePatchInstance(current *oecorev1.Instance, patch []byte) (*oecorev1.Instance, error) {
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
	patched := &oecorev1.Instance{}
	if err := json.Unmarshal(merged, patched); err != nil {
		return nil, errors.Join(valhandler.ErrInvalidRequest, err)
	}
	return patched, nil
}

// enforceReadMonitoringDestinations requires read on every MonitoringDestination
// the instance sends to and stored does not, since the instance's monitoring data is sent there.
func (h *rbacHandler) enforceReadMonitoringDestinations(ctx context.Context, cluster, namespace string, monitoring, stored *oecorev1.InstanceMonitoringSpec) error {
	if monitoring == nil {
		return nil
	}
	var denied denials
	for i, destination := range monitoring.Destinations {
		if stored != nil && slices.ContainsFunc(stored.Destinations, func(kept oecorev1.InstanceMonitoringDestination) bool {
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
func (h *rbacHandler) ensureMatchesInstancePreset(ctx context.Context, cluster string, instance *oecorev1.Instance, presetName string) error {
	preset, err := h.next.GetInstancePreset(ctx, cluster, instance.GetNamespace(), presetName)
	if err != nil {
		return fmt.Errorf("failed to get preset %s: %w", presetName, err)
	}
	return h.logMismatch(presetMismatch(instance, preset.Spec.InstanceSpec, "InstancePreset", presetName, common.InstancePresetAnnotation))
}

// ensureMatchesClusterInstancePreset checks the instance is an exact copy of the cluster instance preset it names.
func (h *rbacHandler) ensureMatchesClusterInstancePreset(ctx context.Context, cluster string, instance *oecorev1.Instance, presetName string) error {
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
	current *oecorev1.InstanceSpec,
	spec oecorev1.InstanceSpec,
	requireBackupAndRestoreCreate bool,
) error {
	if current == nil {
		current = &oecorev1.InstanceSpec{}
	}
	var denied denials
	if provider := spec.ProviderRef.Name; provider != current.ProviderRef.Name {
		err := h.requireRef(ctx, "spec.providerRef.name", rbac.ResourceProviders, rbac.ActionRead, rbac.ClusterObjectName(cluster, provider))
		if err := denied.add(err); err != nil {
			return err
		}
	}
	if err := denied.add(h.ensureStorageClassesReadable(ctx, cluster, current.Components, spec.Components)); err != nil {
		return err
	}
	if err := denied.add(h.ensureUserSecretUsable(ctx, cluster, namespace, current, spec)); err != nil {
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

// ensureStorageClassesReadable checks the caller may read every storage class
// a component newly names, or names instead of the one stored for it. A
// component without a class names nothing: Kubernetes gives each of its
// volumes the cluster's default class when the volume is created. Every
// check runs, and the denial names each component whose class fails.
func (h *rbacHandler) ensureStorageClassesReadable(ctx context.Context, cluster string, current, components map[string]oecorev1.ComponentSpec) error {
	var denied denials
	for _, name := range slices.Sorted(maps.Keys(components)) {
		class := storageClassOf(components[name])
		if class == "" || class == storageClassOf(current[name]) {
			continue
		}
		field := fmt.Sprintf("spec.components[%s].storage.storageClass", name)
		if err := denied.add(h.requireRef(ctx, field, rbac.ResourceStorageClasses, rbac.ActionRead, rbac.ClusterObjectName(cluster, class))); err != nil {
			return err
		}
	}
	return denied.err()
}

func storageClassOf(component oecorev1.ComponentSpec) string {
	if component.Storage == nil || component.Storage.StorageClass == nil {
		return ""
	}
	return *component.Storage.StorageClass
}

// ensureUserSecretUsable requires use on a user secret the instance newly
// references, as for a Secret a BackupStorage or MonitoringDestination
// names: the engine is seeded with the Secret's credentials, so naming it
// uses its contents. read is not enough, since it returns no Secret data
// and is granted as harmless. A reference the stored instance already has
// needs no new check: the field is immutable once set, and the rest of the
// spec does not move the credentials anywhere new.
func (h *rbacHandler) ensureUserSecretUsable(ctx context.Context, cluster, namespace string, current *oecorev1.InstanceSpec, spec oecorev1.InstanceSpec) error {
	secret := spec.UserSecretRef
	if secret == nil {
		return nil
	}
	if current != nil && current.UserSecretRef != nil && current.UserSecretRef.Name == secret.Name {
		return nil
	}
	refs := []secretRef{{field: "spec.userSecretRef.name", name: secret.Name}}
	return h.enforceUseSecrets(ctx, cluster, namespace, refs, refs)
}

// ensureInstanceBackupAuthorized checks the backup class and storages the
// instance spec newly references, and, when requireBackupCreate is set, that the
// caller may create backups of it when it adds or changes a schedule or PITR.
func (h *rbacHandler) ensureInstanceBackupAuthorized(
	ctx context.Context,
	cluster, namespace, name string,
	current, backup *oecorev1.InstanceBackupSpec,
	requireBackupCreate bool,
) error {
	if backup == nil {
		return nil
	}
	if current == nil {
		current = &oecorev1.InstanceBackupSpec{}
	}
	var denied denials
	if name := backup.ClassRef.Name; name != current.ClassRef.Name {
		err := h.requireRef(ctx, "spec.backup.classRef.name", rbac.ResourceBackupClasses, rbac.ActionRead, rbac.ClusterObjectName(cluster, name))
		if err := denied.add(err); err != nil {
			return err
		}
	}

	currentStorages := make(map[string]oecorev1.InstanceBackupStorage, len(current.Storages))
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

func volumeSnapshotBackupsChanged(backup, current *oecorev1.InstanceBackupSpec) bool {
	schedules := volumeSnapshotSchedules(backup)
	return len(schedules) > 0 &&
		((backup.Enabled && !current.Enabled) || !reflect.DeepEqual(schedules, volumeSnapshotSchedules(current)))
}

func volumeSnapshotSchedules(backup *oecorev1.InstanceBackupSpec) []oecorev1.InstanceVolumeSnapshotSchedule {
	if backup.VolumeSnapshot == nil {
		return nil
	}
	return backup.VolumeSnapshot.Schedules
}

// startsBackups reports whether storage adds, changes or switches on a
// schedule or PITR, compared with what current had for the same storage.
func startsBackups(storage, current oecorev1.InstanceBackupStorage, enabling bool) bool {
	if len(storage.Schedules) == 0 && storage.PITR == nil {
		return false
	}
	return enabling ||
		!reflect.DeepEqual(storage.Schedules, current.Schedules) ||
		!reflect.DeepEqual(storage.PITR, current.PITR)
}

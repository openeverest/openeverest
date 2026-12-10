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
	"encoding/json"
	"errors"
	"fmt"

	jsonpatch "github.com/evanphx/json-patch/v5"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// ListBackupStorages returns backup storages filtered by RBAC permissions.
func (h *rbacHandler) ListBackupStorages(ctx context.Context, cluster, namespace string, params *api.ListBackupStoragesParams) (*backupv1alpha1.BackupStorageList, error) {
	list, err := h.next.ListBackupStorages(ctx, cluster, namespace, params)
	if err != nil {
		return hideUnknownCluster(ctx, h, fmt.Errorf("ListBackupStorages failed: %w", err), &backupv1alpha1.BackupStorageList{}, cluster, rbac.ActionRead, rbac.ResourceBackupStorages)
	}
	filtered := make([]backupv1alpha1.BackupStorage, 0, len(list.Items))
	for _, bs := range list.Items {
		object := rbac.ClusterNamespacedObjectName(cluster, bs.GetNamespace(), bs.GetName())
		if err := h.enforce(ctx, rbac.ResourceBackupStorages, rbac.ActionRead, object); errors.Is(err, ErrInsufficientPermissions) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("enforce failed: %w", err)
		}
		filtered = append(filtered, bs)
	}
	list.Items = filtered
	return list, nil
}

// GetBackupStorage returns a backup storage, gated by RBAC.
func (h *rbacHandler) GetBackupStorage(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.BackupStorage, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceBackupStorages, rbac.ActionRead, object); err != nil {
		return nil, err
	}
	return h.next.GetBackupStorage(ctx, cluster, namespace, name)
}

// CreateBackupStorage creates a backup storage, gated by RBAC. It also
// requires read on the class it references and use on every Secret it names:
// the storage hands the Secrets' contents to whatever it is attached to.
func (h *rbacHandler) CreateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, bs.GetNamespace(), bs.GetName())
	if err := h.require(ctx, rbac.ResourceBackupStorages, rbac.ActionCreate, object); err != nil {
		return nil, err
	}
	var denied denials
	if err := denied.add(h.requireStorageClassReadable(ctx, cluster, bs)); err != nil {
		return nil, err
	}
	refs := secretRefs(bs.Spec.Authentication, bs.Spec.TLS)
	if err := denied.add(h.enforceUseSecrets(ctx, cluster, bs.GetNamespace(), refs, refs)); err != nil {
		return nil, err
	}
	if err := denied.err(); err != nil {
		return nil, err
	}
	return h.next.CreateBackupStorage(ctx, cluster, bs)
}

// UpdateBackupStorage updates a backup storage, gated by RBAC. It also
// requires read on the class it references and, when the update changes
// spec, use on every Secret the updated storage names, including those it
// already named: pointing a storage at another endpoint while keeping its
// Secret sends the Secret's contents there. An update of labels or
// annotations only needs no use.
func (h *rbacHandler) UpdateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, bs.GetNamespace(), bs.GetName())
	if err := h.require(ctx, rbac.ResourceBackupStorages, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	var denied denials
	if err := denied.add(h.requireStorageClassReadable(ctx, cluster, bs)); err != nil {
		return nil, err
	}
	current, err := h.next.GetBackupStorage(ctx, cluster, bs.GetNamespace(), bs.GetName())
	if err != nil {
		return nil, err
	}
	if err := denied.add(h.enforceUseOnStorageSpecChange(ctx, cluster, current, bs, secretRefs(bs.Spec.Authentication, bs.Spec.TLS))); err != nil {
		return nil, err
	}
	if err := denied.err(); err != nil {
		return nil, err
	}
	// Pin the write to the version the check ran against, so a spec change
	// landing in between can't be overwritten unchecked. Unlike a
	// MonitoringDestination, the storage is written as sent, so the pin is
	// also the version an update without one is made against. A
	// caller-supplied version is left alone: the API server rejects it if it
	// is not current.
	if bs.GetResourceVersion() == "" {
		bs.SetResourceVersion(current.GetResourceVersion())
	}
	return h.next.UpdateBackupStorage(ctx, cluster, bs)
}

// PatchBackupStorage patches a backup storage, gated by RBAC. A patch is
// authorised as an update, and the use check of UpdateBackupStorage runs on
// the storage the patch produces, not on the patch: a patch that changes only
// parameters.endpointURL sends the stored Secrets elsewhere.
func (h *rbacHandler) PatchBackupStorage(ctx context.Context, cluster, namespace, name string, patch []byte) (*backupv1alpha1.BackupStorage, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceBackupStorages, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	// Refuse a malformed patch before reading anything.
	var doc map[string]any
	if err := json.Unmarshal(patch, &doc); err != nil || doc == nil {
		return nil, errors.Join(valhandler.ErrInvalidRequest, errors.New("invalid patch: must be a JSON object"))
	}
	current, err := h.next.GetBackupStorage(ctx, cluster, namespace, name)
	if err != nil {
		return nil, err
	}
	patched, err := mergePatchBackupStorage(current, patch)
	if err != nil {
		return nil, err
	}
	if err := h.enforceUseOnStorageSpecChange(ctx, cluster, current, patched, patchSecretRefs(patch)); err != nil {
		return nil, err
	}
	// Same pin as UpdateBackupStorage. patched carries the caller's version
	// if the patch named one, and the stored one otherwise.
	pin, err := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": patched.GetResourceVersion()}})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal resource version: %w", err)
	}
	if patch, err = jsonpatch.MergePatch(patch, pin); err != nil {
		return nil, fmt.Errorf("failed to pin resource version: %w", err)
	}
	return h.next.PatchBackupStorage(ctx, cluster, namespace, name, patch)
}

// mergePatchBackupStorage returns the storage a JSON merge patch would
// produce.
func mergePatchBackupStorage(current *backupv1alpha1.BackupStorage, patch []byte) (*backupv1alpha1.BackupStorage, error) {
	original, err := json.Marshal(current)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal backup storage: %w", err)
	}
	merged, err := jsonpatch.MergePatch(original, patch)
	if err != nil {
		return nil, errors.Join(valhandler.ErrInvalidRequest, fmt.Errorf("invalid patch: %w", err))
	}
	patched := &backupv1alpha1.BackupStorage{}
	if err := json.Unmarshal(merged, patched); err != nil {
		return nil, errors.Join(valhandler.ErrInvalidRequest, fmt.Errorf("invalid patch: %w", err))
	}
	return patched, nil
}

// requireStorageClassReadable requires read on the class bs references.
func (h *rbacHandler) requireStorageClassReadable(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) error {
	class := rbac.ClusterObjectName(cluster, bs.Spec.BackupStorageClassRef.Name)
	return h.requireRef(ctx, "spec.backupStorageClassRef.name", rbac.ResourceBackupStorageClasses, rbac.ActionRead, class)
}

// enforceUseOnStorageSpecChange requires use on every Secret updated names
// when its spec differs from current's. named are the Secrets the request
// named; a denial names no other.
func (h *rbacHandler) enforceUseOnStorageSpecChange(ctx context.Context, cluster string, current, updated *backupv1alpha1.BackupStorage, named []secretRef) error {
	if sameSpec(current.Spec, updated.Spec) {
		return nil
	}
	return h.enforceUseSecrets(ctx, cluster, updated.GetNamespace(), secretRefs(updated.Spec.Authentication, updated.Spec.TLS), named)
}

// patchSecretRefs returns the Secrets a merge patch of a storage names
// itself, rather than keeps from the stored storage.
func patchSecretRefs(patch []byte) []secretRef {
	sent := &backupv1alpha1.BackupStorage{}
	if err := json.Unmarshal(patch, sent); err != nil {
		return nil
	}
	return secretRefs(sent.Spec.Authentication, sent.Spec.TLS)
}

// ListBackupStorageClasses returns backup storage classes filtered by RBAC
// permissions.
func (h *rbacHandler) ListBackupStorageClasses(ctx context.Context, cluster string) (*backupv1alpha1.BackupStorageClassList, error) {
	list, err := h.next.ListBackupStorageClasses(ctx, cluster)
	if err != nil {
		return hideUnknownCluster(ctx, h, fmt.Errorf("ListBackupStorageClasses failed: %w", err), &backupv1alpha1.BackupStorageClassList{}, cluster, rbac.ActionRead, rbac.ResourceBackupStorageClasses)
	}
	filtered := make([]backupv1alpha1.BackupStorageClass, 0, len(list.Items))
	for _, class := range list.Items {
		object := rbac.ClusterObjectName(cluster, class.GetName())
		if err := h.enforce(ctx, rbac.ResourceBackupStorageClasses, rbac.ActionRead, object); errors.Is(err, ErrInsufficientPermissions) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("enforce failed: %w", err)
		}
		filtered = append(filtered, class)
	}
	list.Items = filtered
	return list, nil
}

// GetBackupStorageClass returns a backup storage class, gated by RBAC.
func (h *rbacHandler) GetBackupStorageClass(ctx context.Context, cluster, name string) (*backupv1alpha1.BackupStorageClass, error) {
	if err := h.require(ctx, rbac.ResourceBackupStorageClasses, rbac.ActionRead, rbac.ClusterObjectName(cluster, name)); err != nil {
		return nil, err
	}
	return h.next.GetBackupStorageClass(ctx, cluster, name)
}

// DeleteBackupStorage deletes a backup storage, gated by RBAC.
func (h *rbacHandler) DeleteBackupStorage(ctx context.Context, cluster, namespace, name string) error {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceBackupStorages, rbac.ActionDelete, object); err != nil {
		return err
	}
	return h.next.DeleteBackupStorage(ctx, cluster, namespace, name)
}

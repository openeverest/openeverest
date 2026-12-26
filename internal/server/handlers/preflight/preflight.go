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

// Package preflight provides the handler that ends an authorization dry run
// (dryRun=Authorization) once the RBAC handler has authorized its write.
package preflight

import (
	"context"

	corev1 "k8s.io/api/core/v1"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// preflightHandler sits right after the RBAC handler. In an authorization
// dry run every write stops here and returns nothing, so the validation
// handler, admission webhooks, outbound calls and Kubernetes writes never
// run; any other request passes through unchanged.
//
// Reads always pass through, promoted from the embedded next handler: the
// RBAC handler reads stored objects to authorize a write, such as the
// instance an update changes or the owner of a backup. Every method that
// writes must be declared here; TestWritesStop fails for one that isn't.
type preflightHandler struct {
	handlers.Handler
}

// New returns the preflight handler.
//
//nolint:ireturn
func New() handlers.Handler {
	return &preflightHandler{}
}

// SetNext sets the next handler, which serves reads and, outside an
// authorization dry run, writes.
func (h *preflightHandler) SetNext(next handlers.Handler) {
	h.Handler = next
}

// nothing is what a write stopped by an authorization dry run returns.
func nothing[T any]() (*T, error) {
	return nil, nil //nolint:nilnil // a write that did not run has no result
}

// CreateBackup stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateBackup(ctx context.Context, cluster string, backup *backupv1alpha1.Backup) (*backupv1alpha1.Backup, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[backupv1alpha1.Backup]()
	}
	return h.Handler.CreateBackup(ctx, cluster, backup)
}

// CreateBackupImport stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateBackupImport(ctx context.Context, cluster string, backupImport *backupv1alpha1.BackupImport) (*backupv1alpha1.BackupImport, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[backupv1alpha1.BackupImport]()
	}
	return h.Handler.CreateBackupImport(ctx, cluster, backupImport)
}

// CreateBackupStorage stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[backupv1alpha1.BackupStorage]()
	}
	return h.Handler.CreateBackupStorage(ctx, cluster, bs)
}

// CreateConfigMap stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateConfigMap(ctx context.Context, cluster, namespace string, configMap *corev1.ConfigMap) (*corev1.ConfigMap, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1.ConfigMap]()
	}
	return h.Handler.CreateConfigMap(ctx, cluster, namespace, configMap)
}

// CreateInstance stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1alpha1.Instance]()
	}
	return h.Handler.CreateInstance(ctx, cluster, instance)
}

// CreateInstancePreset stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateInstancePreset(ctx context.Context, cluster string, preset *corev1alpha1.InstancePreset) (*corev1alpha1.InstancePreset, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1alpha1.InstancePreset]()
	}
	return h.Handler.CreateInstancePreset(ctx, cluster, preset)
}

// CreateMonitoringDestination stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateMonitoringDestination(ctx context.Context, cluster, namespace string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[monitoringv1alpha1.MonitoringDestination]()
	}
	return h.Handler.CreateMonitoringDestination(ctx, cluster, namespace, destination)
}

// CreateRestore stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateRestore(ctx context.Context, cluster string, restore *backupv1alpha1.Restore) (*backupv1alpha1.Restore, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[backupv1alpha1.Restore]()
	}
	return h.Handler.CreateRestore(ctx, cluster, restore)
}

// CreateSecret stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateSecret(ctx context.Context, cluster, namespace string, secret *corev1.Secret) (*corev1.Secret, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1.Secret]()
	}
	return h.Handler.CreateSecret(ctx, cluster, namespace, secret)
}

// CreateSelfAccessReview stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) CreateSelfAccessReview(ctx context.Context, review *api.SelfAccessReviewRequest) (*api.SelfAccessReview, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[api.SelfAccessReview]()
	}
	return h.Handler.CreateSelfAccessReview(ctx, review)
}

// DeleteBackup stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteBackup(ctx context.Context, cluster, namespace, name string, params *api.DeleteBackupParams) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteBackup(ctx, cluster, namespace, name, params)
}

// DeleteBackupImport stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteBackupImport(ctx context.Context, cluster, namespace, name string) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteBackupImport(ctx, cluster, namespace, name)
}

// DeleteBackupStorage stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteBackupStorage(ctx context.Context, cluster, namespace, name string) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteBackupStorage(ctx, cluster, namespace, name)
}

// DeleteConfigMap stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteConfigMap(ctx context.Context, cluster, namespace, name string) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteConfigMap(ctx, cluster, namespace, name)
}

// DeleteInstance stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteInstance(ctx context.Context, cluster, namespace, name string, params *api.DeleteInstanceParams) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteInstance(ctx, cluster, namespace, name, params)
}

// DeleteInstancePreset stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteInstancePreset(ctx context.Context, cluster, namespace, name string) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteInstancePreset(ctx, cluster, namespace, name)
}

// DeleteMonitoringDestination stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteMonitoringDestination(ctx context.Context, cluster, namespace, name string) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteMonitoringDestination(ctx, cluster, namespace, name)
}

// DeleteRestore stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteRestore(ctx context.Context, cluster, namespace, name string) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteRestore(ctx, cluster, namespace, name)
}

// DeleteSecret stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) DeleteSecret(ctx context.Context, cluster, namespace, name string) error {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nil
	}
	return h.Handler.DeleteSecret(ctx, cluster, namespace, name)
}

// PatchBackupStorage stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) PatchBackupStorage(ctx context.Context, cluster, namespace, name string, patch []byte) (*backupv1alpha1.BackupStorage, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[backupv1alpha1.BackupStorage]()
	}
	return h.Handler.PatchBackupStorage(ctx, cluster, namespace, name, patch)
}

// PatchInstance stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) PatchInstance(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1alpha1.Instance, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1alpha1.Instance]()
	}
	return h.Handler.PatchInstance(ctx, cluster, namespace, name, patch)
}

// PatchSecret stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) PatchSecret(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1.Secret, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1.Secret]()
	}
	return h.Handler.PatchSecret(ctx, cluster, namespace, name, patch)
}

// UpdateBackupStorage stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) UpdateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[backupv1alpha1.BackupStorage]()
	}
	return h.Handler.UpdateBackupStorage(ctx, cluster, bs)
}

// UpdateInstance stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) UpdateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1alpha1.Instance]()
	}
	return h.Handler.UpdateInstance(ctx, cluster, instance)
}

// UpdateInstancePreset stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) UpdateInstancePreset(ctx context.Context, cluster string, preset *corev1alpha1.InstancePreset) (*corev1alpha1.InstancePreset, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[corev1alpha1.InstancePreset]()
	}
	return h.Handler.UpdateInstancePreset(ctx, cluster, preset)
}

// UpdateMonitoringDestination stops an authorization dry run, and passes any other request on.
func (h *preflightHandler) UpdateMonitoringDestination(ctx context.Context, cluster, namespace, name string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error) {
	if handlers.IsAuthorizationDryRun(ctx) {
		return nothing[monitoringv1alpha1.MonitoringDestination]()
	}
	return h.Handler.UpdateMonitoringDestination(ctx, cluster, namespace, name, destination)
}

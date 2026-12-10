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

// Package handlers contains the interface and types for the Everest API handlers.
package handlers

//go:generate go tool mockery --name=Handler --case=snake --inpackage

import (
	"context"
	"errors"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/watch"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
)

// Handler provides an abstraction for the core business logic of the Everest API.
// Each implementation of a handler is responsible for handling a specific set of operations (e.g, request validation, RBAC, KubeAPI, etc.).
// Handlers may be chained together using the SetNext() method to form a chain of responsibility.
// Each Handler implementation is individually responsible for calling the next handler in the chain.
//
//nolint:interfacebloat
type Handler interface {
	// SetNext sets the next handler to call in the chain.
	SetNext(h Handler)

	NamespacesHandler
	BackupStorageHandler
	ProviderHandler
	PluginHandler
	InstanceHandler
	ClusterInstancePresetHandler
	InstancePresetHandler
	ClusterHandler
	BackupClassHandler
	BackupHandler
	BackupImportHandler
	RestoreHandler
	InstanceBackupHandler
	MonitoringClassHandler
	MonitoringDestinationHandler
	MonitoringBindingHandler
	InstanceRestoreHandler
	ConfigMapHandler
	SecretHandler
	EventHandler
	StorageClassHandler

	GetUserPermissions(ctx context.Context) (*api.UserPermissions, error)
	GetSettings(ctx context.Context) (*api.Settings, error)

	SelfAccessHandler
}

// ErrNotImplemented is returned for an operation this version of the server
// declares but does not perform yet. It is answered 501.
var ErrNotImplemented = errors.New("not implemented")

// SelfAccessHandler provides the operations that tell the caller about its
// own access (spec 013 §4.10). Any authenticated caller may ask about
// itself; they need no grant.
type SelfAccessHandler interface {
	// CreateSelfAccessReview answers, for each item, whether the caller
	// may perform an API operation.
	CreateSelfAccessReview(ctx context.Context, review *api.SelfAccessReviewRequest) (*api.SelfAccessReview, error)
	// GetWhoAmI tells the caller who the server takes it to be.
	GetWhoAmI(ctx context.Context) (*api.WhoAmI, error)
}

// EventHandler provides the lifecycle events (see pkg/events).
type EventHandler interface {
	// ListEvents lists the lifecycle events in namespaces, or in all namespaces when
	// namespaces is empty.
	ListEvents(ctx context.Context, cluster string, namespaces []string, limit int64, continueToken string) (*eventsv1.EventList, error)
	// WatchEvents streams the lifecycle events in namespaces, or in all namespaces when
	// namespaces is empty, recorded after resourceVersion, or from now on when it is
	// empty. Bookmark and error events are passed through.
	WatchEvents(ctx context.Context, cluster string, namespaces []string, resourceVersion string) (watch.Interface, error)
}

// NamespacesHandler provides methods for handling operations on namespaces.
type NamespacesHandler interface {
	ListNamespaces(ctx context.Context, cluster string) ([]string, error)
}

// BackupStorageHandler provides methods for handling operations on backup storages.
type BackupStorageHandler interface {
	CreateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error)
	UpdateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error)
	PatchBackupStorage(ctx context.Context, cluster, namespace, name string, patch []byte) (*backupv1alpha1.BackupStorage, error)
	ListBackupStorages(ctx context.Context, cluster, namespace string, params *api.ListBackupStoragesParams) (*backupv1alpha1.BackupStorageList, error)
	GetBackupStorage(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.BackupStorage, error)
	DeleteBackupStorage(ctx context.Context, cluster, namespace, name string) error
	ListBackupStorageClasses(ctx context.Context, cluster string) (*backupv1alpha1.BackupStorageClassList, error)
	GetBackupStorageClass(ctx context.Context, cluster, name string) (*backupv1alpha1.BackupStorageClass, error)
}

// ProviderHandler provides methods for handling operations on providers.
type ProviderHandler interface {
	ListProviders(ctx context.Context, cluster string) (*corev1alpha1.ProviderList, error)
	GetProvider(ctx context.Context, cluster, name string) (*corev1alpha1.Provider, error)
}

// PluginHandler provides methods for handling generic plugin discovery.
type PluginHandler interface {
	ListPlugins(ctx context.Context, cluster string) (api.PluginDescriptorList, error)
	GetPluginContext(ctx context.Context, cluster string) (*api.PluginContext, error)
}

// InstanceHandler provides methods for handling operations on instances.
type InstanceHandler interface {
	ListInstances(ctx context.Context, cluster, namespace string) (*corev1alpha1.InstanceList, error)
	GetInstance(ctx context.Context, cluster, namespace, name string) (*corev1alpha1.Instance, error)
	CreateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error)
	UpdateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error)
	PatchInstance(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1alpha1.Instance, error)
	DeleteInstance(ctx context.Context, cluster, namespace, name string, params *api.DeleteInstanceParams) error
	GetInstanceConnection(ctx context.Context, cluster, namespace, name string) (*api.InstanceConnectionDetails, error)
}

// ClusterInstancePresetHandler provides methods for handling operations on cluster instance presets.
type ClusterInstancePresetHandler interface {
	ListClusterInstancePresets(ctx context.Context, cluster string, provider string) (*corev1alpha1.ClusterInstancePresetList, error)
	GetClusterInstancePreset(ctx context.Context, cluster, name string) (*corev1alpha1.ClusterInstancePreset, error)
}

// InstancePresetHandler provides methods for handling operations on namespace-scoped instance presets.
type InstancePresetHandler interface {
	ListInstancePresets(ctx context.Context, cluster, namespace, provider string) (*corev1alpha1.InstancePresetList, error)
	GetInstancePreset(ctx context.Context, cluster, namespace, name string) (*corev1alpha1.InstancePreset, error)
	CreateInstancePreset(ctx context.Context, cluster string, preset *corev1alpha1.InstancePreset) (*corev1alpha1.InstancePreset, error)
	UpdateInstancePreset(ctx context.Context, cluster string, preset *corev1alpha1.InstancePreset) (*corev1alpha1.InstancePreset, error)
	DeleteInstancePreset(ctx context.Context, cluster, namespace, name string) error
}

// ClusterHandler provides methods for handling operations on clusters.
type ClusterHandler interface {
	ListClusters(ctx context.Context) (*api.ClusterList, error)
	GetCluster(ctx context.Context, name string) (*api.Cluster, error)
}

// BackupClassHandler provides methods for handling operations on backup classes.
type BackupClassHandler interface {
	ListBackupClasses(ctx context.Context, cluster, provider string) (*backupv1alpha1.BackupClassList, error)
	GetBackupClass(ctx context.Context, cluster, name string) (*backupv1alpha1.BackupClass, error)
}

// BackupHandler provides methods for handling operations on backups.
type BackupHandler interface {
	ListBackups(ctx context.Context, cluster, namespace string, params *api.ListBackupsParams) (*backupv1alpha1.BackupList, error)
	GetBackup(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.Backup, error)
	CreateBackup(ctx context.Context, cluster string, backup *backupv1alpha1.Backup) (*backupv1alpha1.Backup, error)
	DeleteBackup(ctx context.Context, cluster, namespace, name string, params *api.DeleteBackupParams) error
}

// BackupImportHandler provides methods for handling operations on backup imports.
type BackupImportHandler interface {
	ListBackupImports(ctx context.Context, cluster, namespace string) (*backupv1alpha1.BackupImportList, error)
	GetBackupImport(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.BackupImport, error)
	CreateBackupImport(ctx context.Context, cluster string, backupImport *backupv1alpha1.BackupImport) (*backupv1alpha1.BackupImport, error)
	DeleteBackupImport(ctx context.Context, cluster, namespace, name string) error
}

// RestoreHandler provides methods for handling operations on restores.
type RestoreHandler interface {
	GetRestore(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.Restore, error)
	CreateRestore(ctx context.Context, cluster string, restore *backupv1alpha1.Restore) (*backupv1alpha1.Restore, error)
	DeleteRestore(ctx context.Context, cluster, namespace, name string) error
}

// InstanceBackupHandler provides methods for handling operations on instance backups.
type InstanceBackupHandler interface {
	ListInstanceBackups(ctx context.Context, cluster, namespace, instance string) (*backupv1alpha1.BackupList, error)
}

// StorageClassHandler provides methods for handling operations on Kubernetes storage classes.
type StorageClassHandler interface {
	ListStorageClasses(ctx context.Context, cluster string) (*storagev1.StorageClassList, error)
	GetStorageClass(ctx context.Context, cluster, name string) (*storagev1.StorageClass, error)
}

// MonitoringClassHandler provides methods for handling operations on monitoring classes.
type MonitoringClassHandler interface {
	ListMonitoringClasses(ctx context.Context, cluster, provider string) (*monitoringv1alpha1.MonitoringClassList, error)
	GetMonitoringClass(ctx context.Context, cluster, name string) (*monitoringv1alpha1.MonitoringClass, error)
}

// MonitoringDestinationHandler provides methods for handling operations on monitoring destinations.
// The namespace, and the name on update, come from the request path, never from the object.
type MonitoringDestinationHandler interface {
	ListMonitoringDestinations(ctx context.Context, cluster, namespace string, params *api.ListMonitoringDestinationsParams) (*monitoringv1alpha1.MonitoringDestinationList, error)
	GetMonitoringDestination(ctx context.Context, cluster, namespace, name string) (*monitoringv1alpha1.MonitoringDestination, error)
	CreateMonitoringDestination(ctx context.Context, cluster, namespace string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error)
	UpdateMonitoringDestination(ctx context.Context, cluster, namespace, name string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error)
	DeleteMonitoringDestination(ctx context.Context, cluster, namespace, name string) error
}

// MonitoringBindingHandler provides methods for handling operations on monitoring bindings.
type MonitoringBindingHandler interface {
	ListMonitoringBindings(ctx context.Context, cluster, namespace string, params *api.ListMonitoringBindingsParams) (*monitoringv1alpha1.MonitoringBindingList, error)
	GetMonitoringBinding(ctx context.Context, cluster, namespace, name string) (*monitoringv1alpha1.MonitoringBinding, error)
}

// InstanceRestoreHandler provides methods for handling operations on instance restores.
type InstanceRestoreHandler interface {
	ListInstanceRestores(ctx context.Context, cluster, namespace, instanceName string) (*backupv1alpha1.RestoreList, error)
}

// ConfigMapHandler provides methods for handling operations on configmaps.
type ConfigMapHandler interface {
	CreateConfigMap(ctx context.Context, cluster, namespace string, configMap *corev1.ConfigMap) (*corev1.ConfigMap, error)
	ListConfigMaps(ctx context.Context, cluster, namespace, provider, definition string) (*corev1.ConfigMapList, error)
	GetConfigMap(ctx context.Context, cluster, namespace, name string) (*corev1.ConfigMap, error)
	DeleteConfigMap(ctx context.Context, cluster, namespace, name string) error
}

// SecretHandler provides methods for handling operations on secrets.
type SecretHandler interface {
	CreateSecret(ctx context.Context, cluster, namespace string, secret *corev1.Secret) (*corev1.Secret, error)
	ListSecrets(ctx context.Context, cluster, namespace string, filter SecretFilter) (*corev1.SecretList, error)
	GetSecret(ctx context.Context, cluster, namespace, name string) (*corev1.Secret, error)
	PatchSecret(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1.Secret, error)
	DeleteSecret(ctx context.Context, cluster, namespace, name string) error
}

// SecretFilter selects Secrets by the labels that name their definition.
// Empty fields match any value.
type SecretFilter struct {
	Provider           string
	MonitoringClass    string
	BackupStorageClass string
	Definition         string
}

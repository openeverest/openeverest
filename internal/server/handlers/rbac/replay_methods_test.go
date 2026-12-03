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

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/watch"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// The handler methods of replayHandler: each maps its arguments to its
// operation's params and body, has the table decide, calls the RBAC
// handler, and compares.

// WatchEvents is not replayed: an event stream is filtered event by event
// with eventReadable, the hook that listEvents' replay runs, and opening
// one twice would start a second watch on the test's next.
func (r *replayHandler) WatchEvents(ctx context.Context, cluster string, namespaces []string, resourceVersion string) (watch.Interface, error) { //nolint:ireturn // the handler's signature
	return r.h.WatchEvents(ctx, cluster, namespaces, resourceVersion)
}

func (r *replayHandler) GetUserPermissions(ctx context.Context) (*api.UserPermissions, error) {
	c := r.call("getUserPermissions", "", params())
	want := r.evaluate(ctx, c)
	got, err := r.h.GetUserPermissions(ctx)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateSelfAccessReview(ctx context.Context, review *api.SelfAccessReviewRequest) (*api.SelfAccessReview, error) {
	c := r.call("createSelfAccessReview", "", params())
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateSelfAccessReview(ctx, review)
	r.compare(c, want, err)
	return got, err
}

// GetWhoAmI is compared only for a user's own token. The table has no way
// to say that an operation open to every authenticated caller is refused to
// a plugin acting for the user, which the handler does because a user's
// groups and roles are never shown to plugins (spec 013 §4.8).
func (r *replayHandler) GetWhoAmI(ctx context.Context) (*api.WhoAmI, error) {
	c := r.call("getWhoAmI", "", params())
	want := r.evaluate(ctx, c)
	got, err := r.h.GetWhoAmI(ctx)
	if user, userErr := r.h.userGetter(ctx); userErr == nil && user.Kind == rbac.PrincipalDelegated {
		return got, err
	}
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) GetSettings(ctx context.Context) (*api.Settings, error) {
	c := r.call("getSettings", "", params())
	want := r.evaluate(ctx, c)
	got, err := r.h.GetSettings(ctx)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListNamespaces(ctx context.Context, cluster string) ([]string, error) {
	c := r.call("listNamespaces", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListNamespaces(ctx, cluster) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListNamespaces(ctx, cluster)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) CreateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error) {
	c := r.call("createBackupStorage", cluster, params("namespace", bs.GetNamespace()))
	c.body = bs
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateBackupStorage(ctx, cluster, bs)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) UpdateBackupStorage(ctx context.Context, cluster string, bs *backupv1alpha1.BackupStorage) (*backupv1alpha1.BackupStorage, error) {
	c := r.call("updateBackupStorage", cluster, params("namespace", bs.GetNamespace(), "name", bs.GetName()))
	c.body = bs
	want := r.evaluate(ctx, c)
	got, err := r.h.UpdateBackupStorage(ctx, cluster, bs)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) PatchBackupStorage(ctx context.Context, cluster, namespace, name string, patch []byte) (*backupv1alpha1.BackupStorage, error) {
	c := r.call("patchBackupStorage", cluster, params("namespace", namespace, "name", name))
	c.body = patch
	want := r.evaluate(ctx, c)
	got, err := r.h.PatchBackupStorage(ctx, cluster, namespace, name, patch)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListBackupStorages(ctx context.Context, cluster, namespace string, p *api.ListBackupStoragesParams) (*backupv1alpha1.BackupStorageList, error) {
	c := r.call("listBackupStorages", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) { return next.ListBackupStorages(ctx, cluster, namespace, p) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListBackupStorages(ctx, cluster, namespace, p)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetBackupStorage(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.BackupStorage, error) {
	c := r.call("getBackupStorage", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetBackupStorage(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteBackupStorage(ctx context.Context, cluster, namespace, name string) error {
	c := r.call("deleteBackupStorage", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	err := r.h.DeleteBackupStorage(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) ListBackupStorageClasses(ctx context.Context, cluster string) (*backupv1alpha1.BackupStorageClassList, error) {
	c := r.call("listBackupStorageClasses", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListBackupStorageClasses(ctx, cluster) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListBackupStorageClasses(ctx, cluster)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetBackupStorageClass(ctx context.Context, cluster, name string) (*backupv1alpha1.BackupStorageClass, error) {
	c := r.call("getBackupStorageClass", cluster, params("name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetBackupStorageClass(ctx, cluster, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListProviders(ctx context.Context, cluster string) (*corev1alpha1.ProviderList, error) {
	c := r.call("listProviders", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListProviders(ctx, cluster) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListProviders(ctx, cluster)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetProvider(ctx context.Context, cluster, name string) (*corev1alpha1.Provider, error) {
	c := r.call("getProvider", cluster, params("provider", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetProvider(ctx, cluster, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListPlugins(ctx context.Context, cluster string) (api.PluginDescriptorList, error) {
	c := r.call("listPlugins", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListPlugins(ctx, cluster) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListPlugins(ctx, cluster)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetPluginContext(ctx context.Context, cluster string) (*api.PluginContext, error) {
	c := r.call("getPluginContext", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.GetPluginContext(ctx, cluster) }
	want := r.evaluate(ctx, c)
	got, err := r.h.GetPluginContext(ctx, cluster)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) ListInstances(ctx context.Context, cluster, namespace string) (*corev1alpha1.InstanceList, error) {
	c := r.call("listInstances", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) { return next.ListInstances(ctx, cluster, namespace) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListInstances(ctx, cluster, namespace)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetInstance(ctx context.Context, cluster, namespace, name string) (*corev1alpha1.Instance, error) {
	c := r.call("getInstance", cluster, params("namespace", namespace, "instance", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetInstance(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	c := r.call("createInstance", cluster, params("namespace", instance.GetNamespace()))
	c.body = instance
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateInstance(ctx, cluster, instance)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) UpdateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	c := r.call("updateInstance", cluster, params("namespace", instance.GetNamespace(), "instance", instance.GetName()))
	c.body = instance
	want := r.evaluate(ctx, c)
	got, err := r.h.UpdateInstance(ctx, cluster, instance)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) PatchInstance(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1alpha1.Instance, error) {
	c := r.call("patchInstance", cluster, params("namespace", namespace, "instance", name))
	c.body = patch
	want := r.evaluate(ctx, c)
	got, err := r.h.PatchInstance(ctx, cluster, namespace, name, patch)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteInstance(ctx context.Context, cluster, namespace, name string, p *api.DeleteInstanceParams) error {
	c := r.call("deleteInstance", cluster, params("namespace", namespace, "instance", name))
	want := r.evaluate(ctx, c)
	err := r.h.DeleteInstance(ctx, cluster, namespace, name, p)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) GetInstanceConnection(ctx context.Context, cluster, namespace, name string) (*api.InstanceConnectionDetails, error) {
	c := r.call("getInstanceConnection", cluster, params("namespace", namespace, "instance", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetInstanceConnection(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListClusterInstancePresets(ctx context.Context, cluster string, provider string) (*corev1alpha1.ClusterInstancePresetList, error) {
	c := r.call("listClusterInstancePresets", cluster, params())
	c.list = func(next handlers.Handler) (any, error) {
		return next.ListClusterInstancePresets(ctx, cluster, provider)
	}
	want := r.evaluate(ctx, c)
	got, err := r.h.ListClusterInstancePresets(ctx, cluster, provider)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetClusterInstancePreset(ctx context.Context, cluster, name string) (*corev1alpha1.ClusterInstancePreset, error) {
	c := r.call("getClusterInstancePreset", cluster, params("name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetClusterInstancePreset(ctx, cluster, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListInstancePresets(ctx context.Context, cluster, namespace, provider string) (*corev1alpha1.InstancePresetList, error) {
	c := r.call("listInstancePresets", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) {
		return next.ListInstancePresets(ctx, cluster, namespace, provider)
	}
	want := r.evaluate(ctx, c)
	got, err := r.h.ListInstancePresets(ctx, cluster, namespace, provider)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetInstancePreset(ctx context.Context, cluster, namespace, name string) (*corev1alpha1.InstancePreset, error) {
	c := r.call("getInstancePreset", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetInstancePreset(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateInstancePreset(ctx context.Context, cluster string, preset *corev1alpha1.InstancePreset) (*corev1alpha1.InstancePreset, error) {
	c := r.call("createInstancePreset", cluster, params("namespace", preset.GetNamespace()))
	c.body = preset
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateInstancePreset(ctx, cluster, preset)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) UpdateInstancePreset(ctx context.Context, cluster string, preset *corev1alpha1.InstancePreset) (*corev1alpha1.InstancePreset, error) {
	c := r.call("updateInstancePreset", cluster, params("namespace", preset.GetNamespace(), "name", preset.GetName()))
	c.body = preset
	want := r.evaluate(ctx, c)
	got, err := r.h.UpdateInstancePreset(ctx, cluster, preset)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteInstancePreset(ctx context.Context, cluster, namespace, name string) error {
	c := r.call("deleteInstancePreset", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	err := r.h.DeleteInstancePreset(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) ListClusters(ctx context.Context) (*api.ClusterList, error) {
	c := r.call("listClusters", "", params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListClusters(ctx) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListClusters(ctx)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetCluster(ctx context.Context, name string) (*api.Cluster, error) {
	c := r.call("getCluster", "", params("name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetCluster(ctx, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListBackupClasses(ctx context.Context, cluster, provider string) (*backupv1alpha1.BackupClassList, error) {
	c := r.call("listBackupClasses", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListBackupClasses(ctx, cluster, provider) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListBackupClasses(ctx, cluster, provider)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetBackupClass(ctx context.Context, cluster, name string) (*backupv1alpha1.BackupClass, error) {
	c := r.call("getBackupClass", cluster, params("backupClass", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetBackupClass(ctx, cluster, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListBackups(ctx context.Context, cluster, namespace string, p *api.ListBackupsParams) (*backupv1alpha1.BackupList, error) {
	c := r.call("listBackups", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) { return next.ListBackups(ctx, cluster, namespace, p) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListBackups(ctx, cluster, namespace, p)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetBackup(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.Backup, error) {
	c := r.call("getBackup", cluster, params("namespace", namespace, "backup", name))
	c.stored = func(next handlers.Handler) (any, error) { return next.GetBackup(ctx, cluster, namespace, name) }
	want := r.evaluate(ctx, c)
	got, err := r.h.GetBackup(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateBackup(ctx context.Context, cluster string, backup *backupv1alpha1.Backup) (*backupv1alpha1.Backup, error) {
	c := r.call("createBackup", cluster, params("namespace", backup.GetNamespace()))
	c.body = backup
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateBackup(ctx, cluster, backup)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteBackup(ctx context.Context, cluster, namespace, name string, p *api.DeleteBackupParams) error {
	c := r.call("deleteBackup", cluster, params("namespace", namespace, "backup", name))
	c.stored = func(next handlers.Handler) (any, error) { return next.GetBackup(ctx, cluster, namespace, name) }
	want := r.evaluate(ctx, c)
	err := r.h.DeleteBackup(ctx, cluster, namespace, name, p)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) ListBackupImports(ctx context.Context, cluster, namespace string) (*backupv1alpha1.BackupImportList, error) {
	c := r.call("listBackupImports", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) { return next.ListBackupImports(ctx, cluster, namespace) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListBackupImports(ctx, cluster, namespace)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetBackupImport(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.BackupImport, error) {
	c := r.call("getBackupImport", cluster, params("namespace", namespace, "name", name))
	c.stored = func(next handlers.Handler) (any, error) { return next.GetBackupImport(ctx, cluster, namespace, name) }
	want := r.evaluate(ctx, c)
	got, err := r.h.GetBackupImport(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateBackupImport(ctx context.Context, cluster string, bi *backupv1alpha1.BackupImport) (*backupv1alpha1.BackupImport, error) {
	c := r.call("createBackupImport", cluster, params("namespace", bi.GetNamespace()))
	c.body = bi
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateBackupImport(ctx, cluster, bi)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteBackupImport(ctx context.Context, cluster, namespace, name string) error {
	c := r.call("deleteBackupImport", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	err := r.h.DeleteBackupImport(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) GetRestore(ctx context.Context, cluster, namespace, name string) (*backupv1alpha1.Restore, error) {
	c := r.call("getRestore", cluster, params("namespace", namespace, "restore", name))
	c.stored = func(next handlers.Handler) (any, error) { return next.GetRestore(ctx, cluster, namespace, name) }
	want := r.evaluate(ctx, c)
	got, err := r.h.GetRestore(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateRestore(ctx context.Context, cluster string, restore *backupv1alpha1.Restore) (*backupv1alpha1.Restore, error) {
	c := r.call("createRestore", cluster, params("namespace", restore.GetNamespace()))
	c.body = restore
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateRestore(ctx, cluster, restore)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteRestore(ctx context.Context, cluster, namespace, name string) error {
	c := r.call("deleteRestore", cluster, params("namespace", namespace, "restore", name))
	c.stored = func(next handlers.Handler) (any, error) { return next.GetRestore(ctx, cluster, namespace, name) }
	want := r.evaluate(ctx, c)
	err := r.h.DeleteRestore(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) ListInstanceBackups(ctx context.Context, cluster, namespace, instance string) (*backupv1alpha1.BackupList, error) {
	c := r.call("listInstanceBackups", cluster, params("namespace", namespace, "instance", instance))
	want := r.evaluate(ctx, c)
	got, err := r.h.ListInstanceBackups(ctx, cluster, namespace, instance)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListInstanceRestores(ctx context.Context, cluster, namespace, instance string) (*backupv1alpha1.RestoreList, error) {
	c := r.call("listInstanceRestores", cluster, params("namespace", namespace, "instance", instance))
	want := r.evaluate(ctx, c)
	got, err := r.h.ListInstanceRestores(ctx, cluster, namespace, instance)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListStorageClasses(ctx context.Context, cluster string) (*storagev1.StorageClassList, error) {
	c := r.call("listStorageClasses", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListStorageClasses(ctx, cluster) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListStorageClasses(ctx, cluster)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetStorageClass(ctx context.Context, cluster, name string) (*storagev1.StorageClass, error) {
	c := r.call("getStorageClass", cluster, params("name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetStorageClass(ctx, cluster, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListMonitoringClasses(ctx context.Context, cluster, provider string) (*monitoringv1alpha1.MonitoringClassList, error) {
	c := r.call("listMonitoringClasses", cluster, params())
	c.list = func(next handlers.Handler) (any, error) { return next.ListMonitoringClasses(ctx, cluster, provider) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListMonitoringClasses(ctx, cluster, provider)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetMonitoringClass(ctx context.Context, cluster, name string) (*monitoringv1alpha1.MonitoringClass, error) {
	c := r.call("getMonitoringClass", cluster, params("name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetMonitoringClass(ctx, cluster, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListMonitoringDestinations(ctx context.Context, cluster, namespace string, p *api.ListMonitoringDestinationsParams) (*monitoringv1alpha1.MonitoringDestinationList, error) {
	c := r.call("listMonitoringDestinations", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) {
		return next.ListMonitoringDestinations(ctx, cluster, namespace, p)
	}
	want := r.evaluate(ctx, c)
	got, err := r.h.ListMonitoringDestinations(ctx, cluster, namespace, p)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetMonitoringDestination(ctx context.Context, cluster, namespace, name string) (*monitoringv1alpha1.MonitoringDestination, error) {
	c := r.call("getMonitoringDestination", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetMonitoringDestination(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateMonitoringDestination(ctx context.Context, cluster, namespace string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error) {
	c := r.call("createMonitoringDestination", cluster, params("namespace", namespace))
	c.body = destination
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateMonitoringDestination(ctx, cluster, namespace, destination)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) UpdateMonitoringDestination(ctx context.Context, cluster, namespace, name string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error) {
	c := r.call("updateMonitoringDestination", cluster, params("namespace", namespace, "name", name))
	c.body = destination
	want := r.evaluate(ctx, c)
	got, err := r.h.UpdateMonitoringDestination(ctx, cluster, namespace, name, destination)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteMonitoringDestination(ctx context.Context, cluster, namespace, name string) error {
	c := r.call("deleteMonitoringDestination", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	err := r.h.DeleteMonitoringDestination(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) ListMonitoringBindings(ctx context.Context, cluster, namespace string, p *api.ListMonitoringBindingsParams) (*monitoringv1alpha1.MonitoringBindingList, error) {
	c := r.call("listMonitoringBindings", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) {
		return next.ListMonitoringBindings(ctx, cluster, namespace, p)
	}
	want := r.evaluate(ctx, c)
	got, err := r.h.ListMonitoringBindings(ctx, cluster, namespace, p)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetMonitoringBinding(ctx context.Context, cluster, namespace, name string) (*monitoringv1alpha1.MonitoringBinding, error) {
	c := r.call("getMonitoringBinding", cluster, params("namespace", namespace, "name", name))
	c.stored = func(next handlers.Handler) (any, error) {
		return next.GetMonitoringBinding(ctx, cluster, namespace, name)
	}
	want := r.evaluate(ctx, c)
	got, err := r.h.GetMonitoringBinding(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) CreateConfigMap(ctx context.Context, cluster, namespace string, configMap *corev1.ConfigMap) (*corev1.ConfigMap, error) {
	c := r.call("createConfigMap", cluster, params("namespace", namespace))
	c.body = configMap
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateConfigMap(ctx, cluster, namespace, configMap)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListConfigMaps(ctx context.Context, cluster, namespace, provider, definition string) (*corev1.ConfigMapList, error) {
	c := r.call("listConfigMaps", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) {
		return next.ListConfigMaps(ctx, cluster, namespace, provider, definition)
	}
	want := r.evaluate(ctx, c)
	got, err := r.h.ListConfigMaps(ctx, cluster, namespace, provider, definition)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetConfigMap(ctx context.Context, cluster, namespace, name string) (*corev1.ConfigMap, error) {
	c := r.call("getConfigMap", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetConfigMap(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteConfigMap(ctx context.Context, cluster, namespace, name string) error {
	c := r.call("deleteConfigMap", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	err := r.h.DeleteConfigMap(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) CreateSecret(ctx context.Context, cluster, namespace string, secret *corev1.Secret) (*corev1.Secret, error) {
	c := r.call("createSecret", cluster, params("namespace", namespace))
	c.body = secret
	want := r.evaluate(ctx, c)
	got, err := r.h.CreateSecret(ctx, cluster, namespace, secret)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) ListSecrets(ctx context.Context, cluster, namespace string, filter handlers.SecretFilter) (*corev1.SecretList, error) {
	c := r.call("listSecrets", cluster, params("namespace", namespace))
	c.list = func(next handlers.Handler) (any, error) { return next.ListSecrets(ctx, cluster, namespace, filter) }
	want := r.evaluate(ctx, c)
	got, err := r.h.ListSecrets(ctx, cluster, namespace, filter)
	r.compareList(c, want, got, err)
	return got, err
}

func (r *replayHandler) GetSecret(ctx context.Context, cluster, namespace, name string) (*corev1.Secret, error) {
	c := r.call("getSecret", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	got, err := r.h.GetSecret(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) PatchSecret(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1.Secret, error) {
	c := r.call("patchSecret", cluster, params("namespace", namespace, "name", name))
	c.body = patch
	want := r.evaluate(ctx, c)
	got, err := r.h.PatchSecret(ctx, cluster, namespace, name, patch)
	r.compare(c, want, err)
	return got, err
}

func (r *replayHandler) DeleteSecret(ctx context.Context, cluster, namespace, name string) error {
	c := r.call("deleteSecret", cluster, params("namespace", namespace, "name", name))
	want := r.evaluate(ctx, c)
	err := r.h.DeleteSecret(ctx, cluster, namespace, name)
	r.compare(c, want, err)
	return err
}

func (r *replayHandler) ListEvents(ctx context.Context, cluster string, namespaces []string, limit int64, continueToken string) (*eventsv1.EventList, error) {
	c := r.call("listEvents", cluster, params())
	c.list = func(next handlers.Handler) (any, error) {
		return next.ListEvents(ctx, cluster, namespaces, limit, continueToken)
	}
	want := r.evaluate(ctx, c)
	got, err := r.h.ListEvents(ctx, cluster, namespaces, limit, continueToken)
	r.compareList(c, want, got, err)
	return got, err
}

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

package metrics

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllertest"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	extensionsv1 "github.com/openeverest/openeverest/api/v2/extensions/v1"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
)

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	utilruntime.Must(oecorev1.AddToScheme(s))
	utilruntime.Must(extensionsv1.AddToScheme(s))
	utilruntime.Must(backupv1.AddToScheme(s))
	utilruntime.Must(monitoringv1.AddToScheme(s))
	return s
}

func condition(t, status string) metav1.Condition {
	return metav1.Condition{Type: t, Status: metav1.ConditionStatus(status), Reason: "Test"}
}

// gather registers the collector on a pedantic registry, which fails on
// series that don't match their declared descriptor, and returns every sample
// as "name{label="value",...}" with labels sorted.
func gather(t *testing.T, c prometheus.Collector) map[string]float64 {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	require.NoError(t, reg.Register(c))
	families, err := reg.Gather()
	require.NoError(t, err)
	out := make(map[string]float64)
	for _, f := range families {
		for _, m := range f.GetMetric() {
			labels := make([]string, 0, len(m.GetLabel()))
			for _, l := range m.GetLabel() {
				labels = append(labels, fmt.Sprintf("%s=%q", l.GetName(), l.GetValue()))
			}
			sort.Strings(labels)
			out[f.GetName()+"{"+strings.Join(labels, ",")+"}"] = m.GetGauge().GetValue()
		}
	}
	return out
}

// series formats a sample the way gather does, from label name, value pairs.
func series(name string, kv ...string) string {
	labels := make([]string, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		labels = append(labels, fmt.Sprintf("%s=%q", kv[i], kv[i+1]))
	}
	sort.Strings(labels)
	return name + "{" + strings.Join(labels, ",") + "}"
}

func leader() bool { return true }

func synced(context.Context) bool { return true }

// newCollector returns a Collector for the leader over a synced reader that
// recomputes every scrape.
func newCollector(reader client.Reader) *Collector {
	return NewCollector(reader, Options{IsLeader: leader, Synced: synced}, logr.Discard())
}

// onlyBuildInfo asserts that a scrape emitted openeverest_build_info alone.
func onlyBuildInfo(t *testing.T, got map[string]float64) {
	t.Helper()
	require.Len(t, got, 1)
	for s := range got {
		assert.True(t, strings.HasPrefix(s, "openeverest_build_info{"), s)
	}
}

func TestCollector(t *testing.T) {
	t.Parallel()

	firstBackup := metav1.NewTime(time.Unix(1_700_000_000, 0))
	lastBackup := metav1.NewTime(time.Unix(1_700_086_400, 0))
	ns := "team-a"
	instanceRef := &common.ObjectRef{Name: "db1"}

	objects := []client.Object{
		&extensionsv1.Plugin{
			ObjectMeta: metav1.ObjectMeta{Name: "plugin-hub"},
			Spec:       extensionsv1.PluginSpec{Version: "0.3.0"},
		},
		&oecorev1.Provider{
			ObjectMeta: metav1.ObjectMeta{Name: "percona-server-mongodb"},
			Status: oecorev1.ProviderStatus{
				ContractVersion: "2.0.0",
				Conditions:      []metav1.Condition{condition("Ready", "True")},
			},
		},
		&monitoringv1.MonitoringClass{
			ObjectMeta: metav1.ObjectMeta{Name: "prometheus"},
			Spec:       monitoringv1.MonitoringClassSpec{ControllerName: "openeverest.io/prometheus"},
			Status: monitoringv1.MonitoringClassStatus{
				Conditions: []metav1.Condition{condition(monitoringv1.MonitoringClassConditionAccepted, "True")},
			},
		},
		&backupv1.BackupClass{
			ObjectMeta: metav1.ObjectMeta{Name: "pbm"},
			Spec: backupv1.BackupClassSpec{
				ProviderManaged: &backupv1.ProviderManagedSpec{ProviderRef: common.ObjectRef{Name: "percona-server-mongodb"}},
			},
		},
		&backupv1.BackupStorageClass{ObjectMeta: metav1.ObjectMeta{Name: "s3"}},
		&backupv1.BackupStorage{
			ObjectMeta: metav1.ObjectMeta{Name: "store", Namespace: ns},
			Spec:       backupv1.BackupStorageSpec{BackupStorageClassRef: common.ObjectRef{Name: "s3"}},
			Status: backupv1.BackupStorageStatus{
				Conditions: []metav1.Condition{condition(backupv1.BackupStorageConditionAccepted, "False")},
			},
		},
		&monitoringv1.MonitoringDestination{
			ObjectMeta: metav1.ObjectMeta{Name: "dest", Namespace: ns},
			Spec:       monitoringv1.MonitoringDestinationSpec{ClassRef: common.ObjectRef{Name: "prometheus"}},
			Status: monitoringv1.MonitoringDestinationStatus{
				Conditions: []metav1.Condition{condition(monitoringv1.MonitoringDestinationConditionReady, "False")},
			},
		},
		&oecorev1.Instance{
			ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: ns},
			Spec: oecorev1.InstanceSpec{
				ProviderRef: common.ObjectRef{Name: "percona-server-mongodb"},
				Version:     "8.0",
				Backup: &oecorev1.InstanceBackupSpec{
					Enabled: true,
					Storages: []oecorev1.InstanceBackupStorage{
						{StorageRef: common.ObjectRef{Name: "store"}, Schedules: []oecorev1.InstanceBackupSchedule{{Name: "daily", Enabled: true}}},
						{StorageRef: common.ObjectRef{Name: "never"}, Schedules: []oecorev1.InstanceBackupSchedule{{Name: "hourly", Enabled: true}}},
						{StorageRef: common.ObjectRef{Name: "unscheduled"}},
					},
				},
				Components: map[string]oecorev1.ComponentSpec{
					"engine": {
						Replicas: ptr.To[int32](3),
						Resources: &corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("500m"),
								corev1.ResourceMemory: resource.MustParse("1Gi"),
							},
							Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
						},
						Storage: &oecorev1.Storage{Size: resource.MustParse("10Gi")},
					},
				},
			},
			Status: oecorev1.InstanceStatus{
				Phase:   oecorev1.InstancePhaseProvisioned,
				Version: "8.0.12",
				Conditions: []metav1.Condition{
					condition(oecorev1.ConditionReady, "True"),
					condition(oecorev1.ConditionStalled, "False"),
					// Not a summary condition: not exported.
					condition(oecorev1.ConditionSynced, "True"),
				},
				Components: []oecorev1.ComponentStatus{
					{Name: "engine", DesiredReplicas: ptr.To[int32](3), Replicas: ptr.To[int32](3), ReadyReplicas: ptr.To[int32](2)},
				},
				Backup: &oecorev1.InstanceBackupStatus{Storages: []oecorev1.InstanceBackupStorageStatus{
					{Name: "store", PITR: &oecorev1.InstanceBackupStoragePITRStatus{State: oecorev1.PITRStateAvailable}},
				}},
			},
		},
		&backupv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: ns},
			Spec: backupv1.BackupSpec{
				Origin:     backupv1.BackupOrigin{Type: backupv1.BackupOriginTypeInstance, InstanceRef: instanceRef},
				StorageRef: common.ObjectRef{Name: "store"},
			},
			Status: backupv1.BackupStatus{State: backupv1.BackupStateSucceeded, CompletedAt: &firstBackup},
		},
		&backupv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b2", Namespace: ns},
			Spec: backupv1.BackupSpec{
				Origin:     backupv1.BackupOrigin{Type: backupv1.BackupOriginTypeInstance, InstanceRef: instanceRef},
				StorageRef: common.ObjectRef{Name: "store"},
			},
			Status: backupv1.BackupStatus{State: backupv1.BackupStateSucceeded, CompletedAt: &lastBackup},
		},
		&backupv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b3", Namespace: ns},
			Spec: backupv1.BackupSpec{
				Origin:     backupv1.BackupOrigin{Type: backupv1.BackupOriginTypeInstance, InstanceRef: instanceRef},
				StorageRef: common.ObjectRef{Name: "store"},
			},
			Status: backupv1.BackupStatus{State: backupv1.BackupStateFailed},
		},
		&backupv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "imported", Namespace: ns},
			Spec: backupv1.BackupSpec{
				Origin:     backupv1.BackupOrigin{Type: backupv1.BackupOriginTypeExternal},
				StorageRef: common.ObjectRef{Name: "store"},
			},
			Status: backupv1.BackupStatus{State: backupv1.BackupStateSucceeded, CompletedAt: &lastBackup},
		},
		&backupv1.Restore{
			ObjectMeta: metav1.ObjectMeta{Name: "r1", Namespace: ns},
			Spec:       backupv1.RestoreSpec{InstanceRef: common.ObjectRef{Name: "db1"}},
		},
	}
	reader := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(objects...).Build()

	got := gather(t, newCollector(reader))

	// db1 labels a series of team-a/db1 with the labels given as name, value pairs.
	db1 := func(name string, kv ...string) string {
		return series(name, append([]string{labelNamespace, "team-a", labelInstance, "db1"}, kv...)...)
	}
	want := map[string]float64{
		series("openeverest_provider_info", "contract_version", "2.0.0", labelProvider, "percona-server-mongodb"):                    1,
		series("openeverest_provider_condition", "condition", "Ready", labelProvider, "percona-server-mongodb", "status", "true"):    1,
		series("openeverest_provider_condition", "condition", "Ready", labelProvider, "percona-server-mongodb", "status", "false"):   0,
		series("openeverest_class_info", "controller", "openeverest.io/prometheus", "kind", "MonitoringClass", "name", "prometheus"): 1,
		series("openeverest_class_accepted", "kind", "MonitoringClass", "name", "prometheus", "status", "true"):                      1,
		series("openeverest_class_info", "controller", "percona-server-mongodb", "kind", "BackupClass", "name", "pbm"):               1,
		series("openeverest_class_info", "controller", "", "kind", "BackupStorageClass", "name", "s3"):                               1,
		series("openeverest_backup_storage_info", "class", "s3", "name", "store", labelNamespace, "team-a"):                          1,
		series("openeverest_monitoring_destination_info", "class", "prometheus", "name", "dest", labelNamespace, "team-a"):           1,
		series("openeverest_monitoring_destination_ready", "name", "dest", labelNamespace, "team-a", "status", "false"):              1,
		db1("openeverest_instance_info", labelProvider, "percona-server-mongodb", "version", "8.0.12"):                               1,
		db1("openeverest_instance_phase", "phase", "Provisioned"):                                                                    1,
		db1("openeverest_instance_phase", "phase", "Pending"):                                                                        0,
		db1("openeverest_instance_condition", "condition", "Ready", "status", "true"):                                                1,
		db1("openeverest_instance_condition", "condition", "Stalled", "status", "false"):                                             1,
		db1("openeverest_instance_condition", "condition", "Stalled", "status", "true"):                                              0,
		db1("openeverest_instance_component_replicas", "component", "engine", "kind", "desired"):                                     3,
		db1("openeverest_instance_component_replicas", "component", "engine", "kind", "ready"):                                       2,
		db1("openeverest_instance_resource_requests", "component", "engine", "resource", "cpu"):                                      1.5,
		db1("openeverest_instance_resource_requests", "component", "engine", "resource", "memory"):                                   3 * 1024 * 1024 * 1024,
		db1("openeverest_instance_resource_requests", "component", "engine", "resource", "storage"):                                  30 * 1024 * 1024 * 1024,
		db1("openeverest_instance_resource_limits", "component", "engine", "resource", "cpu"):                                        3,
		db1("openeverest_instance_pitr_available", "storage", "store"):                                                               1,
		db1("openeverest_instance_last_successful_backup_timestamp_seconds", "storage", "store"):                                     float64(lastBackup.Unix()),
		db1("openeverest_instance_last_successful_backup_timestamp_seconds", "storage", "never"):                                     0,
		series("openeverest_plugin_info", "name", "plugin-hub", "version", "0.3.0"):                                                  1,
		series("openeverest_backup_storage_accepted", "name", "store", labelNamespace, "team-a", "status", "false"):                  1,
		db1("openeverest_backups", "state", "Succeeded", "storage", "store"):                                                         2,
		db1("openeverest_backups", "state", "Failed", "storage", "store"):                                                            1,
		series("openeverest_backups", labelInstance, "", labelNamespace, "team-a", "state", "Succeeded", "storage", "store"):         1,
		db1("openeverest_restores", "state", "Unknown"):                                                                              1,
	}
	for s, value := range want {
		if assert.Contains(t, got, s) {
			assert.InDelta(t, value, got[s], 0.001, s)
		}
	}
	assert.NotContains(t, got, db1("openeverest_instance_resource_limits", "component", "engine", "resource", "memory"),
		"a resource the spec doesn't set is not exported",
	)
	assert.NotContains(t, got, db1("openeverest_instance_last_successful_backup_timestamp_seconds", "storage", "unscheduled"),
		"a storage without an enabled schedule is not expected to have backups",
	)
	for s := range got {
		assert.NotContains(t, s, `condition="Synced"`, "only summary conditions are exported")
	}
}

// TestCollectorReusesRecentResult checks that scrapes within ReuseFor share
// one result, and that the series of a deleted object disappear after it.
func TestCollectorReusesRecentResult(t *testing.T) {
	t.Parallel()

	inst := &oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "team-a"}}
	lists := 0
	countLists := interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists++
			return c.List(ctx, list, opts...)
		},
	}
	reader := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(inst).WithInterceptorFuncs(countLists).Build()
	now := time.Unix(1_700_000_000, 0)
	opts := Options{
		IsLeader: leader,
		Synced:   synced,
		ReuseFor: 10 * time.Second,
		Now:      func() time.Time { return now },
	}
	c := NewCollector(reader, opts, logr.Discard())
	info := series("openeverest_instance_info", labelNamespace, "team-a", labelInstance, "db1", labelProvider, "", "version", "")

	require.Contains(t, gather(t, c), info)
	listsPerScrape := lists
	require.NoError(t, reader.Delete(context.Background(), inst))

	now = now.Add(9 * time.Second)
	assert.Contains(t, gather(t, c), info, "a scrape within ReuseFor reuses the last result")
	assert.Equal(t, listsPerScrape, lists, "a reused result reads nothing")

	now = now.Add(2 * time.Second)
	assert.NotContains(t, gather(t, c), info)
}

func TestCollectorOnlyLeaderEmitsInventory(t *testing.T) {
	t.Parallel()

	inst := &oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "team-a"}}
	reader := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(inst).Build()

	opts := Options{IsLeader: func() bool { return false }, Synced: synced}
	onlyBuildInfo(t, gather(t, NewCollector(reader, opts, logr.Discard())))
}

// TestCollectorDoesNotWaitForTheCache checks that a scrape before the cache
// has synced emits no inventory and reads nothing.
func TestCollectorDoesNotWaitForTheCache(t *testing.T) {
	t.Parallel()

	failLists := interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			t.Error("a scrape listed objects before the cache synced")
			return nil
		},
	}
	reader := fake.NewClientBuilder().WithScheme(newScheme(t)).WithInterceptorFuncs(failLists).Build()

	opts := Options{IsLeader: leader, Synced: func(context.Context) bool { return false }}
	onlyBuildInfo(t, gather(t, NewCollector(reader, opts, logr.Discard())))
}

func TestCacheSynced(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	backupGVK := backupv1.GroupVersion.WithKind("Backup")
	for _, tc := range []struct {
		name      string
		informers *informertest.FakeInformers
		want      bool
	}{
		{
			name:      "every informer synced",
			informers: &informertest.FakeInformers{Scheme: newScheme(t)},
			want:      true,
		},
		{
			name: "one informer still syncing",
			informers: &informertest.FakeInformers{
				Scheme: newScheme(t),
				InformersByGVK: map[schema.GroupVersionKind]toolscache.SharedIndexInformer{
					backupGVK: controllertest.NewFakeInformer(),
				},
			},
			want: false,
		},
		{
			name:      "a kind the API server doesn't serve",
			informers: &informertest.FakeInformers{Scheme: newScheme(t), Error: errors.New("no matches for kind")},
			want:      false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, CacheSynced(tc.informers)(ctx))
		})
	}
}

func TestCollectorSurvivesRepeatedConditions(t *testing.T) {
	t.Parallel()

	inst := &oecorev1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "team-a"},
		Status: oecorev1.InstanceStatus{Conditions: []metav1.Condition{
			condition(oecorev1.ConditionReady, "True"),
			condition(oecorev1.ConditionReady, "False"),
		}},
	}
	reader := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(inst).Build()

	got := gather(t, newCollector(reader))

	ready := series("openeverest_instance_condition",
		labelNamespace, "team-a", labelInstance, "db1", "condition", "Ready", "status", "true",
	)
	assert.InDelta(t, 1, got[ready], 0)
}

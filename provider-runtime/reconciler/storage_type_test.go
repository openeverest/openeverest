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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	"github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// storageTypeProviderObject declares one topology, the default, whose engine
// runs valkey or valkey-sentinel and may be Ephemeral.
func storageTypeProviderObject() *v1alpha1.Provider {
	provider := readyTestProviderObject()
	provider.Spec.ComponentTypes = map[string]v1alpha1.ComponentType{"valkey": {}, "valkey-sentinel": {}}
	provider.Spec.Components = map[string]v1alpha1.Component{"engine": {Type: "valkey"}}
	enum := func(values ...string) []apiextensionsv1.JSON {
		out := make([]apiextensionsv1.JSON, 0, len(values))
		for _, v := range values {
			out = append(out, apiextensionsv1.JSON{Raw: []byte(`"` + v + `"`)})
		}
		return out
	}
	provider.Spec.Topologies = map[string]v1alpha1.Topology{"replication": {Components: map[string]v1alpha1.TopologyComponent{
		"engine": {SupportedFields: &common.ParametersSchema{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
			Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"type": {Enum: enum("valkey", "valkey-sentinel")},
				"storage": {Properties: map[string]apiextensionsv1.JSONSchemaProps{
					"size": {},
					"type": {Enum: enum(string(v1alpha1.StorageTypePersistent), string(v1alpha1.StorageTypeEphemeral))},
				}},
			},
		}}},
	}}}
	provider.Spec.DefaultTopology = "replication"
	return provider
}

func persistentStorage() *v1alpha1.Storage {
	return &v1alpha1.Storage{Type: v1alpha1.StorageTypePersistent, Size: resource.MustParse("10Gi")}
}

func ephemeralStorage() *v1alpha1.Storage {
	return &v1alpha1.Storage{Type: v1alpha1.StorageTypeEphemeral}
}

// withEngine sets the engine's type and storage; the topology is recorded, so
// a pass records nothing but the storage.
func withEngine(componentType string, storage *v1alpha1.Storage) func(*v1alpha1.Instance) {
	return func(in *v1alpha1.Instance) {
		in.Spec.Components = map[string]v1alpha1.ComponentSpec{"engine": {Type: componentType, Storage: storage}}
		withRecordedTopology("replication")(in)
	}
}

// withRecordedEngineStorage records the engine's storage type for its type.
func withRecordedEngineStorage(componentType string, storageType v1alpha1.StorageType) func(*v1alpha1.Instance) {
	return func(in *v1alpha1.Instance) {
		in.Status.Components = []v1alpha1.ComponentStatus{{
			Name: "engine", Type: componentType, Storage: &v1alpha1.ComponentStorageStatus{Type: storageType},
		}}
	}
}

// withSyncedGeneration marks the current generation as synced, so it was
// accepted before.
func withSyncedGeneration(in *v1alpha1.Instance) {
	in.Status.Conditions = []metav1.Condition{{
		Type: v1alpha1.ConditionSynced, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonSynced,
		ObservedGeneration: in.Generation, LastTransitionTime: metav1.Now(),
	}}
}

func all(mutate ...func(*v1alpha1.Instance)) func(*v1alpha1.Instance) {
	return func(in *v1alpha1.Instance) {
		for _, m := range mutate {
			m(in)
		}
	}
}

// recordedStorage returns the storage records of in's status, as
// component type/storage type by component.
func recordedStorage(in *v1alpha1.Instance) map[string]string {
	var out map[string]string
	for _, c := range in.Status.Components {
		if c.Storage == nil || c.Storage.Type == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[c.Name] = c.Type + "/" + string(c.Storage.Type)
	}
	return out
}

// TestReconcile_RecordsTheStorageTypeBeforeTheFirstSync checks that a pass
// records the storage type of each component with storage, and the
// component's type with it, and requeues without calling Sync, and that
// Sync runs on the next pass with the record kept. Nothing is recorded for a
// component without storage or a Persistent storage without a size.
func TestReconcile_RecordsTheStorageTypeBeforeTheFirstSync(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(*v1alpha1.Instance)
		want   map[string]string
	}{
		{name: "a Persistent storage", mutate: withEngine("valkey", persistentStorage()), want: map[string]string{"engine": "valkey/Persistent"}},
		{name: "an Ephemeral storage", mutate: withEngine("valkey", ephemeralStorage()), want: map[string]string{"engine": "valkey/Ephemeral"}},
		{
			name:   "a storage without a type is Persistent",
			mutate: withEngine("valkey", &v1alpha1.Storage{Size: resource.MustParse("10Gi")}),
			want:   map[string]string{"engine": "valkey/Persistent"},
		},
		{name: "a component without a type", mutate: withEngine("", persistentStorage()), want: map[string]string{"engine": "/Persistent"}},
		{
			name: "storage given to a component that had none, after it synced",
			mutate: all(withEngine("valkey", ephemeralStorage()), withSyncedGeneration, func(in *v1alpha1.Instance) {
				in.Status.Components = []v1alpha1.ComponentStatus{{Name: "engine", Replicas: new(int32(1))}}
			}),
			want: map[string]string{"engine": "valkey/Ephemeral"},
		},
		// Only an Instance stored before the size was required has one, and
		// it was synced then.
		{
			name:   "a Persistent storage without a size",
			mutate: all(withEngine("valkey", &v1alpha1.Storage{Type: v1alpha1.StorageTypePersistent}), withSyncedGeneration),
		},
		{name: "no storage", mutate: withEngine("valkey", nil)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &readyTestProvider{status: controller.Ready()}
			r := newReadyTestReconciler(p, storageTypeProviderObject(), readyTestInstance(tc.mutate))

			got, res := reconcileOnce(t, r)
			if tc.want == nil {
				assert.Nil(t, recordedStorage(got))
				assert.Equal(t, 1, p.syncs, "with nothing to record, Sync runs at once")
				return
			}
			assert.Equal(t, tc.want, recordedStorage(got))
			assert.Zero(t, p.syncs, "Sync must not run before the storage type is recorded")
			assert.Positive(t, res.RequeueAfter, "the pass that records the storage type requeues")

			got, _ = reconcileOnce(t, r)
			assert.Equal(t, 1, p.syncs)
			assert.Equal(t, tc.want, recordedStorage(got), "the record stays once the provider is called")
			requireReady(t, got, metav1.ConditionTrue, v1alpha1.ReasonReady)
		})
	}
}

// TestReconcile_RecordsTheTopologyAndTheStorageTypeInOneWrite checks that a
// new Instance's topology and storage types are recorded by the same write.
func TestReconcile_RecordsTheTopologyAndTheStorageTypeInOneWrite(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	in := readyTestInstance(func(in *v1alpha1.Instance) {
		in.Spec.Components = map[string]v1alpha1.ComponentSpec{"engine": {Type: "valkey", Storage: persistentStorage()}}
	})
	var writes []map[string]any
	record := dryRunApplies(nil)
	c := readyTestClient(storageTypeProviderObject(), in).WithInterceptorFuncs(interceptor.Funcs{
		SubResourceApply: func(ctx context.Context, c client.Client, subResource string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			if u, ok := obj.(interface{ UnstructuredContent() map[string]any }); ok && !isDryRun(opts) {
				writes = append(writes, runtime.DeepCopyJSON(u.UnstructuredContent()))
			}
			return record(ctx, c, subResource, obj, opts...)
		},
	}).Build()
	r := &ProviderReconciler{provider: p, Client: c}

	got, _ := reconcileOnce(t, r)

	require.NotEmpty(t, writes)
	topology, _, _ := unstructured.NestedString(writes[0], "status", "topology", "type")
	assert.Equal(t, "replication", topology)
	components, _, _ := unstructured.NestedSlice(writes[0], "status", "components")
	require.Len(t, components, 1)
	engine, ok := components[0].(map[string]any)
	require.True(t, ok)
	storageType, _, _ := unstructured.NestedString(engine, "storage", "type")
	assert.Equal(t, "Persistent", storageType)
	assert.Zero(t, p.syncs)
	assert.Equal(t, "replication", got.Status.Topology.Type)
	assert.Equal(t, map[string]string{"engine": "valkey/Persistent"}, recordedStorage(got))
}

// TestReconcile_StorageTypeChangeIsRejected checks that a generation whose
// storage type differs from the recorded one is rejected as a whole: the
// provider is not called, and the condition names the recorded type. A
// generation that was synced before is no exception.
func TestReconcile_StorageTypeChangeIsRejected(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		storage  *v1alpha1.Storage
		recorded v1alpha1.StorageType
		want     string
	}{
		{
			name:     "Persistent to Ephemeral",
			storage:  ephemeralStorage(),
			recorded: v1alpha1.StorageTypePersistent,
			want: "spec.components[engine].storage.type: Forbidden: " +
				"storage.type cannot change from Persistent to Ephemeral: set it back to Persistent",
		},
		{
			name:     "Ephemeral to Persistent",
			storage:  persistentStorage(),
			recorded: v1alpha1.StorageTypeEphemeral,
			want: "spec.components[engine].storage.type: Forbidden: " +
				"storage.type cannot change from Ephemeral to Persistent: set it back to Ephemeral",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &readyTestProvider{status: controller.Ready()}
			r := newReadyTestReconciler(p, storageTypeProviderObject(), readyTestInstance(all(
				withEngine("valkey", tc.storage), withSyncedGeneration, withRecordedEngineStorage("valkey", tc.recorded),
			)))

			got, _ := reconcileOnce(t, r)

			assert.Zero(t, p.syncs, "Sync must not run")
			assert.Zero(t, p.statuses, "Status must not run")
			assert.Zero(t, p.calls, "Validate must not run")
			ready := requireReady(t, got, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed)
			assert.Equal(t, tc.want, ready.Message)
			assert.True(t, meta.IsStatusConditionTrue(got.Status.Conditions, v1alpha1.ConditionStalled))
			assert.Equal(t, map[string]string{"engine": "valkey/" + string(tc.recorded)}, recordedStorage(got), "the record stays")
		})
	}
}

// TestReconcile_StorageTypeChangeExemptions checks the changes the record
// does not bind, as at admission: they pass, and the new record is written
// before the provider is handed them.
func TestReconcile_StorageTypeChangeExemptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(*v1alpha1.Instance)
		want   map[string]string
	}{
		{
			name: "a write that changes the component's type",
			mutate: all(
				withEngine("valkey-sentinel", ephemeralStorage()), withRecordedEngineStorage("valkey", v1alpha1.StorageTypePersistent),
			),
			want: map[string]string{"engine": "valkey-sentinel/Ephemeral"},
		},
		{
			name: "a type set where none was recorded",
			mutate: all(
				withEngine("valkey", persistentStorage()), withRecordedEngineStorage("", v1alpha1.StorageTypePersistent),
			),
			want: map[string]string{"engine": "valkey/Persistent"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &readyTestProvider{status: controller.Ready()}
			r := newReadyTestReconciler(p, storageTypeProviderObject(), readyTestInstance(tc.mutate))

			got, _ := reconcileOnce(t, r)
			assert.Zero(t, p.syncs, "the new record is written before Sync")
			assert.Equal(t, tc.want, recordedStorage(got))
			assert.False(t, meta.IsStatusConditionTrue(got.Status.Conditions, v1alpha1.ConditionStalled))

			got, _ = reconcileOnce(t, r)
			assert.Equal(t, 1, p.syncs)
			assert.Equal(t, tc.want, recordedStorage(got))
		})
	}
}

// TestReconcile_StorageTypeNotRecorded checks that an Instance CRD that
// drops the storage records stalls the Instance with a reason that says so,
// instead of recording them again on every pass without ever calling Sync.
func TestReconcile_StorageTypeNotRecorded(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	writes := 0
	in := readyTestInstance(withEngine("valkey", persistentStorage()))
	c := readyTestClient(storageTypeProviderObject(), in).WithInterceptorFuncs(interceptor.Funcs{
		SubResourceApply: dryRunApplies(func(obj runtime.ApplyConfiguration) {
			// An Instance CRD older than the fields prunes them.
			if u, ok := obj.(interface{ UnstructuredContent() map[string]any }); ok {
				components, _, _ := unstructured.NestedSlice(u.UnstructuredContent(), "status", "components")
				for _, entry := range components {
					if c, ok := entry.(map[string]any); ok {
						delete(c, "type")
						unstructured.RemoveNestedField(c, "storage", "type")
					}
				}
				if components != nil {
					require.NoError(t, unstructured.SetNestedSlice(u.UnstructuredContent(), components, "status", "components"))
				}
			}
			writes++
		}),
	}).Build()
	r := &ProviderReconciler{provider: p, Client: c}

	got, res := reconcileOnce(t, r)
	assert.Zero(t, p.syncs, "Sync must not run while the storage type cannot be recorded")
	assert.Nil(t, recordedStorage(got))
	ready := requireReady(t, got, metav1.ConditionFalse, v1alpha1.ReasonStorageTypeNotRecorded)
	assert.Contains(t, ready.Message, "The storage type of component engine could not be recorded")
	assert.Contains(t, ready.Message, "upgrade OpenEverest")
	assert.True(t, meta.IsStatusConditionTrue(got.Status.Conditions, v1alpha1.ConditionStalled))
	assert.Equal(t, recordRecheck, res.RequeueAfter)

	_, res = reconcileOnce(t, r)
	assert.Zero(t, p.syncs)
	assert.Equal(t, recordRecheck, res.RequeueAfter)
	written := writes
	again, _ := reconcileOnce(t, r)
	assert.Equal(t, got.Status.Conditions, again.Status.Conditions, "the stall does not come and go")
	assert.Equal(t, written+1, writes, "each pass tries to record the storage type once, as a dry run")
}

// TestReconcile_StatusReportsKeepTheRecordedStorageType checks that what a
// provider reports about a component, with or without the pods counted,
// never clears or changes the storage type the runtime recorded for it.
func TestReconcile_StatusReportsKeepTheRecordedStorageType(t *testing.T) {
	t.Parallel()

	for _, countPods := range []bool{false, true} {
		t.Run(map[bool]string{false: "without a pod watch", true: "with a pod watch"}[countPods], func(t *testing.T) {
			t.Parallel()
			p := &readyTestProvider{status: controller.Ready().WithStorageSize("engine", resource.MustParse("12Gi"))}
			p.sync = func(c *controller.Context) { c.PodLabels("engine") }
			r := newReadyTestReconciler(p, storageTypeProviderObject(), readyTestInstance(all(
				withEngine("valkey", persistentStorage()), withRecordedEngineStorage("valkey", v1alpha1.StorageTypePersistent),
			)))
			if countPods {
				scheme := runtime.NewScheme()
				require.NoError(t, corev1.AddToScheme(scheme))
				inTeamA := func(p *corev1.Pod) { p.Namespace = "team-a" }
				pods := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
					componentPod("orders-0", "orders", "engine", true, inTeamA),
				).Build()
				r.pods.Store(client.Reader(pods))
			}

			got, _ := reconcileOnce(t, r)
			assert.Equal(t, 1, p.syncs)
			require.Len(t, got.Status.Components, 1)
			engine := got.Status.Components[0]
			assert.Equal(t, "valkey", engine.Type)
			require.NotNil(t, engine.Storage)
			assert.Equal(t, v1alpha1.StorageTypePersistent, engine.Storage.Type)
			require.NotNil(t, engine.Storage.Size)
			assert.Equal(t, "12Gi", engine.Storage.Size.String())
			if countPods {
				assert.Equal(t, new(int32(1)), engine.Replicas)
			}

			p.status = controller.Ready()
			got, _ = reconcileOnce(t, r)
			require.Len(t, got.Status.Components, 1)
			engine = got.Status.Components[0]
			require.NotNil(t, engine.Storage)
			assert.Equal(t, v1alpha1.StorageTypePersistent, engine.Storage.Type, "a report without a size keeps the type")
			assert.Nil(t, engine.Storage.Size)
			assert.Equal(t, "valkey", engine.Type)
		})
	}
}

// TestReconcile_RemovedComponentLosesItsStorageRecord checks that the
// record of a component the spec no longer has is removed.
func TestReconcile_RemovedComponentLosesItsStorageRecord(t *testing.T) {
	t.Parallel()
	provider := storageTypeProviderObject()
	topology := provider.Spec.Topologies["replication"]
	topology.Components["proxy"] = v1alpha1.TopologyComponent{Optional: true}
	provider.Spec.Topologies["replication"] = topology
	provider.Spec.Components["proxy"] = v1alpha1.Component{Type: "valkey"}
	p := &readyTestProvider{status: controller.Ready()}
	r := newReadyTestReconciler(p, provider, readyTestInstance(all(
		withEngine("valkey", persistentStorage()),
		func(in *v1alpha1.Instance) {
			in.Status.Components = []v1alpha1.ComponentStatus{
				{Name: "engine", Type: "valkey", Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypePersistent}},
				{Name: "proxy", Type: "valkey", Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypeEphemeral}},
			}
		},
	)))

	got, _ := reconcileOnce(t, r)

	assert.Equal(t, 1, p.syncs)
	assert.Equal(t, map[string]string{"engine": "valkey/Persistent"}, recordedStorage(got))
}

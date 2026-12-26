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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
)

// topologyProviderObject declares two topologies, replicaSet the default.
func topologyProviderObject(defaultTopology string) *v1alpha1.Provider {
	provider := readyTestProviderObject()
	provider.Spec.Topologies = map[string]v1alpha1.Topology{"replicaSet": {}, "sharded": {}}
	provider.Spec.DefaultTopology = defaultTopology
	return provider
}

func withSpecTopology(topology string) func(*v1alpha1.Instance) {
	return func(in *v1alpha1.Instance) { in.Spec.Topology = &v1alpha1.TopologySpec{Type: topology} }
}

func withRecordedTopology(topology string) func(*v1alpha1.Instance) {
	return func(in *v1alpha1.Instance) { in.Status.Topology = &v1alpha1.TopologyStatus{Type: topology} }
}

func reconcileOnce(t *testing.T, r *ProviderReconciler) (*v1alpha1.Instance, reconcile.Result) {
	t.Helper()
	key := client.ObjectKey{Namespace: "team-a", Name: "orders"}
	res, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
	require.NoError(t, err)
	got := &v1alpha1.Instance{}
	require.NoError(t, r.Get(t.Context(), key, got))
	return got, res
}

// TestReconcile_RecordsTheTopologyBeforeTheFirstSync checks that the first
// pass records the topology the Instance resolves to and requeues without
// calling Sync, and that Sync, on the next pass, is handed that topology.
func TestReconcile_RecordsTheTopologyBeforeTheFirstSync(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		defaultTopology string
		mutate          func(*v1alpha1.Instance)
		want            string
	}{
		{name: "the default topology", defaultTopology: "replicaSet", want: "replicaSet"},
		{name: "the spec's topology", defaultTopology: "replicaSet", mutate: withSpecTopology("sharded"), want: "sharded"},
		{name: "nothing resolves, nothing is recorded"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var handed []string
			p := &readyTestProvider{status: controller.Ready(), sync: func(c *controller.Context) {
				handed = append(handed, c.Instance().GetTopologyType())
			}}
			r := newReadyTestReconciler(p, topologyProviderObject(tc.defaultTopology), readyTestInstance(tc.mutate))

			got, res := reconcileOnce(t, r)
			if tc.want == "" {
				assert.Nil(t, got.Status.Topology)
				assert.Equal(t, 1, p.syncs, "with nothing to record, Sync runs at once")
				return
			}
			require.NotNil(t, got.Status.Topology)
			assert.Equal(t, tc.want, got.Status.Topology.Type)
			assert.Zero(t, p.syncs, "Sync must not run before the topology is recorded")
			assert.Positive(t, res.RequeueAfter, "the pass that records the topology requeues")

			got, _ = reconcileOnce(t, r)
			assert.Equal(t, 1, p.syncs)
			assert.Equal(t, []string{tc.want}, handed, "Sync is handed the recorded topology")
			assert.Equal(t, tc.want, got.Status.Topology.Type)
			if tc.mutate == nil {
				assert.Nil(t, got.Spec.Topology, "the stored spec is not filled in")
			}
		})
	}
}

// TestReconcile_TopologyNotRecorded checks that an Instance CRD that drops
// status.topology stalls the Instance with a reason that says so, instead of
// recording it again on every pass without ever calling Sync.
func TestReconcile_TopologyNotRecorded(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	writes := 0
	c := readyTestClient(topologyProviderObject("replicaSet"), readyTestInstance(nil)).WithInterceptorFuncs(interceptor.Funcs{
		SubResourceApply: func(ctx context.Context, c client.Client, subResource string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			// An Instance CRD older than the field prunes it.
			if u, ok := obj.(interface{ UnstructuredContent() map[string]any }); ok {
				unstructured.RemoveNestedField(u.UnstructuredContent(), "status", "topology")
			}
			writes++
			return c.SubResource(subResource).Apply(ctx, obj, opts...)
		},
	}).Build()
	r := &ProviderReconciler{provider: p, Client: c}

	got, res := reconcileOnce(t, r)
	assert.Zero(t, p.syncs, "Sync must not run while the topology cannot be recorded")
	assert.Nil(t, got.Status.Topology)
	ready := requireReady(t, got, metav1.ConditionFalse, v1alpha1.ReasonTopologyNotRecorded)
	assert.Contains(t, ready.Message, "upgrade OpenEverest")
	assert.True(t, meta.IsStatusConditionTrue(got.Status.Conditions, v1alpha1.ConditionStalled))
	assert.Equal(t, topologyRecordRecheck, res.RequeueAfter)

	_, res = reconcileOnce(t, r)
	assert.Zero(t, p.syncs)
	assert.Equal(t, topologyRecordRecheck, res.RequeueAfter)
	written := writes
	again, _ := reconcileOnce(t, r)
	assert.Equal(t, got.Status.Conditions, again.Status.Conditions, "the stall does not come and go")
	assert.Equal(t, written+1, writes, "each pass tries to record the topology once")
}

// TestReconcile_TopologyChangeIsRejected checks that a generation whose
// topology differs from the recorded one is rejected as a whole: the
// provider is not called, and the condition names the recorded topology and
// the fix. A generation that was synced before is no exception.
func TestReconcile_TopologyChangeIsRejected(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	in := readyTestInstance(func(in *v1alpha1.Instance) {
		withSpecTopology("replicaSet")(in)
		withRecordedTopology("sharded")(in)
		in.Status.Conditions = []metav1.Condition{{
			Type: v1alpha1.ConditionSynced, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonSynced,
			ObservedGeneration: in.Generation, LastTransitionTime: metav1.Now(),
		}}
	})
	r := newReadyTestReconciler(p, topologyProviderObject("replicaSet"), in)

	got, _ := reconcileOnce(t, r)

	assert.Zero(t, p.syncs, "Sync must not run")
	assert.Zero(t, p.statuses, "Status must not run")
	assert.Zero(t, p.calls, "Validate must not run")
	ready := requireReady(t, got, metav1.ConditionFalse, v1alpha1.ReasonValidationFailed)
	const refused = `spec.topology.type: Forbidden: cannot be changed from "sharded" to "replicaSet": ` +
		`the instance's topology is "sharded", and the provider does not support changing the topology of an instance; ` +
		`set it back to "sharded", or leave it unset`
	assert.Equal(t, refused, ready.Message)
	assert.True(t, meta.IsStatusConditionTrue(got.Status.Conditions, v1alpha1.ConditionStalled))
	assert.Equal(t, "sharded", got.Status.Topology.Type, "the recorded topology stays")
}

// TestReconcile_RemovedTopologyKeepsTheRecordedOne checks that an Instance
// whose spec no longer sets a type keeps running the recorded topology,
// although the Provider's default is another one.
func TestReconcile_RemovedTopologyKeepsTheRecordedOne(t *testing.T) {
	t.Parallel()
	var handed string
	p := &readyTestProvider{status: controller.Ready(), sync: func(c *controller.Context) {
		handed = c.Instance().GetTopologyType()
	}}
	r := newReadyTestReconciler(p, topologyProviderObject("replicaSet"), readyTestInstance(withRecordedTopology("sharded")))

	got, _ := reconcileOnce(t, r)

	assert.Equal(t, 1, p.syncs)
	assert.Equal(t, "sharded", handed)
	assert.Equal(t, "sharded", got.Status.Topology.Type)
	requireReady(t, got, metav1.ConditionTrue, v1alpha1.ReasonReady)
}

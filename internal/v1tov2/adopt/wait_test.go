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

package adopt

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// settledCluster is the state of an adopted database whose roll is over.
type settledCluster struct {
	instanceGeneration, readyGeneration int64
	ready                               string
	crState                             string
	crGeneration, crObserved            int64
	sts                                 appsv1.StatefulSetStatus
	stsGeneration                       int64
	dep                                 *appsv1.DeploymentStatus
	// unlabelled is the status of a StatefulSet without labels that the
	// cluster controls, if any.
	unlabelled *appsv1.StatefulSetStatus
}

func settled() settledCluster {
	return settledCluster{
		instanceGeneration: 2, readyGeneration: 2, ready: "True",
		crState: crReady, crGeneration: 3, crObserved: 3,
		sts:           appsv1.StatefulSetStatus{ObservedGeneration: 4, Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 3},
		stsGeneration: 4,
	}
}

func (s settledCluster) apply(t *testing.T, c client.Client) {
	t.Helper()
	ctx := t.Context()
	in, err := kube.Get(ctx, c, InstanceGVK(), testNS, "orders")
	require.NoError(t, err)
	in.SetGeneration(s.instanceGeneration)
	in.Object["status"] = map[string]any{"conditions": []any{map[string]any{
		"type": "Ready", "status": s.ready, "reason": "Ready", "observedGeneration": s.readyGeneration,
		"lastTransitionTime": "2026-12-14T18:00:00Z",
	}}}
	require.NoError(t, c.Update(ctx, in))

	cr, err := kube.Get(ctx, c, psmdbGVK, testNS, "orders")
	require.NoError(t, err)
	cr.SetGeneration(s.crGeneration)
	require.NoError(t, unstructured.SetNestedField(cr.Object, s.crState, "status", "state"))
	require.NoError(t, unstructured.SetNestedField(cr.Object, s.crObserved, "status", "observedGeneration"))
	require.NoError(t, c.Update(ctx, cr))

	labels := map[string]string{"app.kubernetes.io/instance": "orders"}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "orders-rs0", Labels: labels, Generation: s.stsGeneration},
		Spec:       appsv1.StatefulSetSpec{Replicas: new(int32(3))},
		Status:     s.sts,
	}
	require.NoError(t, c.Create(ctx, sts))
	if s.unlabelled != nil {
		// As the PXC operator makes them: no labels, controlled by the cluster.
		sts := &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testNS, Name: "orders-pxc", Generation: 1,
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: psmdbGVK.GroupVersion().String(), Kind: psmdbGVK.Kind, Name: "orders", UID: cr.GetUID(), Controller: new(true),
				}},
			},
			Spec:   appsv1.StatefulSetSpec{Replicas: new(int32(1))},
			Status: *s.unlabelled,
		}
		require.NoError(t, c.Create(ctx, sts))
	}
	// Another database's StatefulSet, rolling, doesn't count.
	other := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "other-pxc", Generation: 1},
		Spec:       appsv1.StatefulSetSpec{Replicas: new(int32(1))},
	}
	require.NoError(t, c.Create(ctx, other))
	if s.dep != nil {
		dep := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "orders-mongos", Labels: labels, Generation: 1},
			Spec:       appsv1.DeploymentSpec{Replicas: new(int32(2))},
			Status:     *s.dep,
		}
		require.NoError(t, c.Create(ctx, dep))
	}
}

func TestWaitReadyWaitsForTheRoll(t *testing.T) {
	t.Parallel()

	rolledOut := appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2}
	rolledOne := appsv1.StatefulSetStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1}
	testCases := []struct {
		name    string
		mutate  func(s *settledCluster)
		settled bool
	}{
		{name: "settled", mutate: func(*settledCluster) {}, settled: true},
		{name: "settled with a Deployment", mutate: func(s *settledCluster) { s.dep = &rolledOut }, settled: true},
		{name: "Instance not Ready", mutate: func(s *settledCluster) { s.ready = "False" }},
		{name: "Instance Ready for an earlier generation", mutate: func(s *settledCluster) { s.readyGeneration = 1 }},
		{name: "cluster not ready", mutate: func(s *settledCluster) { s.crState = "initializing" }},
		{name: "cluster's generation not observed", mutate: func(s *settledCluster) { s.crObserved = 2 }},
		{name: "StatefulSet rolling", mutate: func(s *settledCluster) { s.sts.UpdatedReplicas = 2 }},
		{name: "StatefulSet replica not ready", mutate: func(s *settledCluster) { s.sts.ReadyReplicas = 2 }},
		{name: "StatefulSet's generation not observed", mutate: func(s *settledCluster) { s.sts.ObservedGeneration = 3 }},
		{name: "settled with an unlabelled StatefulSet", mutate: func(s *settledCluster) { s.unlabelled = &rolledOne }, settled: true},
		{name: "unlabelled StatefulSet rolling", mutate: func(s *settledCluster) {
			sts := rolledOne
			sts.ReadyReplicas = 0
			s.unlabelled = &sts
		}},
		{name: "Deployment rolling", mutate: func(s *settledCluster) {
			dep := rolledOut
			dep.UpdatedReplicas = 1
			s.dep = &dep
		}},
		{name: "Deployment with an old replica", mutate: func(s *settledCluster) {
			dep := rolledOut
			dep.Replicas = 3
			s.dep = &dep
		}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			c := adoptionCluster(t, d)
			sc, _ := newContext(t, c)
			require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot, StepCreateInstance, StepHandover))
			s := settled()
			tc.mutate(&s)
			s.apply(t, c)

			a := &adoption{db: d, opts: testOptions(), res: &Result{}}
			a.opts.Timeout = 300 * time.Millisecond
			err := a.waitReady(t.Context(), sc)
			if tc.settled {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "timed out")
		})
	}
}

func TestSnapshotRefusesAClusterItFindsNothingOf(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		drop func(o client.Object) bool
		err  string
	}{
		{
			name: "no PVC",
			drop: func(o client.Object) bool { _, ok := o.(*corev1.PersistentVolumeClaim); return ok },
			err:  "found no PVC of db-a/orders labelled map[app.kubernetes.io/instance:orders]",
		},
		{
			name: "no pod",
			drop: func(o client.Object) bool { _, ok := o.(*corev1.Pod); return ok },
			err:  "found no pod of db-a/orders labelled map[app.kubernetes.io/instance:orders], while the plan counts 1",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			objs := slices.DeleteFunc(adoptionClusterObjects(d), tc.drop)
			c := v1test.NewClient(t, nil, objs...)
			sc, _ := newContext(t, c)

			err := runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot, StepCreateInstance)
			require.ErrorContains(t, err, tc.err)
			assert.False(t, instanceExistsIn(t, c), "adoption stops before the point of no return")
		})
	}
}

func instanceExistsIn(t *testing.T, c client.Client) bool {
	t.Helper()
	_, err := kube.Get(t.Context(), c, InstanceGVK(), testNS, "orders")
	return err == nil
}

func TestShorten(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "short", shorten("short", 10))
	assert.Equal(t, "abcde…", shorten("abcdefgh", 5))
	assert.Equal(t, "ab…", shorten("abé", 3), "cuts before a rune, not in it")
}

// TestWaitReadyRemovesLeftovers checks the wait removes the v1 fields the
// provider's apply left, as when it applies under another field manager:
// once the provider has applied the Instance's generation, never before,
// once per database, with a note; and it waits for the cluster to settle
// again after.
func TestWaitReadyRemovesLeftovers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		synced string
		// stale is how many generations the Synced condition lags.
		stale   int64
		already bool
		removed bool
	}{
		{name: "the provider applied", synced: "True", removed: true},
		{name: "the provider didn't apply yet", synced: "False"},
		{name: "the provider applied an earlier generation", synced: "True", stale: 1},
		{name: "removed once already", synced: "True", already: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			instanceReads := 0
			c := interceptor.NewClient(adoptionCluster(t, d), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if u, ok := obj.(*unstructured.Unstructured); ok && u.GroupVersionKind() == InstanceGVK() {
						instanceReads++
					}
					return c.Get(ctx, key, obj, opts...)
				},
			})
			sc, out := newContext(t, c)
			require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot, StepCreateInstance, StepHandover))
			if tc.already {
				require.NoError(t, updateDatabase(t.Context(), sc, d, func(dp *state.DatabaseProgress, _ *state.Progress) {
					dp.LeftoversRemoved = true
				}))
			}
			settled().apply(t, c)
			in, err := kube.Get(t.Context(), c, InstanceGVK(), testNS, "orders")
			require.NoError(t, err)
			conds, _, _ := unstructured.NestedSlice(in.Object, "status", "conditions")
			conds = append(conds, map[string]any{
				"type": "Synced", "status": tc.synced, "reason": "Synced", "observedGeneration": in.GetGeneration() - tc.stale,
				"lastTransitionTime": "2026-12-14T18:00:00Z",
			})
			require.NoError(t, unstructured.SetNestedSlice(in.Object, conds, "status", "conditions"))
			require.NoError(t, c.Update(t.Context(), in))

			res := &Result{}
			a := &adoption{db: d, opts: testOptions(), res: res}
			a.opts.Timeout = time.Second
			instanceReads = 0
			require.NoError(t, a.waitReady(t.Context(), sc))

			cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
			require.NoError(t, err)
			_, hasStorages, _ := unstructured.NestedMap(cr.Object, "spec", "backup", "storages")
			enabled, _, _ := unstructured.NestedBool(cr.Object, "spec", "pmm", "enabled")
			p, err := sc.Progress.Load(t.Context())
			require.NoError(t, err)
			if !tc.removed {
				assert.True(t, hasStorages, "left to the provider's apply")
				assert.True(t, enabled, "left to the provider's apply")
				assert.Empty(t, res.Notes)
				assert.Equal(t, a.opts.StablePolls, instanceReads, "settled from the first poll")
				return
			}
			assert.False(t, hasStorages, "v1's storages are removed")
			assert.False(t, enabled, "PMM is off")
			want := "PerconaServerMongoDB db-a/orders: /spec/backup/storages outlived the provider's apply " +
				"(field manager provider-percona-server-mongodb); adopt removed it, and the pods rolled once more"
			assert.Contains(t, res.Notes, want, "the report and status show the second roll")
			assert.Contains(t, out.String(), "warning: "+want)
			assert.True(t, p.Database(testNS, "orders").LeftoversRemoved, "recorded, so that a resume doesn't remove them again")
			assert.Equal(t, a.opts.StablePolls+1, instanceReads, "the poll that removes them doesn't count towards the settled ones")
		})
	}
}

// TestRemoveLeftoversSkipsTheProvidersFields: a field the provider's field
// manager owns is the provider's to render, as PSMDB's disabled schedules,
// whatever the plan predicted.
func TestRemoveLeftoversSkipsTheProvidersFields(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	in := syncedInstance(t)
	cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
	require.NoError(t, err)
	cr.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager: "provider-percona-server-mongodb", Operation: metav1.ManagedFieldsOperationApply, APIVersion: "psmdb.percona.com/v1",
		FieldsType: "FieldsV1", FieldsV1: metav1.NewFieldsV1(`{"f:spec":{"f:backup":{"f:storages":{"f:s3-main":{"f:type":{}}},"f:pitr":{"f:enabled":{}}}}}`),
	}})
	a := &adoption{db: d, opts: testOptions(), res: &Result{}}

	removed, err := a.removeLeftovers(t.Context(), sc, in, cr)
	require.NoError(t, err)
	assert.True(t, removed, "PMM, which the provider doesn't own, goes")
	cr, err = kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
	require.NoError(t, err)
	_, has, _ := unstructured.NestedMap(cr.Object, "spec", "backup", "storages")
	assert.True(t, has, "the provider renders the storages")
	_, has, _ = unstructured.NestedMap(cr.Object, "spec", "backup", "pitr")
	assert.True(t, has, "the provider renders the PITR")
	enabled, _, _ := unstructured.NestedBool(cr.Object, "spec", "pmm", "enabled")
	assert.False(t, enabled)
	assert.Len(t, a.res.Notes, 1)
}

// TestRemoveLeftoversGuardsTheCluster: the removal is a patch of the
// cluster as read, which fails, to be read again, once it changed.
func TestRemoveLeftoversGuardsTheCluster(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	stale, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
	require.NoError(t, err)
	cur := stale.DeepCopy()
	cur.SetLabels(map[string]string{"changed": "yes"})
	require.NoError(t, c.Update(t.Context(), cur))
	a := &adoption{db: d, opts: testOptions(), res: &Result{}}

	// The API server answers Invalid, which waits for the next poll; the
	// fake client, a plain error, which the wait retries as well.
	removed, err := a.removeLeftovers(t.Context(), sc, syncedInstance(t), stale)
	if err != nil {
		require.ErrorContains(t, err, "testing value /metadata/resourceVersion failed")
	}
	assert.False(t, removed)
	cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
	require.NoError(t, err)
	_, has, _ := unstructured.NestedMap(cr.Object, "spec", "backup", "storages")
	assert.True(t, has, "nothing removed from a cluster that changed since it was read")
	p, err := sc.Progress.Load(t.Context())
	require.NoError(t, err)
	if dp := p.Database(testNS, "orders"); dp != nil {
		assert.False(t, dp.LeftoversRemoved)
	}
}

// syncedInstance returns an Instance the provider applied.
func syncedInstance(t *testing.T) *unstructured.Unstructured {
	t.Helper()
	in := &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"conditions": []any{map[string]any{
		"type": "Synced", "status": "True", "reason": "Synced", "observedGeneration": int64(1), "lastTransitionTime": "2026-12-14T18:00:00Z",
	}}}}}
	in.SetGeneration(1)
	return in
}

// TestWaitReadyFailsOnARejectedApply: the API server refusing the
// provider's apply of the cluster as invalid fails the wait after the
// grace period, with the server's message and what to do, rather than at
// the timeout.
func TestWaitReadyFailsOnARejectedApply(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot, StepCreateInstance, StepHandover))
	const msg = `PerconaServerMongoDB.psmdb.percona.com "orders" is invalid: [spec.pmm.image: Required value]`
	setInstanceStatus(t, c, "orders", map[string]any{"conditions": []any{map[string]any{
		"type": "Ready", "status": "False", "reason": "ReconcileError", "message": msg, "lastTransitionTime": "2026-12-14T18:00:00Z",
	}}})
	a := &adoption{db: d, opts: testOptions(), res: &Result{}}
	a.opts.Timeout = time.Minute

	start := time.Now()
	err := a.waitReady(t.Context(), sc)
	require.ErrorIs(t, err, errApplyRejected)
	require.ErrorContains(t, err, msg)
	require.ErrorContains(t, err, "Next: the API server names the field it refuses")
	assert.Less(t, time.Since(start), 10*time.Second, "fails after the grace period, not at the timeout")
}

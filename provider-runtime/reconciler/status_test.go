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
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	"github.com/openeverest/openeverest/api/v2/contract"
	contractsummary "github.com/openeverest/openeverest/api/v2/contract/summary"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	"github.com/openeverest/openeverest/provider-runtime/v2/summary"
)

// readyTestProvider is a provider that does what the test tells it to.
type readyTestProvider struct {
	validateErrs field.ErrorList
	status       controller.Status
	// calls counts the calls of Validate.
	calls    int
	statuses int

	// sync runs inside Sync, before syncErr is returned.
	sync      func(*controller.Context)
	syncErr   error
	statusErr error
	// cleanup runs inside Cleanup, before cleanupErr is returned.
	cleanup    func(*controller.Context)
	cleanupErr error
	syncs      int
}

func (p *readyTestProvider) Name() string                       { return "test-provider" }
func (p *readyTestProvider) Types() func(*runtime.Scheme) error { return nil }

func (p *readyTestProvider) Cleanup(c *controller.Context) error {
	if p.cleanup != nil {
		p.cleanup(c)
	}

	return p.cleanupErr
}

func (p *readyTestProvider) Sync(c *controller.Context) error {
	p.syncs++
	if p.sync != nil {
		p.sync(c)
	}

	return p.syncErr
}

func (p *readyTestProvider) Validate(controller.ValidationInput) controller.ValidationResult {
	p.calls++
	return controller.ValidationResult{Errors: p.validateErrs}
}

func (p *readyTestProvider) Status(*controller.Context) (controller.Status, error) {
	p.statuses++
	return p.status, p.statusErr
}

func readyTestInstance(mutate func(*oecorev1.Instance)) *oecorev1.Instance {
	in := &oecorev1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "orders",
			Namespace:  "team-a",
			Generation: 2,
			Labels:     map[string]string{contract.ProviderLabel: "test-provider"},
			Finalizers: []string{instanceFinalizer.name()},
		},
		Spec: oecorev1.InstanceSpec{ProviderRef: common.ObjectRef{Name: "test-provider"}},
	}
	if mutate != nil {
		mutate(in)
	}
	return in
}

func readyTestProviderObject() *oecorev1.Provider {
	return &oecorev1.Provider{ObjectMeta: metav1.ObjectMeta{Name: "test-provider"}}
}

// readyTestClient returns a client that holds the objects and has the field
// indexes a backup provider's reconciler relies on.
func readyTestClient(objs ...client.Object) *fake.ClientBuilder {
	scheme := newTestScheme()
	_ = corev1.AddToScheme(scheme)
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&oecorev1.Instance{}).
		WithIndex(&backupv1.Backup{}, controller.IndexBackupInstanceName, func(obj client.Object) []string {
			b, ok := obj.(*backupv1.Backup)
			if !ok || b.Spec.Origin.InstanceRef == nil {
				return nil
			}
			return []string{b.Spec.Origin.InstanceRef.Name}
		}).
		WithIndex(&backupv1.Restore{}, controller.IndexRestoreInstanceName, func(obj client.Object) []string {
			rs, ok := obj.(*backupv1.Restore)
			if !ok || rs.Spec.InstanceRef.Name == "" {
				return nil
			}
			return []string{rs.Spec.InstanceRef.Name}
		})
}

func newReadyTestReconciler(p providerAdapter, objs ...client.Object) *ProviderReconciler {
	c := readyTestClient(objs...).WithInterceptorFuncs(interceptor.Funcs{SubResourceApply: dryRunApplies(nil)}).Build()
	return &ProviderReconciler{provider: p, Client: c}
}

// dryRunApplies returns a SubResourceApply interceptor under which the fake
// client honours DryRunAll on a status apply, as the API server does: the
// fake client writes it. seen, if not nil, is handed every apply first, dry
// run or not, and may change it, as an Instance CRD that prunes fields does.
func dryRunApplies(seen func(obj runtime.ApplyConfiguration)) func(
	context.Context, client.Client, string, runtime.ApplyConfiguration, ...client.SubResourceApplyOption,
) error {
	return func(ctx context.Context, c client.Client, subResource string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
		if seen != nil {
			seen(obj)
		}
		applyOpts := &client.SubResourceApplyOptions{}
		applyOpts.ApplyOpts(opts)
		if slices.Contains(applyOpts.DryRun, metav1.DryRunAll) {
			return nil
		}
		return c.SubResource(subResource).Apply(ctx, obj, opts...)
	}
}

// isDryRun reports whether an apply is a dry run.
func isDryRun(opts []client.SubResourceApplyOption) bool {
	applyOpts := &client.SubResourceApplyOptions{}
	applyOpts.ApplyOpts(opts)
	return slices.Contains(applyOpts.DryRun, metav1.DryRunAll)
}

func reconcileAndGet(t *testing.T, r *ProviderReconciler) (*oecorev1.Instance, error) {
	t.Helper()
	key := client.ObjectKey{Namespace: "team-a", Name: "orders"}
	_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key})
	got := &oecorev1.Instance{}
	require.NoError(t, r.Get(t.Context(), key, got))
	return got, err
}

func requireReady(t *testing.T, in *oecorev1.Instance, status metav1.ConditionStatus, reason string) *metav1.Condition {
	t.Helper()
	c := meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionReady)
	require.NotNil(t, c, "Ready condition missing")
	assert.Equal(t, status, c.Status)
	assert.Equal(t, reason, c.Reason)
	assert.Equal(t, in.Generation, in.Status.ObservedGeneration)
	return c
}

func requireCondition(t *testing.T, in *oecorev1.Instance, condType string, status metav1.ConditionStatus, reason string) *metav1.Condition {
	t.Helper()
	c := meta.FindStatusCondition(in.Status.Conditions, condType)
	require.NotNil(t, c, "%s condition missing", condType)
	assert.Equal(t, status, c.Status, condType)
	assert.Equal(t, reason, c.Reason, condType)
	return c
}

func TestReconcile_StoppedConditionLifecycle(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		previously  bool
		wantPresent bool
	}{
		{name: "running instance never asked to stop"},
		{
			name:        "running instance previously stopped",
			previously:  true,
			wantPresent: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := readyTestInstance(func(in *oecorev1.Instance) {
				if tc.previously {
					in.Status.Conditions = []metav1.Condition{{
						Type:   oecorev1.ConditionStopped,
						Status: metav1.ConditionTrue,
						Reason: oecorev1.ReasonRequested,
					}}
				}
			})
			p := &readyTestProvider{status: controller.Ready()}
			r := newReadyTestReconciler(p, readyTestProviderObject(), in)

			got, err := reconcileAndGet(t, r)
			require.NoError(t, err)

			stopped := meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionStopped)
			if !tc.wantPresent {
				assert.Nil(t, stopped)
				return
			}
			require.NotNil(t, stopped)
			assert.Equal(t, metav1.ConditionFalse, stopped.Status)
			assert.Equal(t, oecorev1.ReasonRunning, stopped.Reason)
		})
	}
}

// statusTest drives a reconciler whose clock the test moves, and records what
// the reconciler asks for besides its result: status writes, and requeues it
// schedules itself because the pass ends in an error.
type statusTest struct {
	t        *testing.T
	r        *ProviderReconciler
	now      time.Time
	writes   int
	requeued []time.Duration
}

func newStatusTest(t *testing.T, p providerAdapter, objs ...client.Object) *statusTest {
	t.Helper()
	st := &statusTest{t: t, now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	c := readyTestClient(objs...).WithInterceptorFuncs(interceptor.Funcs{
		SubResourceApply: func(ctx context.Context, c client.Client, subResource string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			st.writes++
			return c.SubResource(subResource).Apply(ctx, obj, opts...)
		},
	}).Build()
	st.r = &ProviderReconciler{provider: p, Client: c, clock: func() time.Time { return st.now }}
	var record requeuer = func(_ reconcile.Request, after time.Duration) { st.requeued = append(st.requeued, after) }
	st.r.requeue.Store(&record)

	return st
}

func (st *statusTest) key() client.ObjectKey {
	return client.ObjectKey{Namespace: "team-a", Name: "orders"}
}

// reconcile runs one pass and returns the Instance as stored afterwards.
func (st *statusTest) reconcile() (*oecorev1.Instance, reconcile.Result, error) {
	st.t.Helper()
	res, err := st.r.Reconcile(st.t.Context(), reconcile.Request{NamespacedName: st.key()})
	got := &oecorev1.Instance{}
	require.NoError(st.t, st.r.Get(st.t.Context(), st.key(), got))

	return got, res, err
}

// pass runs one pass that must not fail.
func (st *statusTest) pass() (*oecorev1.Instance, reconcile.Result) {
	st.t.Helper()
	got, res, err := st.reconcile()
	require.NoError(st.t, err)

	return got, res
}

func (st *statusTest) advance(d time.Duration) { st.now = st.now.Add(d) }

// editSpec stands for a change to the Instance's spec: a new generation.
func (st *statusTest) editSpec() {
	st.t.Helper()
	stored := &oecorev1.Instance{}
	require.NoError(st.t, st.r.Get(st.t.Context(), st.key(), stored))
	generation := stored.Generation + 1
	stored.Generation = generation
	require.NoError(st.t, st.r.Update(st.t.Context(), stored))
	require.NoError(st.t, st.r.Get(st.t.Context(), st.key(), stored))
	require.Equal(st.t, generation, stored.Generation)
}

// lastRequeue returns the requeue the reconciler scheduled itself in the
// last pass, and forgets it.
func (st *statusTest) lastRequeue() time.Duration {
	st.t.Helper()
	require.NotEmpty(st.t, st.requeued, "no requeue was scheduled")
	last := st.requeued[len(st.requeued)-1]
	st.requeued = nil

	return last
}

// wantStatus is what a pass must leave on the Instance.
type wantStatus struct {
	phase       oecorev1.InstancePhase
	available   metav1.ConditionStatus
	ready       metav1.ConditionStatus
	reason      string
	message     string
	reconciling bool
	stalled     bool
	attention   bool
}

func requireStatus(t *testing.T, in *oecorev1.Instance, w wantStatus) {
	t.Helper()
	status := func(b bool) metav1.ConditionStatus {
		if b {
			return metav1.ConditionTrue
		}
		return metav1.ConditionFalse
	}
	assert.Equal(t, w.phase, in.Status.Phase, "phase")
	assert.Equal(t, in.Generation, in.Status.ObservedGeneration, "status.observedGeneration")
	for _, condType := range []string{
		oecorev1.ConditionAvailable, oecorev1.ConditionReady, oecorev1.ConditionReconciling,
		oecorev1.ConditionStalled, oecorev1.ConditionNeedsAttention,
	} {
		c := meta.FindStatusCondition(in.Status.Conditions, condType)
		require.NotNil(t, c, "%s condition missing", condType)
		assert.Equal(t, in.Generation, c.ObservedGeneration, "%s must carry the generation it describes", condType)
	}
	assert.Equal(t, w.available, meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionAvailable).Status, "Available")
	ready := meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionReady)
	assert.Equal(t, w.ready, ready.Status, "Ready")
	assert.Equal(t, w.reason, ready.Reason, "the status word")
	if w.message != "" {
		assert.Equal(t, w.message, ready.Message, "Ready's message")
	}
	assert.Equal(t, status(w.reconciling), meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionReconciling).Status, "Reconciling")
	assert.Equal(t, status(w.stalled), meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionStalled).Status, "Stalled")
	assert.Equal(t, status(w.attention), meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionNeedsAttention).Status, "NeedsAttention")
	if w.ready != metav1.ConditionTrue {
		assert.NotEqual(t, w.reconciling, w.stalled, "exactly one of Reconciling and Stalled while not Ready")
	}
}

const (
	testPending     = oecorev1.InstancePhasePending
	testProvisioned = oecorev1.InstancePhaseProvisioned
)

func TestReconcile_FirstPassWritesNoStatus(t *testing.T) {
	t.Parallel()
	in := readyTestInstance(func(in *oecorev1.Instance) {
		in.Labels = nil
		in.Finalizers = nil
	})
	st := newStatusTest(t, &readyTestProvider{status: controller.Ready()}, readyTestProviderObject(), in)

	got, res := st.pass()

	assert.Equal(t, []string{instanceFinalizer.name()}, got.Finalizers)
	assert.Zero(t, st.writes, "the status default says in progress until the next pass writes")
	assert.Empty(t, got.Status.Conditions)
	assert.True(t, res.Requeue) //nolint:staticcheck // the pass that follows is immediate
}

//nolint:tparallel // the subtests continue one story, in order
func TestReconcile_StatusReturns(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Progressing("Waiting for the replica set to initialise")}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

	got, res := st.pass()
	requireStatus(t, got, wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonCreating, message: "Waiting for the replica set to initialise",
		reconciling: true,
	})
	requireCondition(t, got, oecorev1.ConditionAvailable, metav1.ConditionFalse, oecorev1.ReasonNotCreated)
	requireCondition(t, got, oecorev1.ConditionReferencesResolved, metav1.ConditionTrue, oecorev1.ReasonResolved)
	requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionTrue, oecorev1.ReasonSynced)
	requireCondition(t, got, oecorev1.ConditionEngineHealthy, metav1.ConditionTrue, oecorev1.ReasonHealthy)
	assert.Equal(t, summary.DefaultProgressDeadline, res.RequeueAfter, "the unnamed wait is looked at again when its deadline passes")

	st.advance(time.Minute)
	p.status = controller.Ready()
	got, res = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue,
		ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
	})
	assert.Zero(t, res.RequeueAfter, "nothing is due")
	assert.Equal(t, 2, st.writes)

	t.Run("nothing is written when nothing changed", func(t *testing.T) {
		for range 3 {
			st.advance(time.Minute)
			st.pass()
		}
		assert.Equal(t, 2, st.writes)
	})
}

// Providers that still call the helpers that named a phase report nothing
// about availability. They must get what those phases meant, and no outage
// that they cannot see.
func TestReconcile_DeprecatedHelpers(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Provisioning("Cluster is being created")} //nolint:staticcheck // the deprecated helper is what is tested
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

	got, _ := st.pass()
	requireStatus(t, got, wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonCreating, message: "Cluster is being created", reconciling: true,
	})

	p.status = controller.Ready()
	got, _ = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
	})

	p.status = controller.Updating("Rolling out the change") //nolint:staticcheck // the deprecated helper is what is tested
	got, _ = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionUnknown,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonApplyingChanges, message: "Rolling out the change", reconciling: true,
	})
	requireCondition(t, got, oecorev1.ConditionAvailable, metav1.ConditionUnknown, oecorev1.ReasonNotReported)

	p.status = controller.Failed("replica set has no primary")
	got, res := st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionUnknown,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonEngineError, message: "replica set has no primary",
		reconciling: true, attention: true,
	})
	requireCondition(t, got, oecorev1.ConditionEngineHealthy, metav1.ConditionFalse, oecorev1.ReasonEngineError)
	assert.Equal(t, summary.DefaultProblemDeadline, res.RequeueAfter)

	st.advance(summary.DefaultProblemDeadline)
	got, res = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionUnknown,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonEngineError, stalled: true, attention: true,
	})
	assert.Zero(t, res.RequeueAfter)

	p.status = controller.Ready()
	got, _ = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
	})
}

func TestReconcile_MissingReferentStallsAtTheDeadline(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	in := readyTestInstance(func(in *oecorev1.Instance) {
		in.Spec.UserSecretRef = &common.SecretRef{Name: "orders-users"}
	})
	st := newStatusTest(t, p, readyTestProviderObject(), in)
	waiting := wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonUserSecretNotFound,
		message:     "secret orders-users named by spec.userSecretRef not found in team-a",
		reconciling: true, attention: true,
	}

	got, res := st.pass()
	requireStatus(t, got, waiting)
	requireCondition(t, got, oecorev1.ConditionReferencesResolved, metav1.ConditionFalse, oecorev1.ReasonUserSecretNotFound)
	assert.Equal(t, summary.DefaultProblemDeadline, res.RequeueAfter, "no event comes when the deadline passes")
	assert.Zero(t, p.syncs, "the provider is not called")

	st.advance(summary.DefaultProblemDeadline - time.Second)
	got, res = st.pass()
	requireStatus(t, got, waiting)
	assert.Equal(t, time.Second, res.RequeueAfter)
	assert.Equal(t, 1, st.writes, "nothing changed in between")

	st.advance(time.Second)
	got, res = st.pass()
	stalled := waiting
	stalled.reconciling, stalled.stalled = false, true
	requireStatus(t, got, stalled)
	assert.Zero(t, res.RequeueAfter)

	// A change to the spec reads as in progress even if it does not help:
	// the deadline starts again with the new generation.
	st.advance(time.Hour)
	st.editSpec()
	got, res = st.pass()
	requireStatus(t, got, waiting)
	assert.Equal(t, summary.DefaultProblemDeadline, res.RequeueAfter)
	st.advance(summary.DefaultProblemDeadline)
	got, _ = st.pass()
	requireStatus(t, got, stalled)

	// The Secret arrives late. The Instance is created from scratch, with
	// the whole progress deadline ahead of it.
	require.NoError(t, st.r.Create(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "orders-users", Namespace: "team-a"}}))
	p.status = controller.Progressing("Cluster is being created")
	st.advance(time.Hour)
	got, res = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonCreating, reconciling: true,
	})
	requireCondition(t, got, oecorev1.ConditionReferencesResolved, metav1.ConditionTrue, oecorev1.ReasonResolved)
	assert.Equal(t, summary.DefaultProgressDeadline, res.RequeueAfter)
}

func TestReconcile_InvalidReference(t *testing.T) {
	t.Parallel()
	p := &referenceTestProvider{referenceErrs: field.ErrorList{field.Invalid(
		field.NewPath("spec", "userSecretRef", "name"), "orders-users", `missing "MONGODB_BACKUP_USER"`,
	)}}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

	got, res := st.pass()

	requireStatus(t, got, wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonInvalidReference, reconciling: true, attention: true,
	})
	requireCondition(t, got, oecorev1.ConditionReferencesResolved, metav1.ConditionFalse, oecorev1.ReasonInvalidReference)
	assert.Equal(t, referenceRecheck, res.RequeueAfter)
	assert.Zero(t, p.syncCalls)
}

// An Instance named like an object created outside it, such as a cluster of
// the same name, must not take that object over: Sync stops at it, and the
// Instance names it until it is handed over.
func TestReconcile_ResourceNotControlled(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	p.sync = func(c *controller.Context) {
		p.syncErr = c.Apply(&corev1.ConfigMap{ObjectMeta: c.ObjectMeta(c.Name()), Data: map[string]string{"owner": "instance"}})
	}
	in := readyTestInstance(func(in *oecorev1.Instance) { in.UID = "orders-uid" })
	cluster := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "team-a"},
		Data:       map[string]string{"owner": "someone else"},
	}
	st := newStatusTest(t, p, readyTestProviderObject(), in, cluster)
	refused := wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonResourceNotControlled,
		message:     "ConfigMap team-a/orders exists and this Instance does not control it; to hand it over, make the Instance its controller owner",
		reconciling: true, attention: true,
	}

	got, res := st.pass()
	requireStatus(t, got, refused)
	synced := requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionFalse, oecorev1.ReasonResourceNotControlled)
	assert.Equal(t, refused.message, synced.Message)
	assert.Equal(t, referenceRecheck, res.RequeueAfter, "a handover may not enqueue the Instance")
	assert.Empty(t, st.requeued, "it is not retried with backoff")
	stored := &corev1.ConfigMap{}
	require.NoError(t, st.r.Get(t.Context(), client.ObjectKeyFromObject(cluster), stored))
	assert.Equal(t, cluster.Data, stored.Data, "the object is not taken over")
	assert.Empty(t, stored.OwnerReferences)

	st.advance(summary.DefaultProblemDeadline)
	got, _ = st.pass()
	stalled := refused
	stalled.reconciling, stalled.stalled = false, true
	requireStatus(t, got, stalled)

	// The handover: whoever holds the object makes the Instance its
	// controller.
	require.NoError(t, controllerutil.SetControllerReference(got, stored, st.r.Scheme()))
	require.NoError(t, st.r.Update(t.Context(), stored))
	got, _ = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
	})
	requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionTrue, oecorev1.ReasonSynced)
	require.NoError(t, st.r.Get(t.Context(), client.ObjectKeyFromObject(cluster), stored))
	assert.Equal(t, map[string]string{"owner": "instance"}, stored.Data)
}

//nolint:tparallel // the subtests continue one story, in order
func TestReconcile_RejectedSpecStallsAtOnce(t *testing.T) {
	t.Parallel()
	replicas := field.NewPath("spec", "components").Key("engine").Child("replicas")
	p := &readyTestProvider{
		status:       controller.Ready(),
		validateErrs: field.ErrorList{field.Invalid(replicas, 2, "must be odd")},
	}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
	rejected := wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonValidationFailed,
		message: "spec.components[engine].replicas: Invalid value: 2: must be odd",
		stalled: true, attention: true,
	}

	got, res, err := st.reconcile()
	require.NoError(t, err, "a rejected spec is not retried with backoff")
	requireStatus(t, got, rejected)
	assert.Zero(t, res.RequeueAfter, "only a change to the Instance or the Provider helps, and both enqueue it")
	assert.Zero(t, p.syncs)

	t.Run("a fix reads as in progress", func(t *testing.T) {
		st.advance(time.Hour)
		p.validateErrs = nil
		p.status = controller.Progressing("Cluster is being created")
		st.editSpec()

		got, _ := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testPending, available: metav1.ConditionFalse,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonCreating, reconciling: true,
		})
	})
}

func TestReconcile_RejectedSpecKeepsThePhase(t *testing.T) {
	t.Parallel()
	replicas := field.NewPath("spec", "components").Key("engine").Child("replicas")
	p := &readyTestProvider{status: controller.Ready()}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
	st.pass()

	// A generation that was synced is still applied when the rules change,
	// so only a new one is rejected.
	p.validateErrs = field.ErrorList{field.Invalid(replicas, 2, "must be odd")}
	st.editSpec()
	got, _ := st.pass()

	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonValidationFailed, stalled: true, attention: true,
	})
}

func TestReconcile_BackupConfiguration(t *testing.T) {
	t.Parallel()

	class := func(maxStorages int32) *backupv1.BackupClass {
		bc := compatibleBackupClass()
		bc.Spec.ProviderManaged.Limits = &backupv1.BackupClassLimits{MaxStorages: &maxStorages}

		return bc
	}
	storage := func(name string) *backupv1.BackupStorage {
		return testBackupStorage(name, name+"-keys", metav1.ConditionTrue)
	}
	instance := func(storages ...string) *oecorev1.Instance {
		in := readyTestInstance(withBackup(true, storages...))
		in.UID = "orders-uid"

		return in
	}

	t.Run("a configuration the class does not allow does not block provider reconciliation", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{status: controller.Ready()}}
		in := instance("s3-prod", "s3-dr")
		st := newStatusTest(t, p,
			readyTestProviderObject(), in, class(1), testBackupStorageClass(),
			storage("s3-prod"), storage("s3-dr"),
		)

		got, res := st.pass()

		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionFalse, controller.LimitsExceededReason)
		assert.Empty(t, got.Status.Backup.Storages[0].Location)
		assert.Empty(t, got.Status.Backup.Storages[0].Reason)
		assert.Equal(t, summary.DefaultProblemDeadline, res.RequeueAfter)
		assert.False(t, meta.IsStatusConditionTrue(got.Status.Conditions, oecorev1.ConditionStalled))
		assert.Equal(t, 1, p.syncs)
		assert.Equal(t, 1, p.statuses)
		assert.Equal(t, []bool{false}, p.referenceUsable)
		assert.Equal(t, []bool{false}, p.syncUsable)
		assert.Equal(t, []bool{false}, p.statusUsable)

		bc := &backupv1.BackupClass{}
		require.NoError(t, st.r.Get(t.Context(), client.ObjectKey{Name: "pbm"}, bc))
		bc.Spec.ProviderManaged.Limits.MaxStorages = new(int32(2))
		require.NoError(t, st.r.Update(t.Context(), bc))

		got, _ = st.pass()
		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionTrue, "Configured")
		assert.NotEmpty(t, got.Status.Backup.Storages[0].Location)
		assert.Equal(t, []bool{false, true}, p.referenceUsable)
		assert.Equal(t, []bool{false, true}, p.syncUsable)
		assert.Equal(t, []bool{false, true}, p.statusUsable)
	})

	t.Run("schedule schemas are shared BackupClass validation", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{status: controller.Ready()}}
		in := instance("s3-prod")
		in.Spec.Backup.Storages[0].Schedules = []oecorev1.InstanceBackupSchedule{{
			Name: "nightly", Enabled: true, Cron: "0 0 * * *",
			Parameters: &runtime.RawExtension{Raw: []byte(`{"type":"invalid"}`)},
		}}
		bc := class(1)
		bc.Spec.ParametersSchema.OpenAPIV3Schema = &apiextensionsv1.JSONSchemaProps{
			Type:     "object",
			Required: []string{"type"},
			Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"type": {
					Type: "string",
					Enum: []apiextensionsv1.JSON{{Raw: []byte(`"full"`)}},
				},
			},
		}
		p.references = func(c *controller.Context) (field.ErrorList, error) {
			require.False(t, c.BackupClassConfigurationUsable())
			return field.ErrorList{field.Invalid(
				field.NewPath("spec", "backup", "storages").Index(0).Child("schedules").Index(0).Child("parameters"),
				"invalid", "does not match the BackupClass schema",
			)}, nil
		}
		st := newStatusTest(t, p, readyTestProviderObject(), in, bc, testBackupStorageClass(), storage("s3-prod"))

		got, _ := st.pass()

		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionFalse, controller.ScheduleParametersInvalidReason)
		assert.Equal(t, 1, p.syncs)
		assert.Equal(t, 1, p.statuses)
		assert.Equal(t, []bool{false}, p.referenceUsable)
		assert.Equal(t, []bool{false}, p.syncUsable)
		assert.Equal(t, []bool{false}, p.statusUsable)
		assert.Empty(t, got.Status.Backup.Storages[0].Location)
	})

	t.Run("a corrected schedule schema verdict is withdrawn when Sync waits", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{status: controller.Ready()}}
		in := instance("s3-prod")
		in.Spec.Backup.Storages[0].Schedules = []oecorev1.InstanceBackupSchedule{{
			Name: "nightly", Enabled: true, Cron: "0 0 * * *",
			Parameters: &runtime.RawExtension{Raw: []byte(`{"type":"invalid"}`)},
		}}
		bc := class(1)
		bc.Spec.ParametersSchema.OpenAPIV3Schema = &apiextensionsv1.JSONSchemaProps{
			Type:     "object",
			Required: []string{"type"},
			Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"type": {
					Type: "string",
					Enum: []apiextensionsv1.JSON{{Raw: []byte(`"full"`)}},
				},
			},
		}
		p.references = func(c *controller.Context) (field.ErrorList, error) {
			require.False(t, c.BackupClassConfigurationUsable())
			return field.ErrorList{field.Invalid(
				field.NewPath("spec", "backup", "storages").Index(0).Child("schedules").Index(0).Child("parameters"),
				"invalid", "does not match the BackupClass schema",
			)}, nil
		}
		st := newStatusTest(t, p, readyTestProviderObject(), in, bc, testBackupStorageClass(), storage("s3-prod"))

		got, _ := st.pass()
		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionFalse, controller.ScheduleParametersInvalidReason)

		current := &oecorev1.Instance{}
		require.NoError(t, st.r.Get(t.Context(), client.ObjectKeyFromObject(in), current))
		current.Spec.Backup.Storages[0].Schedules[0].Parameters = &runtime.RawExtension{Raw: []byte(`{"type":"full"}`)}
		require.NoError(t, st.r.Update(t.Context(), current))
		p.references = func(c *controller.Context) (field.ErrorList, error) {
			require.True(t, c.BackupClassConfigurationUsable())
			return nil, nil
		}
		p.syncErr = controller.WaitFor("waiting for the operator")

		got, _ = st.pass()

		assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionBackupConfigured))
		assert.Equal(t, 2, p.syncs)
		assert.Equal(t, 1, p.statuses, "the waiting Sync does not reach Status")
	})

	t.Run("unrelated reference errors still block reconciliation", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{status: controller.Ready()}}
		p.references = func(*controller.Context) (field.ErrorList, error) {
			return field.ErrorList{
				field.Invalid(field.NewPath("spec", "backup", "storages").Index(0), "", "backup-only issue"),
				field.Invalid(field.NewPath("spec", "userSecretRef", "name"), "credentials", "required key missing"),
			}, nil
		}
		st := newStatusTest(t, p,
			readyTestProviderObject(), instance("s3-prod", "s3-dr"), class(1), testBackupStorageClass(),
			storage("s3-prod"), storage("s3-dr"),
		)

		got, _ := st.pass()

		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionFalse, controller.LimitsExceededReason)
		references := requireCondition(t, got, oecorev1.ConditionReferencesResolved, metav1.ConditionFalse, oecorev1.ReasonInvalidReference)
		assert.Contains(t, references.Message, "required key missing")
		assert.NotContains(t, references.Message, "backup-only issue")
		assert.Equal(t, []bool{false}, p.referenceUsable)
		assert.Zero(t, p.syncs)
		assert.Zero(t, p.statuses)
	})

	t.Run("Sync failures still prevent Status with an invalid BackupClass config", func(t *testing.T) {
		t.Parallel()
		failure := errors.New("database CR apply failed")
		p := &backupTestProvider{readyTestProvider: readyTestProvider{
			status: controller.Ready(), syncErr: failure,
		}}
		st := newStatusTest(t, p,
			readyTestProviderObject(), instance("s3-prod", "s3-dr"), class(1), testBackupStorageClass(),
			storage("s3-prod"), storage("s3-dr"),
		)

		got, _, err := st.reconcile()

		require.ErrorIs(t, err, failure)
		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionFalse, controller.LimitsExceededReason)
		assert.Equal(t, []bool{false}, p.syncUsable)
		assert.Zero(t, p.statuses)
	})

	t.Run("the backup violation remains visible when Sync waits", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{
			status:  controller.Ready(),
			syncErr: controller.WaitFor("waiting for the operator"),
		}}
		st := newStatusTest(t, p,
			readyTestProviderObject(), instance("s3-prod", "s3-dr"), class(1), testBackupStorageClass(),
			storage("s3-prod"), storage("s3-dr"),
		)

		got, _, err := st.reconcile()

		require.NoError(t, err)
		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionFalse, controller.LimitsExceededReason)
		assert.Equal(t, 1, p.syncs)
		assert.Zero(t, p.statuses)
	})

	t.Run("a storage that is missing may still arrive", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{status: controller.Ready()}}
		st := newStatusTest(t, p, readyTestProviderObject(), instance("s3-prod"), class(1), testBackupStorageClass())
		// The engine runs without the entry, so the database is up.
		missing := wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonBackupStorageNotFound, reconciling: true, attention: true,
		}

		got, res := st.pass()
		requireStatus(t, got, missing)
		assert.Equal(t, summary.DefaultProblemDeadline, res.RequeueAfter)

		st.advance(summary.DefaultProblemDeadline)
		got, _ = st.pass()
		missing.reconciling, missing.stalled = false, true
		requireStatus(t, got, missing)

		require.NoError(t, st.r.Create(t.Context(), storage("s3-prod")))
		got, _ = st.pass()
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
		})
		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionTrue, "Configured")
	})

	t.Run("a verdict of the runtime's own checks is withdrawn when they pass and Sync does not get to apply the configuration", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{status: controller.Ready()}}
		pending := testBackupClass(backupv1.BackupExecutionModeProviderManaged, "test-provider")
		st := newStatusTest(t, p,
			readyTestProviderObject(), instance("s3-prod"), pending, testBackupStorageClass(), storage("s3-prod"),
		)
		got, _ := st.pass()
		requireCondition(t, got, oecorev1.ConditionBackupConfigured, metav1.ConditionFalse, oecorev1.ReasonBackupClassPending)

		bc := &backupv1.BackupClass{}
		require.NoError(t, st.r.Get(t.Context(), client.ObjectKeyFromObject(pending), bc))
		bc.Status = compatibleBackupClass().Status
		require.NoError(t, st.r.Update(t.Context(), bc))
		p.syncErr = controller.WaitFor("waiting for the operator")
		got, _ = st.pass()

		assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionBackupConfigured), "the class is usable, and nothing else is known yet")
		requireStatus(t, got, wantStatus{
			phase: testPending, available: metav1.ConditionFalse,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonCreating, message: "waiting for the operator", reconciling: true,
		})
	})

	t.Run("a configuration the provider cannot apply is a problem that may clear", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{
			status:  controller.Ready(),
			syncErr: &controller.BackupConfigError{Reason: "BucketUnreachable", Message: "bucket orders-backups cannot be reached"},
		}}
		st := newStatusTest(t, p,
			readyTestProviderObject(), instance("s3-prod"), class(1), testBackupStorageClass(), storage("s3-prod"),
		)

		got, res, err := st.reconcile()

		require.NoError(t, err)
		requireStatus(t, got, wantStatus{
			phase: testPending, available: metav1.ConditionFalse,
			ready: metav1.ConditionFalse, reason: "BucketUnreachable", message: "bucket orders-backups cannot be reached",
			reconciling: true, attention: true,
		})
		requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionTrue, oecorev1.ReasonSynced)
		assert.Equal(t, summary.DefaultProblemDeadline, res.RequeueAfter)

		st.advance(time.Minute)
		st.pass()
		assert.Equal(t, 1, st.writes, "the same verdict is not written twice")
	})
}

//nolint:tparallel // the subtests continue one story, in order
func TestReconcile_ProviderWaits(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{
		status:  controller.Ready(),
		syncErr: controller.WaitForDuration("hidden members start once the volumes of earlier ones are deleted", 7*time.Second),
	}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

	got, res, err := st.reconcile()

	require.NoError(t, err)
	requireStatus(t, got, wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonCreating,
		message:     "hidden members start once the volumes of earlier ones are deleted",
		reconciling: true,
	})
	requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionTrue, oecorev1.ReasonSynced)
	assert.Equal(t, 7*time.Second, res.RequeueAfter)

	t.Run("on an Instance that was Ready", func(t *testing.T) {
		p.syncErr = nil
		got, _ := st.pass()
		requireReady(t, got, metav1.ConditionTrue, oecorev1.ReasonReady)

		p.syncErr = controller.WaitFor("rotating certificates")
		got, res := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonApplyingChanges, message: "rotating certificates", reconciling: true,
		})
		assert.Equal(t, 10*time.Second, res.RequeueAfter)
	})
}

func TestReconcile_ProviderFailsWhileConverging(t *testing.T) {
	t.Parallel()

	for _, call := range []string{"Sync", "Status"} {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			failure := errors.New("admission webhook unreachable")
			p := &readyTestProvider{status: controller.Ready()}
			fail := func(err error) {
				if call == "Sync" {
					p.syncErr = err
				} else {
					p.statusErr = err
				}
			}
			fail(failure)
			st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

			// One failed call is not a problem yet. The status word stays
			// what it is, and the error is the sentence, since the provider
			// gave none.
			converging := wantStatus{
				phase: testPending, available: metav1.ConditionFalse,
				ready: metav1.ConditionFalse, reason: oecorev1.ReasonCreating, message: "admission webhook unreachable",
				reconciling: true,
			}
			got, _, err := st.reconcile()
			require.ErrorIs(t, err, failure)
			requireStatus(t, got, converging)
			requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionUnknown, oecorev1.ReasonReconcileError)
			assert.Equal(t, syncGrace, st.lastRequeue(), "the retry backoff may be longer than the time left")

			st.advance(syncGrace - time.Second)
			got, _, err = st.reconcile()
			require.ErrorIs(t, err, failure)
			requireStatus(t, got, converging)
			assert.Equal(t, 1, st.writes, "nothing changed in between")
			assert.Equal(t, time.Second, st.lastRequeue())

			// A minute of failures is a problem.
			st.advance(time.Second)
			got, _, err = st.reconcile()
			require.ErrorIs(t, err, failure)
			failing := wantStatus{
				phase: testPending, available: metav1.ConditionFalse,
				ready: metav1.ConditionFalse, reason: oecorev1.ReasonReconcileError, reconciling: true, attention: true,
			}
			requireStatus(t, got, failing)
			requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionFalse, oecorev1.ReasonReconcileError)
			assert.Equal(t, summary.DefaultProblemDeadline, st.lastRequeue())

			// And stalls like any other.
			st.advance(summary.DefaultProblemDeadline)
			got, _, err = st.reconcile()
			require.ErrorIs(t, err, failure)
			failing.reconciling, failing.stalled = false, true
			requireStatus(t, got, failing)
			assert.Empty(t, st.requeued, "nothing is left to wait for")

			// The first success clears it.
			fail(nil)
			got, _ = st.pass()
			requireStatus(t, got, wantStatus{
				phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
			})
			requireCondition(t, got, oecorev1.ConditionSynced, metav1.ConditionTrue, oecorev1.ReasonSynced)
		})
	}
}

// One failed call must not make a healthy database read as not ready.
//
//nolint:tparallel // the subtests continue one story, in order
func TestReconcile_ProviderFailsAfterConverging(t *testing.T) {
	t.Parallel()
	failure := errors.New("the object has been modified")
	p := &readyTestProvider{status: controller.Ready().WithAvailable(controller.Available)}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
	ready := wantStatus{phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady}
	got, _ := st.pass()
	requireStatus(t, got, ready)
	require.Equal(t, 1, st.writes)

	p.syncErr = failure
	got, _, err := st.reconcile()
	require.ErrorIs(t, err, failure)
	requireStatus(t, got, ready)
	assert.Equal(t, 1, st.writes, "nothing changes")
	assert.Equal(t, syncGrace, st.lastRequeue(), "but the Instance is looked at again when the failures become a problem")

	st.advance(syncGrace - time.Second)
	got, _, err = st.reconcile()
	require.ErrorIs(t, err, failure)
	requireStatus(t, got, ready)
	assert.Equal(t, 1, st.writes)
	assert.Equal(t, time.Second, st.lastRequeue())

	st.advance(time.Second)
	got, _, err = st.reconcile()
	require.ErrorIs(t, err, failure)
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonReconcileError, message: "the object has been modified",
		reconciling: true, attention: true,
	})
	requireCondition(t, got, oecorev1.ConditionAvailable, metav1.ConditionTrue, oecorev1.ReasonAvailable)

	t.Run("a single success in between starts the minute again", func(t *testing.T) {
		p.syncErr = nil
		got, _ := st.pass()
		requireStatus(t, got, ready)
		writes := st.writes

		p.syncErr = failure
		st.advance(time.Hour)
		got, _, err := st.reconcile()
		require.ErrorIs(t, err, failure)
		requireStatus(t, got, ready)
		assert.Equal(t, writes, st.writes)
	})
}

func TestReconcile_Problems(t *testing.T) {
	t.Parallel()

	t.Run("a problem the provider names warns first and stalls at the deadline", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{status: controller.Progressing("electing").
			WithUnavailable("NoPrimary", "rs0 has no primary").
			WithProblem("ReplicaSetNoPrimary", "rs0 has no primary").
			WithProblem("ReplicaLagging", "rs0-2 is 40s behind")}
		st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

		got, res := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testPending, available: metav1.ConditionFalse,
			ready: metav1.ConditionFalse, reason: "ReplicaSetNoPrimary", message: "rs0 has no primary\nrs0-2 is 40s behind",
			reconciling: true, attention: true,
		})
		requireCondition(t, got, oecorev1.ConditionAvailable, metav1.ConditionFalse, "NoPrimary")
		requireCondition(t, got, oecorev1.ConditionEngineHealthy, metav1.ConditionFalse, "ReplicaSetNoPrimary")
		assert.Equal(t, summary.DefaultProblemDeadline, res.RequeueAfter)

		p.status = controller.Ready()
		got, _ = st.pass()
		requireCondition(t, got, oecorev1.ConditionEngineHealthy, metav1.ConditionTrue, oecorev1.ReasonHealthy)
		requireReady(t, got, metav1.ConditionTrue, oecorev1.ReasonReady)
	})

	t.Run("a problem the provider calls terminal stalls at once, and holds while the provider cannot be asked", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{status: controller.Progressing("not applied").
			WithProblem("ReplicaLagging", "rs0-2 is 40s behind").
			WithTerminalProblem("TopologyChangeUnsupported", "a replica set cannot become sharded")}
		st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
		blocked := wantStatus{
			phase: testPending, available: metav1.ConditionFalse,
			ready: metav1.ConditionFalse, reason: "TopologyChangeUnsupported", stalled: true, attention: true,
		}

		got, res := st.pass()
		requireStatus(t, got, blocked)
		requireCondition(t, got, oecorev1.ConditionEngineHealthy, metav1.ConditionFalse, "TopologyChangeUnsupported")
		assert.Zero(t, res.RequeueAfter)

		p.syncErr = errors.New("conflict")
		got, _, err := st.reconcile()
		require.Error(t, err)
		requireStatus(t, got, blocked)
	})

	t.Run("a reason a condition cannot carry does not fail the status write", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{status: controller.Progressing("electing").WithProblem("no primary!", "rs0 has no primary")}
		st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

		got, _ := st.pass()

		requireCondition(t, got, oecorev1.ConditionEngineHealthy, metav1.ConditionFalse, oecorev1.ReasonEngineError)
	})

	t.Run("a reason reserved for the summary conditions is not taken from a provider", func(t *testing.T) {
		t.Parallel()
		for _, reserved := range []string{
			oecorev1.ReasonConverged, oecorev1.ReasonReconciling, oecorev1.ReasonStalled, oecorev1.ReasonNoProblems,
		} {
			p := &readyTestProvider{status: controller.Progressing("electing").WithProblem(reserved, "rs0 has no primary")}
			st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

			got, _ := st.pass()

			requireCondition(t, got, oecorev1.ConditionEngineHealthy, metav1.ConditionFalse, oecorev1.ReasonEngineError)
			require.NoError(t, contractsummary.CheckConditions(got.Status.Conditions), reserved)
		}
	})

	t.Run("exhausted maintenance retries stall at once", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{status: controller.Ready()}
		in := readyTestInstance(func(in *oecorev1.Instance) {
			in.Status.Conditions = []metav1.Condition{{
				Type: oecorev1.ConditionMaintenancePending, Status: metav1.ConditionTrue,
				Reason: oecorev1.ReasonRetriesExhausted, Message: "1 action(s) held", LastTransitionTime: metav1.Now(),
			}}
		})
		// The provider keeps requesting the action, and the breaker keeps holding it.
		p.sync = func(c *controller.Context) {
			c.BlockMaintenance("upgrade-to-0.3")
			c.RequestMaintenance("upgrade-to-0.3", "rolling restart", controller.MaintenanceNonDisruptive)
		}
		st := newStatusTest(t, p, readyTestProviderObject(), in)

		got, _ := st.pass()

		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonRetriesExhausted, stalled: true, attention: true,
		})
	})
}

func TestReconcile_Operations(t *testing.T) {
	t.Parallel()

	t.Run("an operation is True while reported and keeps when it finished", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{status: controller.Ready().WithAvailable(controller.Available)}
		st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
		got, _ := st.pass()
		assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionUpgrading), "an operation that never ran is absent")

		// A change to the spec that the provider carries out as an upgrade.
		st.editSpec()
		started := st.now.Add(time.Minute)
		st.advance(time.Minute)
		p.status = controller.Progressing("Rolling out 8.0.12").
			WithAvailable(controller.Available).
			WithOperation(oecorev1.ConditionUpgrading, "MinorVersionRolling", "1 of 3 pods updated").
			WithOperation("Defragmenting", "Compacting", "an operation the runtime does not know")
		got, res := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionFalse, reason: oecorev1.ConditionUpgrading, message: "1 of 3 pods updated", reconciling: true,
		})
		upgrading := requireCondition(t, got, oecorev1.ConditionUpgrading, metav1.ConditionTrue, "MinorVersionRolling")
		assert.True(t, started.Equal(upgrading.LastTransitionTime.Time), "it started at %s, not at %s", started, upgrading.LastTransitionTime)
		assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, "Defragmenting"))
		assert.Zero(t, res.RequeueAfter, "a named operation has no deadline")

		st.advance(2 * time.Hour)
		got, _ = st.pass()
		requireReady(t, got, metav1.ConditionFalse, oecorev1.ConditionUpgrading)
		assert.False(t, meta.IsStatusConditionTrue(got.Status.Conditions, oecorev1.ConditionStalled), "however long it takes")

		p.status = controller.Ready().WithAvailable(controller.Available)
		got, _ = st.pass()
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
		})
		finished := requireCondition(t, got, oecorev1.ConditionUpgrading, metav1.ConditionFalse, oecorev1.ReasonSucceeded)
		assert.True(t, st.now.Equal(finished.LastTransitionTime.Time), "it finished at %s, not at %s", st.now, finished.LastTransitionTime)
	})

	t.Run("an operation the engine starts on an unchanged spec keeps the Instance Ready", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{status: controller.Ready()}
		st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
		st.pass()

		p.status = controller.Ready().WithOperation(oecorev1.ConditionStorageResizing, "ExpansionTriggered", "Expanding volumes to 50Gi")
		got, _ := st.pass()

		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionTrue, reason: oecorev1.ConditionStorageResizing, message: "Expanding volumes to 50Gi",
		})
	})

	t.Run("a Restore keeps the Instance from being Ready though its spec did not change", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{readyTestProvider: readyTestProvider{status: controller.Ready()}}
		restore := &backupv1.Restore{
			ObjectMeta: metav1.ObjectMeta{Name: "orders-0412", Namespace: "team-a"},
			Spec:       backupv1.RestoreSpec{InstanceRef: common.ObjectRef{Name: "orders"}},
			Status:     backupv1.RestoreStatus{State: backupv1.RestoreStateRunning},
		}
		st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil), restore)
		st.pass()

		// The engine reports itself converged for a moment while it restores.
		p.status = controller.Ready().WithOperation(oecorev1.ConditionRestoring, "Restoring", "Restore orders-0412 is running")
		got, _ := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionFalse, reason: oecorev1.ConditionRestoring, reconciling: true,
		})

		restore.Status.State = backupv1.RestoreStateSucceeded
		require.NoError(t, st.r.Update(t.Context(), restore))
		p.status = controller.Ready()
		got, _ = st.pass()
		requireReady(t, got, metav1.ConditionTrue, oecorev1.ReasonReady)
		requireCondition(t, got, oecorev1.ConditionRestoring, metav1.ConditionFalse, oecorev1.ReasonSucceeded)
	})
}

//nolint:tparallel,paralleltest // the subtests continue one story, in order
func TestReconcile_Seeding(t *testing.T) {
	t.Parallel()

	staged := controller.DataSourceStatus{}
	p := &readyTestProvider{sync: func(c *controller.Context) { c.SetDataSourceStatus(staged) }}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))

	// The source cannot be read: a problem, not progress.
	staged = controller.DataSourceStatus{
		State: controller.DataSourceStateWaiting, Blocked: true,
		Reason: oecorev1.ReasonDataSourceSourceBackupNotFound, Message: `source Backup "nightly" not found`,
	}
	p.status = controller.Progressing("Cluster is being created")
	got, _ := st.pass()
	requireStatus(t, got, wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonDataSourceSourceBackupNotFound, reconciling: true, attention: true,
	})
	requireCondition(t, got, oecorev1.ConditionDataSourceReady, metav1.ConditionFalse, oecorev1.ReasonDataSourceSourceBackupNotFound)
	assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionRestoring), "nothing is being restored")

	// The engine is not up yet, then the data is loaded. Both are seeding.
	// The provider reports nothing but that it has not converged.
	for _, step := range []controller.DataSourceStatus{
		{State: controller.DataSourceStateWaiting, Reason: oecorev1.ReasonDataSourceWaitingForCluster, Message: "Waiting for the cluster"},
		{State: controller.DataSourceStateRestoring, Reason: oecorev1.ReasonDataSourceRestoring, Message: "Restore orders-datasource is running"},
	} {
		staged = step
		st.advance(time.Minute)
		got, res := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testPending, available: metav1.ConditionFalse,
			ready: metav1.ConditionFalse, reason: oecorev1.ConditionRestoring, message: step.Message, reconciling: true,
		})
		requireCondition(t, got, oecorev1.ConditionDataSourceReady, metav1.ConditionUnknown, step.Reason)
		requireCondition(t, got, oecorev1.ConditionRestoring, metav1.ConditionTrue, oecorev1.ReasonSeeding)
		requireCondition(t, got, oecorev1.ConditionAvailable, metav1.ConditionFalse, oecorev1.ReasonLoadingData)
		assert.Zero(t, res.RequeueAfter, "loading data has no deadline")
	}

	t.Run("it is still a restore on a pass that cannot ask the provider", func(t *testing.T) {
		p.syncErr = errors.New("conflict")
		got, _, err := st.reconcile()
		require.Error(t, err)
		requireCondition(t, got, oecorev1.ConditionRestoring, metav1.ConditionTrue, oecorev1.ReasonSeeding)
		requireReady(t, got, metav1.ConditionFalse, oecorev1.ConditionRestoring)
		p.syncErr = nil
	})

	t.Run("the engine being reachable does not make it available while data loads", func(t *testing.T) {
		p.status = controller.Progressing("Restoring").WithAvailable(controller.Available)
		got, _ := st.pass()
		requireCondition(t, got, oecorev1.ConditionAvailable, metav1.ConditionFalse, oecorev1.ReasonLoadingData)
		assert.Equal(t, testPending, got.Status.Phase)
	})

	t.Run("seeded", func(t *testing.T) {
		staged = controller.DataSourceStatus{
			Done: true, State: controller.DataSourceStateSucceeded,
			Reason: oecorev1.ReasonDataSourceSucceeded, Message: "Instance seeded",
		}
		p.status = controller.Ready()
		st.advance(time.Minute)
		got, _ := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
		})
		requireCondition(t, got, oecorev1.ConditionDataSourceReady, metav1.ConditionTrue, oecorev1.ReasonDataSourceSucceeded)
		finished := requireCondition(t, got, oecorev1.ConditionRestoring, metav1.ConditionFalse, oecorev1.ReasonSucceeded)
		assert.True(t, st.now.Equal(finished.LastTransitionTime.Time), "it finished at %s, not at %s", st.now, finished.LastTransitionTime)
	})
}

func TestReconcile_SeedingFailed(t *testing.T) {
	t.Parallel()
	staged := controller.DataSourceStatus{
		State: controller.DataSourceStateRestoring, Reason: oecorev1.ReasonDataSourceRestoring, Message: "Restore is running",
	}
	p := &readyTestProvider{
		status: controller.Progressing("Restore is running"),
		sync:   func(c *controller.Context) { c.SetDataSourceStatus(staged) },
	}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
	got, _ := st.pass()
	requireCondition(t, got, oecorev1.ConditionRestoring, metav1.ConditionTrue, oecorev1.ReasonSeeding)

	staged = controller.DataSourceStatus{
		Done: true, State: controller.DataSourceStateFailed,
		Reason: oecorev1.ReasonDataSourceUserSecretMismatch, Message: "the users in the backup differ from spec.userSecretRef",
	}
	p.status = controller.Progressing("Seeding failed")
	got, _ = st.pass()

	requireStatus(t, got, wantStatus{
		phase: testPending, available: metav1.ConditionFalse,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonDataSourceUserSecretMismatch, reconciling: true, attention: true,
	})
	requireCondition(t, got, oecorev1.ConditionDataSourceReady, metav1.ConditionFalse, oecorev1.ReasonDataSourceUserSecretMismatch)
	requireCondition(t, got, oecorev1.ConditionRestoring, metav1.ConditionFalse, oecorev1.ReasonDataSourceFailed)
}

// A pod that keeps crashing is seen whether or not the provider can be
// called, and the Instance is looked at again when the verdict is due to
// change with time alone.
func TestReconcile_CrashLoop(t *testing.T) {
	t.Parallel()

	p := &readyTestProvider{status: controller.Ready().WithAvailable(controller.Available)}
	p.sync = func(c *controller.Context) { c.PodLabels("engine") }
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
	started := st.now
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "orders-rs0-1", Namespace: "team-a",
			Labels: map[string]string{controller.InstanceLabel: "orders", controller.ComponentLabel: "engine"},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "mongod", RestartCount: 5,
				State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(started)}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 14}},
			}},
		},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	st.r.pods.Store(client.Reader(fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()))
	crashing := wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue,
		ready: metav1.ConditionFalse, reason: oecorev1.ReasonCrashLoopBackOff,
		message:     "engine: 1 of 1 pods keep crashing: container mongod last exited with Error (exit code 14)",
		reconciling: true, attention: true,
	}

	// The container is up and its pod Ready, between two crashes.
	st.advance(30 * time.Second)
	got, res := st.pass()
	requireStatus(t, got, crashing)
	requireCondition(t, got, oecorev1.ConditionPodsReady, metav1.ConditionFalse, oecorev1.ReasonCrashLoopBackOff)
	assert.Equal(t, crashLoopQuiet-30*time.Second, res.RequeueAfter, "when the container has stayed up for long enough")

	// The provider cannot be called. The pods are still looked at.
	p.syncErr = errors.New("conflict")
	st.advance(time.Minute)
	got, _, err := st.reconcile()
	require.Error(t, err)
	requireStatus(t, got, crashing)
	assert.Equal(t, syncGrace, st.lastRequeue(), "the soonest of what is due: here the failing call, before the crash loop may clear")
	p.syncErr = nil

	// It stayed up: the crash loop is over, with no event from the pod.
	st.advance(crashLoopQuiet)
	got, res = st.pass()
	requireStatus(t, got, wantStatus{
		phase: testProvisioned, available: metav1.ConditionTrue, ready: metav1.ConditionTrue, reason: oecorev1.ReasonReady,
	})
	requireCondition(t, got, oecorev1.ConditionPodsReady, metav1.ConditionTrue, oecorev1.ReasonReady)
	assert.Zero(t, res.RequeueAfter)
}

// Pods go not ready and come back while a change rolls. The status word must
// not follow them.
func TestReconcile_PodsStartingLeaveTheStatusWordAlone(t *testing.T) {
	t.Parallel()

	p := &readyTestProvider{status: controller.Progressing("Waiting for pods to roll").WithAvailable(controller.Available)}
	p.sync = func(c *controller.Context) { c.PodLabels("engine") }
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "orders-rs0-1", Namespace: "team-a",
			Labels: map[string]string{controller.InstanceLabel: "orders", controller.ComponentLabel: "engine"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	pods := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()
	st.r.pods.Store(client.Reader(pods))

	for pass := range 6 {
		podReady, wantPods, wantReason := corev1.ConditionFalse, metav1.ConditionUnknown, oecorev1.ReasonNotReady
		if pass%2 == 1 {
			podReady, wantPods, wantReason = corev1.ConditionTrue, metav1.ConditionTrue, oecorev1.ReasonReady
		}
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: podReady}}
		require.NoError(t, pods.Status().Update(t.Context(), pod))
		st.advance(5 * time.Second)

		got, _ := st.pass()

		requireCondition(t, got, oecorev1.ConditionPodsReady, wantPods, wantReason)
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonApplyingChanges, message: "Waiting for pods to roll",
			reconciling: true,
		})
		requireCondition(t, got, oecorev1.ConditionReconciling, metav1.ConditionTrue, oecorev1.ReasonApplyingChanges)
	}
}

// The desired replicas the provider reports describe the generation it
// reported them for. They stand on a pass that does not ask the provider,
// are absent on a new generation until it reports again, and survive a
// restart only when the stored status describes the current generation.
func TestReconcile_DesiredReplicas(t *testing.T) {
	t.Parallel()

	var ignored atomic.Int32
	ctx := log.IntoContext(t.Context(), funcr.New(func(_, args string) {
		if strings.Contains(args, "a component the Instance does not have") {
			ignored.Add(1)
		}
	}, funcr.Options{},
	))
	p := &readyTestProvider{status: controller.Ready().WithAvailable(controller.Available).
		WithDesiredReplicas("engine", 3).
		WithDesiredReplicas("hidden", 2).
		WithDesiredReplicas("arbiter", 1)}
	p.sync = func(c *controller.Context) { c.PodLabels("engine") }
	provider := readyTestProviderObject()
	provider.Spec.ComponentTypes = map[string]oecorev1.ComponentType{"mongod": {}}
	provider.Spec.Components = map[string]oecorev1.Component{"engine": {Type: "mongod"}, "hidden": {Type: "mongod"}}
	st := newStatusTest(t, p, provider, readyTestInstance(func(in *oecorev1.Instance) {
		in.Spec.Components = map[string]oecorev1.ComponentSpec{"engine": {Type: "mongod"}, "hidden": {Type: "mongod"}}
	}))
	inTeamA := func(p *corev1.Pod) { p.Namespace = "team-a" }
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	pods := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		componentPod("orders-rs0-0", "orders", "engine", true, inTeamA),
		componentPod("orders-rs0-1", "orders", "engine", true, inTeamA),
		// The provider holds the hidden members back and labels none, but
		// this pod still carries the labels. It is counted, not judged.
		componentPod("orders-rs0-hidden-0", "orders", "hidden", false, inTeamA),
	).Build()
	st.r.pods.Store(client.Reader(pods))
	pass := func() *oecorev1.Instance {
		t.Helper()
		_, err := st.r.Reconcile(ctx, reconcile.Request{NamespacedName: st.key()})
		require.NoError(t, err)
		got := &oecorev1.Instance{}
		require.NoError(t, st.r.Get(ctx, st.key(), got))
		return got
	}
	type counts struct{ replicas, desired *int32 }
	components := func(in *oecorev1.Instance) map[string]counts {
		out := make(map[string]counts, len(in.Status.Components))
		for _, c := range in.Status.Components {
			out[c.Name] = counts{replicas: c.Replicas, desired: c.DesiredReplicas}
		}
		return out
	}
	restart := func() { st.r.tracker.forget(st.key()) }

	got := pass()
	assert.Equal(t, map[string]counts{
		"engine": {replicas: new(int32(2)), desired: new(int32(3))},
		"hidden": {replicas: new(int32(1)), desired: new(int32(2))},
	}, components(got), "copied; a component the Instance does not have is left out",
	)
	requireCondition(t, got, oecorev1.ConditionPodsReady, metav1.ConditionTrue, oecorev1.ReasonReady)
	assert.Equal(t, int32(1), ignored.Load())

	pass()
	assert.Equal(t, int32(1), ignored.Load(), "logged once per generation")

	// The provider is not asked while Sync waits. The pods are still counted.
	p.syncErr = controller.WaitFor("waiting for the rollout")
	require.NoError(t, pods.Create(ctx, componentPod("orders-rs0-2", "orders", "engine", true, inTeamA)))
	got = pass()
	assert.Equal(t, map[string]counts{
		"engine": {replicas: new(int32(3)), desired: new(int32(3))},
		"hidden": {replicas: new(int32(1)), desired: new(int32(2))},
	}, components(got), "carried within the generation",
	)
	requireCondition(t, got, oecorev1.ConditionPodsReady, metav1.ConditionTrue, oecorev1.ReasonReady)

	restart()
	got = pass()
	assert.Equal(t, map[string]counts{
		"engine": {replicas: new(int32(3)), desired: new(int32(3))},
		"hidden": {replicas: new(int32(1)), desired: new(int32(2))},
	}, components(got), "seeded from the stored status, which describes this generation",
	)

	st.editSpec()
	got = pass()
	assert.Equal(t, map[string]counts{
		"engine": {replicas: new(int32(3))},
		"hidden": {replicas: new(int32(1))},
	}, components(got), "absent on a new generation until the provider reports",
	)

	p.syncErr = nil
	p.status = p.status.WithDesiredReplicas("engine", 5)
	got = pass()
	assert.Equal(t, map[string]counts{
		"engine": {replicas: new(int32(3)), desired: new(int32(5))},
		"hidden": {replicas: new(int32(1)), desired: new(int32(2))},
	}, components(got),
	)
	assert.Equal(t, int32(2), ignored.Load(), "logged again on a new generation")

	restart()
	st.editSpec()
	p.syncErr = controller.WaitFor("waiting for the rollout")
	got = pass()
	assert.Equal(t, map[string]counts{
		"engine": {replicas: new(int32(3))},
		"hidden": {replicas: new(int32(1))},
	}, components(got), "not seeded from a stored status that describes the generation before",
	)
}

// The storage sizes the provider reports describe the volumes, not a
// generation. They stand on a pass that does not ask the provider, survive a
// restart and a new generation, and follow what the provider reports once it
// is asked again.
func TestReconcile_StorageSize(t *testing.T) {
	t.Parallel()

	var unknown, notPositive atomic.Int32
	ctx := log.IntoContext(t.Context(), funcr.New(func(_, args string) {
		switch {
		case strings.Contains(args, "storage size of a component the Instance does not have"):
			unknown.Add(1)
		case strings.Contains(args, "storage size that is not positive"):
			notPositive.Add(1)
		}
	}, funcr.Options{},
	))
	p := &readyTestProvider{status: controller.Ready().WithAvailable(controller.Available).
		WithStorageSize("engine", resource.MustParse("10Gi")).
		WithStorageSize("hidden", resource.MustParse("5Gi")).
		WithStorageSize("arbiter", resource.MustParse("1Gi"))}
	p.sync = func(c *controller.Context) { c.PodLabels("engine") }
	provider := readyTestProviderObject()
	provider.Spec.ComponentTypes = map[string]oecorev1.ComponentType{"mongod": {}}
	provider.Spec.Components = map[string]oecorev1.Component{"engine": {Type: "mongod"}, "hidden": {Type: "mongod"}}
	st := newStatusTest(t, p, provider, readyTestInstance(func(in *oecorev1.Instance) {
		in.Spec.Components = map[string]oecorev1.ComponentSpec{"engine": {Type: "mongod"}, "hidden": {Type: "mongod"}}
	}))
	inTeamA := func(p *corev1.Pod) { p.Namespace = "team-a" }
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	pods := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		componentPod("orders-rs0-0", "orders", "engine", true, inTeamA),
	).Build()
	st.r.pods.Store(client.Reader(pods))
	pass := func() *oecorev1.Instance {
		t.Helper()
		_, err := st.r.Reconcile(ctx, reconcile.Request{NamespacedName: st.key()})
		require.NoError(t, err)
		got := &oecorev1.Instance{}
		require.NoError(t, st.r.Get(ctx, st.key(), got))
		return got
	}
	sizes := func(in *oecorev1.Instance) map[string]string {
		out := make(map[string]string, len(in.Status.Components))
		for _, c := range in.Status.Components {
			out[c.Name] = ""
			if c.Storage != nil && c.Storage.Size != nil {
				out[c.Name] = c.Storage.Size.String()
			}
		}
		return out
	}
	restart := func() { st.r.tracker.forget(st.key()) }

	got := pass()
	assert.Equal(t, map[string]string{"engine": "10Gi", "hidden": "5Gi"}, sizes(got),
		"copied, with an entry for a component it labelled no pods of; a component the Instance does not have is left out",
	)
	requireCondition(t, got, oecorev1.ConditionPodsReady, metav1.ConditionTrue, oecorev1.ReasonReady)
	assert.Equal(t, int32(1), unknown.Load())

	pass()
	assert.Equal(t, int32(1), unknown.Load(), "logged once per generation")

	// The provider is not asked while Sync waits.
	p.syncErr = controller.WaitFor("waiting for the resize")
	got = pass()
	assert.Equal(t, map[string]string{"engine": "10Gi", "hidden": "5Gi"}, sizes(got), "carried")

	restart()
	got = pass()
	assert.Equal(t, map[string]string{"engine": "10Gi", "hidden": "5Gi"}, sizes(got), "seeded from the stored status")

	st.editSpec()
	got = pass()
	assert.Equal(t, map[string]string{"engine": "10Gi", "hidden": "5Gi"}, sizes(got),
		"kept on a new generation until the provider reports",
	)

	restart()
	st.editSpec()
	got = pass()
	assert.Equal(t, map[string]string{"engine": "10Gi", "hidden": "5Gi"}, sizes(got),
		"seeded from a stored status that describes the generation before",
	)

	p.syncErr = nil
	p.status = controller.Ready().WithAvailable(controller.Available).
		WithStorageSize("engine", resource.MustParse("25Gi")).
		WithStorageSize("hidden", resource.Quantity{})
	got = pass()
	assert.Equal(t, map[string]string{"engine": "25Gi"}, sizes(got),
		"follows the provider; a size that is not positive is left out",
	)
	assert.Equal(t, int32(1), notPositive.Load())

	p.status = controller.Ready().WithAvailable(controller.Available)
	got = pass()
	assert.Equal(t, map[string]string{"engine": ""}, sizes(got), "absent once the provider stops reporting it")
}

func TestReconcile_Deletion(t *testing.T) {
	t.Parallel()

	deleting := func(mutate func(*oecorev1.Instance)) *oecorev1.Instance {
		return readyTestInstance(func(in *oecorev1.Instance) {
			now := metav1.Now()
			in.DeletionTimestamp = &now
			in.Status.Phase = oecorev1.InstancePhaseProvisioned
			if mutate != nil {
				mutate(in)
			}
		})
	}

	t.Run("every pass says what the deletion waits for, and it can stall", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{cleanupErr: controller.WaitFor("volumes are being released")}
		st := newStatusTest(t, p, readyTestProviderObject(), deleting(nil))
		waiting := wantStatus{
			phase: oecorev1.InstancePhaseTerminating, available: metav1.ConditionUnknown,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonDeleting, message: "volumes are being released", reconciling: true,
		}

		got, res := st.pass()
		requireStatus(t, got, waiting)
		requireCondition(t, got, oecorev1.ConditionAvailable, metav1.ConditionUnknown, oecorev1.ReasonDeleting)
		assert.Equal(t, 10*time.Second, res.RequeueAfter)
		writes := st.writes

		st.advance(10 * time.Second)
		got, _ = st.pass()
		requireStatus(t, got, waiting)
		assert.Equal(t, writes, st.writes, "nothing changed")

		st.advance(summary.DefaultProgressDeadline)
		got, _ = st.pass()
		requireStatus(t, got, wantStatus{
			phase: oecorev1.InstancePhaseTerminating, available: metav1.ConditionUnknown,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonProgressDeadlineExceeded,
			message: "No progress for 30m0s: volumes are being released",
			stalled: true, attention: true,
		})

		p.cleanupErr = nil
		_, err := st.r.Reconcile(t.Context(), reconcile.Request{NamespacedName: st.key()})
		require.NoError(t, err)
		err = st.r.Get(t.Context(), st.key(), &oecorev1.Instance{})
		assert.True(t, apierrors.IsNotFound(err), "the finalizer is removed once cleanup is done")
	})

	t.Run("the pods are counted and the desired replicas removed", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{cleanupErr: controller.WaitFor("volumes are being released")}
		podsReady := metav1.Condition{
			Type: oecorev1.ConditionPodsReady, Status: metav1.ConditionTrue, Reason: oecorev1.ReasonReady,
			ObservedGeneration: 2, LastTransitionTime: metav1.NewTime(time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)),
		}
		const selector = "core.openeverest.io/component=engine,core.openeverest.io/instance=orders"
		st := newStatusTest(t, p, readyTestProviderObject(), deleting(func(in *oecorev1.Instance) {
			in.Spec.Components = map[string]oecorev1.ComponentSpec{"engine": {}}
			in.Status.ObservedGeneration = in.Generation
			in.Status.Components = []oecorev1.ComponentStatus{{
				Name: "engine", Selector: selector,
				Replicas: new(int32(3)), ReadyReplicas: new(int32(3)), DesiredReplicas: new(int32(3)),
			}}
			in.Status.Conditions = []metav1.Condition{podsReady}
		}))
		inTeamA := func(p *corev1.Pod) { p.Namespace = "team-a" }
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		pods := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			componentPod("orders-rs0-0", "orders", "engine", true, inTeamA),
			componentPod("orders-rs0-1", "orders", "engine", false, inTeamA),
			componentPod("orders-rs0-2", "orders", "engine", true, inTeamA, func(p *corev1.Pod) {
				deleted := metav1.Now()
				p.DeletionTimestamp = &deleted
				p.Finalizers = []string{"test"}
			}),
		).Build()
		st.r.pods.Store(client.Reader(pods))
		want := []oecorev1.ComponentStatus{{
			Name: "engine", Selector: selector, Replicas: new(int32(2)), ReadyReplicas: new(int32(1)),
		}}
		var firstWrite []oecorev1.ComponentStatus
		p.cleanup = func(*controller.Context) {
			stored := &oecorev1.Instance{}
			require.NoError(t, st.r.Get(t.Context(), st.key(), stored))
			firstWrite = stored.Status.Components
		}

		got, _ := st.pass()

		assert.Equal(t, want, firstWrite, "the write that says the Instance is being deleted")
		assert.Equal(t, want, got.Status.Components)
		ready := requireCondition(t, got, oecorev1.ConditionPodsReady, metav1.ConditionTrue, oecorev1.ReasonReady)
		assert.True(t, podsReady.LastTransitionTime.Equal(&ready.LastTransitionTime), "PodsReady is not judged")

		require.NoError(t, pods.Delete(t.Context(), componentPod("orders-rs0-0", "orders", "engine", true, inTeamA)))
		st.advance(10 * time.Second)
		got, _ = st.pass()
		want[0].Replicas, want[0].ReadyReplicas = new(int32(1)), new(int32(0))
		assert.Equal(t, want, got.Status.Components, "the counts follow the pods")
	})

	t.Run("it waits for the Instance's backups first", func(t *testing.T) {
		t.Parallel()
		p := &backupTestProvider{}
		backup := &backupv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "team-a", Finalizers: []string{"example.com/purge"}},
			Spec: backupv1.BackupSpec{Origin: backupv1.BackupOrigin{
				Type: backupv1.BackupOriginTypeInstance, InstanceRef: &common.ObjectRef{Name: "orders"},
			}},
		}
		in := deleting(func(in *oecorev1.Instance) { in.Spec.DeletionPolicy = oecorev1.InstanceDeletionPolicyCascade })
		st := newStatusTest(t, p, readyTestProviderObject(), in, backup)

		got, res := st.pass()

		requireStatus(t, got, wantStatus{
			phase: oecorev1.InstancePhaseTerminating, available: metav1.ConditionUnknown,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonWaitingForBackups, message: "Waiting for 1 backup to be deleted",
			reconciling: true,
		})
		assert.Equal(t, childrenRecheck, res.RequeueAfter)
	})

	t.Run("a cleanup that keeps failing is a problem", func(t *testing.T) {
		t.Parallel()
		p := &readyTestProvider{cleanupErr: errors.New("delete cluster: forbidden")}
		st := newStatusTest(t, p, readyTestProviderObject(), deleting(nil))

		got, _, err := st.reconcile()
		require.Error(t, err)
		requireStatus(t, got, wantStatus{
			phase: oecorev1.InstancePhaseTerminating, available: metav1.ConditionUnknown,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonDeleting, reconciling: true,
		})
		assert.Equal(t, syncGrace, st.lastRequeue())

		st.advance(syncGrace)
		got, _, err = st.reconcile()
		require.Error(t, err)
		requireStatus(t, got, wantStatus{
			phase: oecorev1.InstancePhaseTerminating, available: metav1.ConditionUnknown,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonReconcileError, message: "delete cluster: forbidden",
			reconciling: true, attention: true,
		})
	})
}

func TestWaitingForChildren(t *testing.T) {
	t.Parallel()

	tests := []struct {
		backups, restores int
		want              summary.Cause
	}{
		{1, 0, summary.Cause{Reason: oecorev1.ReasonWaitingForBackups, Message: "Waiting for 1 backup to be deleted"}},
		{2, 0, summary.Cause{Reason: oecorev1.ReasonWaitingForBackups, Message: "Waiting for 2 backups to be deleted"}},
		{0, 1, summary.Cause{Reason: oecorev1.ReasonWaitingForRestores, Message: "Waiting for 1 restore to be deleted"}},
		{3, 2, summary.Cause{Reason: oecorev1.ReasonWaitingForBackups, Message: "Waiting for 3 backups and 2 restores to be deleted"}},
	}
	for _, tt := range tests {
		t.Run(tt.want.Message, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, *waitingForChildren(tt.backups, tt.restores))
		})
	}
}

// What is remembered about an Instance is kept per generation, and rebuilt
// from the stored status by a process that has just started.
func TestTracker(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	in := readyTestInstance(func(in *oecorev1.Instance) { in.UID = "a" })
	var tr tracker

	first := tr.track(in, now)
	first.failingSince = now
	assert.Equal(t, now, first.start)
	assert.False(t, first.converged)
	assert.Same(t, first, tr.track(in, now.Add(time.Minute)), "the same generation")

	in.Generation++
	second := tr.track(in, now.Add(time.Hour))
	assert.Equal(t, now.Add(time.Hour), second.start, "a new generation starts the clocks again")
	assert.True(t, second.failingSince.IsZero())

	in.UID = "b"
	assert.NotSame(t, second, tr.track(in, now.Add(2*time.Hour)), "an Instance created again under the same name")

	tr.forget(client.ObjectKeyFromObject(in))
	in.Status.Conditions = []metav1.Condition{{
		Type: oecorev1.ConditionReady, Status: metav1.ConditionTrue, ObservedGeneration: in.Generation,
	}}
	restarted := tr.track(in, now.Add(3*time.Hour))
	assert.True(t, restarted.converged, "a generation stored as Ready had converged")
	assert.Equal(t, now.Add(3*time.Hour), restarted.start, "the clocks start again, which only delays a stall")

	tr.forget(client.ObjectKeyFromObject(in))
	in.Generation++
	assert.False(t, tr.track(in, now).converged, "Ready describes the generation before")
}

// A process that has just started takes the desired replicas over from the
// stored status only when it describes the current generation.
func TestTracker_DesiredReplicas(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	stored := func(observed int64) *oecorev1.Instance {
		return readyTestInstance(func(in *oecorev1.Instance) {
			in.Spec.Components = map[string]oecorev1.ComponentSpec{"engine": {}, "proxy": {}}
			in.Status.ObservedGeneration = observed
			in.Status.Components = []oecorev1.ComponentStatus{
				{Name: "engine", DesiredReplicas: new(int32(3))},
				{Name: "proxy", DesiredReplicas: new(int32(0))},
				{Name: "arbiter", DesiredReplicas: new(int32(1))},
				{Name: "hidden"},
			}
		})
	}

	tests := []struct {
		name     string
		observed int64
		want     map[string]int32
	}{
		{name: "the stored status describes the generation", observed: 2, want: map[string]int32{"engine": 3, "proxy": 0}},
		{name: "it describes the generation before", observed: 1},
		{name: "nothing was observed", observed: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var tr tracker

			assert.Equal(t, tt.want, tr.track(stored(tt.observed), now).desired)
		})
	}

	var tr tracker
	in := stored(2)
	st := tr.track(in, now)
	st.desired = map[string]int32{"engine": 5}
	in.Generation++
	assert.Nil(t, tr.track(in, now).desired, "a new generation in a running process starts without")
}

// A process that has just started takes the storage sizes over from the
// stored status whatever generation it describes: they describe the volumes.
func TestTracker_StorageSize(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	size := func(s string) *oecorev1.ComponentStorageStatus {
		q := resource.MustParse(s)
		return &oecorev1.ComponentStorageStatus{Size: &q}
	}
	stored := func(observed int64) *oecorev1.Instance {
		return readyTestInstance(func(in *oecorev1.Instance) {
			in.Spec.Components = map[string]oecorev1.ComponentSpec{"engine": {}, "proxy": {}, "hidden": {}}
			in.Status.ObservedGeneration = observed
			in.Status.Components = []oecorev1.ComponentStatus{
				{Name: "engine", Storage: size("10Gi")},
				{Name: "proxy", Storage: &oecorev1.ComponentStorageStatus{}},
				{Name: "arbiter", Storage: size("1Gi")},
				{Name: "hidden"},
			}
		})
	}
	sizes := func(storage map[string]resource.Quantity) map[string]string {
		if storage == nil {
			return nil
		}
		out := make(map[string]string, len(storage))
		for name, q := range storage {
			out[name] = q.String()
		}
		return out
	}

	for _, observed := range []int64{2, 1, -1} {
		var tr tracker
		assert.Equal(t, map[string]string{"engine": "10Gi"}, sizes(tr.track(stored(observed), now).storage),
			"observed generation %d", observed,
		)
	}

	var tr tracker
	in := stored(2)
	in.Status.Components = nil
	assert.Nil(t, tr.track(in, now).storage, "nothing stored")
}

func TestSettleConditions(t *testing.T) {
	t.Parallel()
	t0 := metav1.NewTime(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	t1 := metav1.NewTime(t0.Add(time.Hour))
	stored := []metav1.Condition{
		{Type: oecorev1.ConditionPodsReady, Status: metav1.ConditionTrue, LastTransitionTime: t0},
		{Type: oecorev1.ConditionReady, Status: metav1.ConditionTrue, LastTransitionTime: t0},
	}
	conditions := []metav1.Condition{
		{Type: "SomethingElse", Status: metav1.ConditionTrue, LastTransitionTime: t1},
		{Type: oecorev1.ConditionUpgrading, Status: metav1.ConditionTrue, LastTransitionTime: t1},
		// Set to False and back to True during the pass.
		{Type: oecorev1.ConditionPodsReady, Status: metav1.ConditionTrue, LastTransitionTime: t1},
		{Type: oecorev1.ConditionReady, Status: metav1.ConditionFalse, LastTransitionTime: t1},
		{Type: oecorev1.ConditionAvailable, Status: metav1.ConditionTrue, LastTransitionTime: t1},
	}

	settleConditions(stored, conditions)

	types := make([]string, 0, len(conditions))
	for _, c := range conditions {
		types = append(types, c.Type)
	}
	want := []string{
		oecorev1.ConditionAvailable, oecorev1.ConditionReady, oecorev1.ConditionPodsReady,
		oecorev1.ConditionUpgrading, "SomethingElse",
	}
	assert.Equal(t, want, types, "the summary first, then checks, operations and the rest")
	assert.Equal(t, t0, conditions[2].LastTransitionTime, "PodsReady is what it was")
	assert.Equal(t, t1, conditions[1].LastTransitionTime, "Ready changed")
}

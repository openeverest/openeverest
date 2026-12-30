// everest
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package switchover

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// fakeBuilder returns a fake client builder with a scheme of its own: the
// fake client adds the unstructured kinds it meets to its scheme, which
// the parallel tests mustn't share.
func fakeBuilder() *fake.ClientBuilder {
	s := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(s))
	return fake.NewClientBuilder().WithScheme(s)
}

// fakeContext returns the context of the steps over c, writing to out.
func fakeContext(c client.Client, out *bytes.Buffer) *steps.Context {
	return &steps.Context{Client: c, Scope: state.PhaseSwitch, Out: steps.NewPrinter(out, false, nil)}
}

func TestNewlyBroken(t *testing.T) {
	t.Parallel()
	base := &state.BrokenAPI{
		Groups:          []string{"metrics.k8s.io/v1beta1", "packages.operators.coreos.com/v1"},
		APIServices:     []string{"v1beta1.metrics.k8s.io", "v1.packages.operators.coreos.com"},
		WebhookServices: []string{"cert-manager/cert-manager-webhook"},
	}
	now := &state.BrokenAPI{
		Groups:          []string{"metrics.k8s.io/v1beta1", "packages.operators.coreos.com/v1", "custom.example.com/v1"},
		APIServices:     []string{"v1beta1.metrics.k8s.io", "v1.packages.operators.coreos.com"},
		WebhookServices: []string{"cert-manager/cert-manager-webhook", "everest-system/everest-webhook"},
	}
	// v1's packageserver was broken already; it is v1's, so switch must
	// still leave it whole, by deleting it.
	v1 := []kube.ObjRef{{APIVersion: "apiregistration.k8s.io/v1", Kind: "APIService", Name: "v1.packages.operators.coreos.com"}}
	got := newlyBroken(base, now, v1)
	assert.Equal(t, []string{"packages.operators.coreos.com/v1", "custom.example.com/v1"}, got.Groups)
	assert.Equal(t, []string{"v1.packages.operators.coreos.com"}, got.APIServices)
	assert.Equal(t, []string{"everest-system/everest-webhook"}, got.WebhookServices)

	assert.True(t, newlyBroken(base, base, nil).Empty(), "what was broken before switch")
	assert.True(t, newlyBroken(nil, nil, v1).Empty(), "nothing broken")
	assert.False(t, newlyBroken(nil, now, nil).Empty(), "no baseline")
}

func TestPodsKept(t *testing.T) {
	t.Parallel()
	running := func(name string, uid types.UID, restarts int32, waiting string) *corev1.Pod {
		cs := corev1.ContainerStatus{Name: "mongod", RestartCount: restarts, Ready: waiting == ""}
		if waiting != "" {
			cs.State.Waiting = &corev1.ContainerStateWaiting{Reason: waiting}
		}
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: name, UID: uid},
			Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{cs}},
		}
	}
	rec := func(name string, uid types.UID) state.PodRecord {
		return state.PodRecord{Namespace: "db", Name: name, UID: uid, Restarts: map[string]int32{"mongod": 1}}
	}
	snap := &state.PodSnapshot{Pods: []state.PodRecord{
		rec("kept", "u1"), rec("replaced", "u2"), rec("restarted", "u3"), rec("crashing", "u4"), rec("gone", "u5"), rec("drained", "u6"),
	}}
	c := fakeBuilder().WithObjects(
		running("kept", "u1", 1, ""),
		running("replaced", "other", 0, ""),
		running("restarted", "u3", 2, ""),
		running("crashing", "u4", 1, "CrashLoopBackOff"),
		running("drained", "new", 0, ""),
	).Build()

	disturbed, err := podsKept(t.Context(), c, snap, []string{"db/drained"})
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Equal(t, []string{"db/replaced", "db/restarted", "db/crashing", "db/gone"}, disturbed)
	require.ErrorContains(t, err, "db/replaced was replaced")
	require.ErrorContains(t, err, "the container mongod restarted (2, was 1)")
	require.ErrorContains(t, err, "the container mongod is waiting: CrashLoopBackOff")
	require.ErrorContains(t, err, "db/gone is gone")
	assert.NotContains(t, err.Error(), "drained")

	disturbed, err = podsKept(t.Context(), c, &state.PodSnapshot{Pods: []state.PodRecord{rec("kept", "u1")}}, nil)
	require.NoError(t, err)
	assert.Empty(t, disturbed)
}

func TestPodRecord(t *testing.T) {
	t.Parallel()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "db1-rs0-0", UID: "u"},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: "init", RestartCount: 1, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}},
				{Name: "failed-init", RestartCount: 3, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}}},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "mongod", RestartCount: 2, Ready: true},
				{Name: "backup-agent", RestartCount: 7, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}},
			},
		},
	}
	// What wasn't running at the snapshot isn't switch's to keep running.
	assert.Equal(t, map[string]int32{"init": 1, "mongod": 2}, podRecord(pod).Restarts)
}

func TestStatefulSetSettled(t *testing.T) {
	t.Parallel()
	rec := state.StatefulSetRecord{
		ObjRef:     kube.ObjRef{APIVersion: "apps/v1", Kind: "StatefulSet", Namespace: "db", Name: "db1-rs0", UID: "u"},
		Generation: 3, UpdateRevision: "db1-rs0-1",
	}
	sts := func(uid types.UID, generation int64, current, update string) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "db1-rs0", UID: uid, Generation: generation},
			Status:     appsv1.StatefulSetStatus{CurrentRevision: current, UpdateRevision: update},
		}
	}
	for name, tc := range map[string]struct {
		live    *appsv1.StatefulSet
		pending bool
		failure string
	}{
		"unchanged":          {live: sts("u", 3, "db1-rs0-1", "db1-rs0-1")},
		"spec changed":       {live: sts("u", 4, "db1-rs0-1", "db1-rs0-1"), failure: "generation 4, was 3"},
		"new revision":       {live: sts("u", 3, "db1-rs0-1", "db1-rs0-2"), failure: "new revision"},
		"replaced":           {live: sts("other", 1, "", ""), failure: "was replaced"},
		"gone":               {failure: "is gone"},
		"rolling, as before": {live: sts("u", 3, "db1-rs0-0", "db1-rs0-1"), pending: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := fakeBuilder()
			if tc.live != nil {
				b = b.WithObjects(tc.live)
			}
			pending, err := statefulSetSettled(t.Context(), b.Build(), rec)
			if tc.failure != "" {
				require.ErrorIs(t, err, report.ErrVerification)
				require.ErrorIs(t, err, steps.ErrStopWaiting)
				require.ErrorContains(t, err, tc.failure)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.pending, len(pending) > 0, "%v", pending)
		})
	}
}

func liveCRAt(generation int64, status map[string]any) *unstructured.Unstructured {
	u := object(psmdbGVK(), "db", "db1", map[string]any{"spec": map[string]any{"initImage": "percona/psmdb-operator:1.23.1"}})
	u.SetUID("cr")
	u.SetGeneration(generation)
	if status != nil {
		u.Object["status"] = status
	}
	return u
}

func TestCRSettled(t *testing.T) {
	t.Parallel()
	ref := kube.ObjRef{APIVersion: psmdbGVK().GroupVersion().String(), Kind: psmdbGVK().Kind, Namespace: "db", Name: "db1", UID: "cr"}
	for name, tc := range map[string]struct {
		live    *unstructured.Unstructured
		pending string
	}{
		"reconciled":          {live: liveCRAt(4, map[string]any{"state": "ready", "observedGeneration": int64(4)})},
		"no generation known": {live: liveCRAt(4, map[string]any{"state": "ready"})},
		// v1's operator reported ready for the spec before the pin.
		"stale":     {live: liveCRAt(5, map[string]any{"state": "ready", "observedGeneration": int64(4)}), pending: "its operator observed 4"},
		"not ready": {live: liveCRAt(4, map[string]any{"state": "initializing", "observedGeneration": int64(4)}), pending: `"initializing"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := fakeBuilder().WithObjects(tc.live).Build()
			pending, err := crSettled(t.Context(), c, ref)
			require.NoError(t, err)
			if tc.pending == "" {
				assert.Empty(t, pending)
				return
			}
			require.Len(t, pending, 1)
			assert.Contains(t, pending[0], tc.pending)
		})
	}
	_, err := crSettled(t.Context(), fakeBuilder().Build(), ref)
	require.ErrorIs(t, err, report.ErrVerification)
	require.ErrorIs(t, err, steps.ErrStopWaiting)
}

func TestPinsSet(t *testing.T) {
	t.Parallel()
	ref := kube.ObjRef{APIVersion: psmdbGVK().GroupVersion().String(), Kind: psmdbGVK().Kind, Namespace: "db", Name: "db1", UID: "cr"}
	pins := []state.PinRecord{{Object: ref, Field: "/spec/initImage", Image: "percona/psmdb-operator:1.23.1"}}
	c := fakeBuilder().WithObjects(liveCRAt(1, nil)).Build()
	require.NoError(t, pinsSet(t.Context(), c, pins))

	pins[0].Image = "percona/psmdb-operator:1.22.0"
	err := pinsSet(t.Context(), c, pins)
	require.ErrorIs(t, err, report.ErrVerification)
	require.ErrorContains(t, err, "not the pinned percona/psmdb-operator:1.22.0")
}

// operatorDeployment returns the Deployment of an operator running image
// in namespace, with env, Available, and a ready pod of it.
func operatorDeployment(namespace, image string, env []corev1.EnvVar, available bool) (*appsv1.Deployment, *corev1.Pod) {
	return operatorDeploymentPod(namespace, image, env, available, available)
}

// operatorDeploymentPod is operatorDeployment, with a pod ready or not.
func operatorDeploymentPod(namespace, image string, env []corev1.EnvVar, available, ready bool) (*appsv1.Deployment, *corev1.Pod) {
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "operator", Image: image, Env: env}}}
	status, podStatus := corev1.ConditionFalse, corev1.ConditionFalse
	if available {
		status = corev1.ConditionTrue
	}
	if ready {
		podStatus = corev1.ConditionTrue
	}
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "psmdb-operator"},
		Spec:       appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: spec}},
		Status:     appsv1.DeploymentStatus{Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: status}}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "psmdb-operator-0"},
		Spec:       spec,
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: podStatus}},
		},
	}
	return d, pod
}

func psmdbLock() *planfile.Lock {
	return &planfile.Lock{Extensions: []planfile.ChartLock{{Extension: "psmdb", OperatorVersion: "1.24.0", ProviderName: "percona-server-mongodb"}}}
}

func TestProviderOperatorsReady(t *testing.T) {
	t.Parallel()
	// A registry mirror under a path prefix (D7).
	mirrored := "harbor.example.com/dockerhub-proxy/percona/percona-server-mongodb-operator:1.24.0"
	watching := []corev1.EnvVar{{Name: watchNamespaceEnv, Value: "db1, db2"}}
	engines := map[inventory.Engine][]string{inventory.EnginePSMDB: {"db1", "db2"}}
	for name, tc := range map[string]struct {
		image     string
		env       []corev1.EnvVar
		available bool
		// notReady: the pod isn't Ready, CrashLoopBackOff say, though the
		// Deployment is still Available.
		notReady bool
		pending  string
	}{
		"ready":           {image: mirrored, env: watching, available: true},
		"pod not ready":   {image: mirrored, env: watching, available: true, notReady: true, pending: "no pod of the psmdb operator is ready"},
		"all namespaces":  {image: mirrored, available: true},
		"unavailable":     {image: mirrored, env: watching, pending: "isn't available"},
		"another version": {image: "percona/percona-server-mongodb-operator:1.23.1", available: true, pending: "no Deployment"},
		"another repository": {
			image: "example.com/percona-server-mongodb-operator:1.24.0", available: true, pending: "no Deployment",
		},
		"not watching": {
			image: mirrored, env: []corev1.EnvVar{{Name: watchNamespaceEnv, Value: "db1"}}, available: true,
			pending: "doesn't watch the namespace db2",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, pod := operatorDeploymentPod("providers", tc.image, tc.env, tc.available, tc.available && !tc.notReady)
			c := fakeBuilder().WithObjects(d, pod).Build()
			pending, err := providerOperatorsReady(t.Context(), c, psmdbLock(), "providers", engines)
			require.NoError(t, err)
			if tc.pending == "" {
				assert.Empty(t, pending)
				return
			}
			require.NotEmpty(t, pending)
			assert.Contains(t, pending[0], tc.pending)
		})
	}
}

func TestWatches(t *testing.T) {
	t.Parallel()
	deploy := func(env ...corev1.EnvVar) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "providers"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "operator", Env: env}},
			}}},
		}
	}
	own := corev1.EnvVar{Name: watchNamespaceEnv, ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"}}}
	assert.True(t, watches(deploy(), "db"), "unset")
	assert.True(t, watches(deploy(corev1.EnvVar{Name: watchNamespaceEnv}), "db"), "empty")
	assert.True(t, watches(deploy(corev1.EnvVar{Name: watchNamespaceEnv, Value: "a,db"}), "db"))
	assert.False(t, watches(deploy(corev1.EnvVar{Name: watchNamespaceEnv, Value: "a,dbx"}), "db"))
	assert.True(t, watches(deploy(own), "providers"), "its own namespace")
	assert.False(t, watches(deploy(own), "db"), "only its own namespace")
}

func TestIsProviderOperator(t *testing.T) {
	t.Parallel()
	pod := func(namespace, image string) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Image: image}}},
		}
	}
	ours := isProviderOperator(psmdbLock(), "providers")
	assert.True(t, ours(pod("providers", "percona/percona-server-mongodb-operator:1.24.0")))
	assert.True(t, ours(pod("providers", "registry.local:5000/mirror/percona/percona-server-mongodb-operator:v1.24.0")), "mirrored")
	assert.False(t, ours(pod("providers", "percona/percona-server-mongodb-operator:1.23.1")), "another version")
	assert.False(t, ours(pod("everest-system", "percona/percona-server-mongodb-operator:1.24.0")), "another namespace")
	assert.False(t, ours(pod("providers", "mirror/not-percona-server-mongodb-operator:1.24.0")), "another repository")

	assert.Equal(t, inventory.EnginePSMDB, operatorEngine(pod("x", "mirror.example.com/proxy/percona/percona-server-mongodb-operator:1.23.1")))
	assert.Empty(t, operatorEngine(pod("x", "percona/percona-server-mongodb:7.0")))
}

func TestOperatorGate(t *testing.T) {
	t.Parallel()
	_, provider := operatorDeployment("providers", "mirror/percona/percona-server-mongodb-operator:1.24.0", nil, true)
	_, v1 := operatorDeployment("everest-olm", "percona/percona-server-mongodb-operator:1.23.1", nil, true)
	v1.Name = "v1-operator"
	s := &switcher{o: Options{Poll: 20 * time.Millisecond}, operatorGate: 200 * time.Millisecond}

	// remove-olm: no Percona operator may run, whether the ledger records it
	// or not.
	var out bytes.Buffer
	c := fakeBuilder().WithObjects(v1).Build()
	err := s.noOperators(t.Context(), fakeContext(c, &out), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error()+out.String(), "everest-olm/v1-operator (psmdb)")

	// install-providers: the provider's operator of the locked version
	// runs, alone.
	c = fakeBuilder().WithObjects(v1, provider).Build()
	keep := isProviderOperator(psmdbLock(), "providers")
	err = s.noOperators(t.Context(), fakeContext(c, &out), keep)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "providers/")

	c = fakeBuilder().WithObjects(provider).Build()
	require.NoError(t, s.noOperators(t.Context(), fakeContext(c, &out), keep))
}

// TestNoOperatorsDeletesStuckPods: an operator pod deleted more than a
// margin ago, which still runs, as when it missed its SIGTERM, is deleted
// at once when its token is bound to it, however long its grace period,
// and the progress notes it; with a legacy token, or none, switch refuses,
// naming the node and when the kubelet kills it. One deleted just now is
// waited for.
func TestNoOperatorsDeletesStuckPods(t *testing.T) {
	t.Parallel()
	bound := corev1.Volume{Name: "kube-api-access-x", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
		Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token"}}},
	}}}
	legacy := corev1.Volume{Name: "token", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "operator-token"}}}
	stuck := time.Now().Add(-5 * time.Minute)
	for _, tc := range []struct {
		name      string
		deletedAt time.Time
		grace     int64
		volumes   []corev1.Volume
		// controller is the kind of the pod's controller, ReplicaSet by
		// default.
		controller string
		wantForce  bool
		wantErr    string
	}{
		{name: "past its grace period, with a bound token", deletedAt: stuck, grace: 30, volumes: []corev1.Volume{bound}, wantForce: true},
		{name: "within a long grace period, with a bound token", deletedAt: stuck, grace: 600, volumes: []corev1.Volume{bound}, wantForce: true},
		{
			name: "with a legacy token", deletedAt: stuck, grace: 600, volumes: []corev1.Volume{bound, legacy},
			wantErr: "still runs. Deleting the pod object wouldn't stop its operator: " +
				"it mounts the legacy service account token of Secret operator-token, which stays valid. " +
				"The kubelet on node-1 kills it at " + stuck.Add(600*time.Second).UTC().Format("15:04:05 UTC") +
				", when its grace period of 600s ends. Next: run switch again after that; if the pod still runs then, " +
				"restart the kubelet on node-1, or drain that node",
		},
		{name: "with no token", deletedAt: stuck, grace: 30, wantErr: "it has no bound service account token"},
		{name: "deleted just now", deletedAt: time.Now(), grace: 600, volumes: []corev1.Volume{bound}, wantErr: "(deleted at "},
		{
			name: "of a StatefulSet", deletedAt: stuck, grace: 30, volumes: []corev1.Volume{bound}, controller: "StatefulSet",
			wantErr: "(deleted at ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, p := operatorDeployment("everest", "percona/percona-xtradb-cluster-operator:1.20.0", nil, true)
			p.UID = "u1"
			p.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: cmp.Or(tc.controller, "ReplicaSet"), Name: "psmdb-operator-7d9", UID: "rs", Controller: new(true),
			}}
			p.Spec.NodeName = "node-1"
			p.Spec.Volumes = tc.volumes
			p.Finalizers = []string{"test/held"} // The fake client keeps a deleted object only with a finalizer.
			// The API server sets the deletionTimestamp to the end of the
			// grace period.
			p.DeletionTimestamp = &metav1.Time{Time: tc.deletedAt.Add(time.Duration(tc.grace) * time.Second)}
			p.DeletionGracePeriodSeconds = new(tc.grace)
			token := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: "everest", Name: "operator-token"},
				Type:       corev1.SecretTypeServiceAccountToken,
			}
			var forced []client.DeleteOption
			c := fakeBuilder().WithObjects(p, token).WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					forced = opts
					obj.SetFinalizers(nil) // Gone from the API.
					return c.Update(ctx, obj)
				},
			}).Build()
			var out bytes.Buffer
			sc := fakeContext(c, &out)
			sc.Progress = state.NewStore(c, "everest-system")
			s := &switcher{o: Options{Poll: 20 * time.Millisecond}, operatorGate: 200 * time.Millisecond}
			err := s.noOperators(t.Context(), sc, nil)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Nil(t, forced, "the pod object stays")
				return
			}
			require.NoError(t, err)
			opts := &client.DeleteOptions{}
			opts.ApplyOptions(forced)
			assert.Equal(t, ptr.To[int64](0), opts.GracePeriodSeconds)
			assert.Equal(t, types.UID("u1"), *opts.Preconditions.UID)
			assert.Contains(t, out.String(), fmt.Sprintf("delete the object of pod everest/psmdb-operator-0 (pxc) at once: deleted at %s, "+
				"it still runs on node-1, and its grace period of %ds ends only at %s",
				tc.deletedAt.UTC().Format("15:04:05 UTC"), tc.grace, p.DeletionTimestamp.UTC().Format("15:04:05 UTC"),
			))
			assert.Contains(t, out.String(), "its bound token is now rejected, so the operator can't act even if its process lingers")
			pr, err := sc.Progress.Load(t.Context())
			require.NoError(t, err)
			require.Len(t, pr.Notes, 1)
			assert.Contains(t, pr.Notes[0], "switch deleted the object of pod everest/psmdb-operator-0 (pxc), which still ran on node-1 after its deletion at")
		})
	}
}

func TestPinSettle(t *testing.T) {
	t.Parallel()
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "db1-cfg", UID: "u", Generation: 2}}
	c := fakeBuilder().WithObjects(sts).Build()
	s := &switcher{o: Options{Poll: 20 * time.Millisecond, PinSettle: 100 * time.Millisecond}}
	watch := []pinned{{sts: kube.ObjRef{APIVersion: "apps/v1", Kind: "StatefulSet", Namespace: "db", Name: "db1-cfg", UID: "u"}, generation: 2}}
	var out bytes.Buffer
	require.NoError(t, s.settle(t.Context(), fakeContext(c, &out), watch))

	// The operator rendered the StatefulSet again after the pin.
	sts.Generation = 3
	require.NoError(t, c.Update(t.Context(), sts))
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(sts), sts))
	require.Equal(t, int64(3), sts.Generation)
	err := s.settle(t.Context(), fakeContext(c, &out), watch)
	require.ErrorIs(t, err, report.ErrVerification)
	require.ErrorContains(t, err, "its pods roll")
}

func TestRemoveNamespaces(t *testing.T) {
	t.Parallel()
	helm := map[string]string{helmReleaseNameAnnotation: "everest", helmReleaseNamespaceAnnotation: "everest-system"}
	ns := func(name string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("u-" + name), Annotations: helm}}
	}
	ref := func(name string) kube.ObjRef {
		return kube.ObjRef{APIVersion: "v1", Kind: "Namespace", Name: name, UID: types.UID("u-" + name)}
	}
	// The user's pod in the monitoring namespace.
	userPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "mon", Name: "vmagent", UID: "p"}}
	c := fakeBuilder().WithObjects(ns("db"), ns("olm"), ns("mon"), ns("everest-system"), userPod).Build()

	workdir := t.TempDir()
	for _, name := range []string{"db", "olm", "mon", "everest-system"} {
		require.NoError(t, state.WriteFile(filepath.Join(workdir, exportNamespacesDir, name+".yaml"), []byte("{}")))
	}
	var out bytes.Buffer
	sc := fakeContext(c, &out)
	sc.Workdir = workdir
	sc.Lock = &planfile.Lock{V1: planfile.V1Lock{DBNamespaces: []string{"db"}}}
	s := &switcher{
		o: Options{SystemNamespace: "everest-system"},
		listKinds: func(*steps.Context) ([]schema.GroupVersionKind, error) {
			return []schema.GroupVersionKind{{Version: "v1", Kind: "Pod"}}, nil
		},
	}
	deleted, err := s.removeNamespaces(t.Context(), sc, []kube.ObjRef{ref("db"), ref("olm"), ref("mon"), ref("everest-system")}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"olm"}, deleted)

	// A DB namespace, empty of anything foreign, is the databases': kept.
	for _, name := range []string{"db", "mon", "everest-system"} {
		live := &corev1.Namespace{}
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: name}, live), name)
		assert.Empty(t, live.Annotations[helmReleaseNameAnnotation], "%s keeps Helm's ownership", name)
	}
	err = c.Get(t.Context(), client.ObjectKey{Name: "olm"}, &corev1.Namespace{})
	assert.True(t, apierrors.IsNotFound(err), "olm: %v", err)
}

func TestVerifyCRDs(t *testing.T) {
	t.Parallel()
	f := &fixture{workdir: t.TempDir()}
	lock := &planfile.Lock{Extensions: []planfile.ChartLock{f.chart(t, "provider-percona-server-mongodb", "0.7.0", "percona-server-mongodb", nil)}}
	chartCRD := &unstructured.Unstructured{}
	require.NoError(t, yaml.Unmarshal([]byte(testCRD), &chartCRD.Object))

	s := &switcher{}
	for name, tc := range map[string]struct {
		edit    func(*unstructured.Unstructured)
		failure string
	}{
		"the chart's": {},
		"v1's, older": {
			edit: func(u *unstructured.Unstructured) {
				versions, _, _ := unstructured.NestedSlice(u.Object, "spec", "versions")
				v := versions[0].(map[string]any) //nolint:forcetypeassert // the test's CRD
				unstructured.RemoveNestedField(v, "schema", "openAPIV3Schema", "properties", "spec", "properties", "size")
				require.NoError(t, unstructured.SetNestedSlice(u.Object, versions, "spec", "versions"))
			},
			failure: "isn't the chart's",
		},
		"gone": {failure: "read the CRD"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := fakeBuilder()
			if tc.failure != "read the CRD" {
				live := chartCRD.DeepCopy()
				if tc.edit != nil {
					tc.edit(live)
				}
				b = b.WithObjects(live)
			}
			sc := fakeContext(b.Build(), &bytes.Buffer{})
			sc.Lock, sc.Workdir = lock, f.workdir
			err := s.verifyCRDs(t.Context(), sc)
			if tc.failure == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.failure)
		})
	}
}

func TestDeleteAPIServices(t *testing.T) {
	t.Parallel()
	apiService := func(name string, uid types.UID, ns, svc string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: make(map[string]any)}
		u.SetGroupVersionKind(apiServiceGVK())
		u.SetName(name)
		u.SetUID(uid)
		if ns != "" {
			_ = unstructured.SetNestedField(u.Object, map[string]any{"namespace": ns, "name": svc}, "spec", "service")
		}
		return u
	}
	// OLM's packageserver, served from a namespace switch deleted; v1's
	// metrics, served by a Service of v1's manifest in the system
	// namespace; the user's, from a DB namespace; Kubernetes' own.
	olm := apiService("v1.packages.operators.coreos.com", "u1", "everest-olm", "packageserver-service")
	v1 := apiService("v1beta1.everest.example.com", "u2", "everest-system", "everest-metrics")
	user := apiService("v1beta1.custom.metrics.k8s.io", "u3", "db", "user-metrics")
	local := apiService("v1.apps", "u4", "", "")
	l := &state.Ledger{
		V1Releases: []state.ReleaseRecord{{Objects: []kube.ObjRef{
			{APIVersion: "v1", Kind: kindService, Namespace: "everest-system", Name: "everest-metrics"},
		}}},
	}
	for _, a := range []*unstructured.Unstructured{olm, v1, user, local} {
		l.APIServices = append(l.APIServices, kube.RefOf(a))
	}
	c := fakeBuilder().WithObjects(olm, v1, user, local).Build()
	var out bytes.Buffer
	require.NoError(t, deleteAPIServices(t.Context(), fakeContext(c, &out), l, []string{"everest-olm"}))
	for _, a := range []*unstructured.Unstructured{olm, v1} {
		err := c.Get(t.Context(), client.ObjectKeyFromObject(a), apiService("", "", "", ""))
		assert.True(t, apierrors.IsNotFound(err), "%s: %v", a.GetName(), err)
	}
	for _, a := range []*unstructured.Unstructured{user, local} {
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(a), apiService("", "", "", "")), "%s stays", a.GetName())
	}
}

func TestWaitSettledWaitsTheSettleTime(t *testing.T) {
	t.Parallel()
	ref := kube.ObjRef{APIVersion: psmdbGVK().GroupVersion().String(), Kind: psmdbGVK().Kind, Namespace: "db", Name: "db1", UID: "cr"}
	c := fakeBuilder().WithObjects(liveCRAt(1, map[string]any{"state": "ready", "observedGeneration": int64(1)})).Build()
	s := &switcher{
		o:              Options{Poll: 20 * time.Millisecond, Settle: 300 * time.Millisecond, ReadyTimeout: 10 * time.Second},
		operatorsCheck: func(context.Context, *steps.Context, *state.Ledger) ([]string, error) { return nil, nil },
	}
	l := &state.Ledger{PerconaCRs: []state.PerconaCRRecord{{ObjRef: ref, Engine: "psmdb"}}}
	start := time.Now()
	require.NoError(t, s.waitSettled(t.Context(), fakeContext(c, &bytes.Buffer{}), l))
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond, "settled at once")
}

func TestPinnedSetsWatchesEveryStatefulSet(t *testing.T) {
	t.Parallel()
	cr := kube.ObjRef{APIVersion: psmdbGVK().GroupVersion().String(), Kind: psmdbGVK().Kind, Namespace: "db", Name: "db1", UID: "cr"}
	sts := func(name string, uid types.UID, owner kube.ObjRef) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{
			Namespace: "db", Name: name, UID: uid, Generation: 2,
			OwnerReferences: []metav1.OwnerReference{controllerRef(owner)},
		}}
	}
	rs0, cfg := sts("db1-rs0", "s1", cr), sts("db1-cfg", "s2", cr)
	other := sts("db2-rs0", "s3", kube.ObjRef{APIVersion: cr.APIVersion, Kind: cr.Kind, Name: "db2", UID: "other"})
	c := fakeBuilder().WithObjects(rs0, cfg, other).Build()
	watch, err := pinnedSets(t.Context(), c, cr, rs0)
	require.NoError(t, err)
	names := make([]string, 0, len(watch))
	for _, w := range watch {
		names = append(names, w.sts.Name)
	}
	assert.ElementsMatch(t, []string{"db1-rs0", "db1-cfg"}, names)
}

func TestHandedOverService(t *testing.T) {
	t.Parallel()
	policy := corev1.IPFamilyPolicySingleStack
	live := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "everest-system", Name: "everest", UID: "u",
			Labels: map[string]string{
				"app.kubernetes.io/name": "everest", managedByLabel: helmManagedBy, "user": "kept",
				"app.kubernetes.io/instance": "everest", "kustomize.toolkit.fluxcd.io/name": "everest",
			},
			Annotations: map[string]string{
				helmReleaseNameAnnotation: "everest", helmReleaseNamespaceAnnotation: "everest-system",
				"argocd.argoproj.io/tracking-id":                    "everest:/Service:everest-system/everest",
				"service.beta.kubernetes.io/aws-load-balancer-type": "nlb",
			},
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeLoadBalancer, ClusterIP: "10.0.0.10", ClusterIPs: []string{"10.0.0.10"},
			IPFamilies: []corev1.IPFamily{corev1.IPv4Protocol}, IPFamilyPolicy: &policy,
			LoadBalancerIP: "203.0.113.7", ExternalTrafficPolicy: corev1.ServiceExternalTrafficPolicyLocal, HealthCheckNodePort: 31000,
			Ports:    []corev1.ServicePort{{Name: "https", Port: 443, NodePort: 30443, TargetPort: intstr.FromString("https")}},
			Selector: map[string]string{"app.kubernetes.io/name": "everest-server"},
		},
	}
	got := handedOverService(live)
	assert.Equal(t, types.UID("u"), got.UID, "the same Service")
	assert.Equal(t, corev1.ServiceTypeLoadBalancer, got.Spec.Type)
	assert.Equal(t, "10.0.0.10", got.Spec.ClusterIP)
	assert.Equal(t, int32(443), got.Spec.Ports[0].Port)
	assert.Equal(t, int32(30443), got.Spec.Ports[0].NodePort)
	assert.Equal(t, "203.0.113.7", got.Spec.LoadBalancerIP)
	assert.Equal(t, int32(31000), got.Spec.HealthCheckNodePort)
	assert.Equal(t, common.ServerSelectorLabels(), got.Spec.Selector, "v2's server")
	assert.Equal(t, intstr.FromInt32(common.ServerPort), got.Spec.Ports[0].TargetPort)
	assert.Equal(t, map[string]string{
		"app.kubernetes.io/name": "everest", "user": "kept", common.ServerServiceLabel: common.ServerServiceValue,
	}, got.Labels, "no Helm or GitOps marks, and v2's controller's")
	assert.Equal(t, map[string]string{"service.beta.kubernetes.io/aws-load-balancer-type": "nlb"}, got.Annotations)
	assert.Nil(t, gitops.Of(got), "no GitOps controller applies it any more")
	assert.Equal(t, "everest", live.Labels["app.kubernetes.io/instance"], "live is left as it is")
}

func TestProvidersTimeout(t *testing.T) {
	t.Parallel()
	o := Options{InstallTimeout: 5 * time.Minute}
	// Every extension may take its whole install timeout, after the gate.
	assert.Greater(t, providersTimeout(o), operatorGate+maxExtensions*(o.InstallTimeout+providerWait))
}

// TestNoV2FinalizerIsV1s fails when detach would strip a finalizer of v2:
// v1's group, everest.percona.com, means v1 only.
func TestNoV2FinalizerIsV1s(t *testing.T) {
	t.Parallel()
	for _, f := range v1test.V2Finalizers(t) {
		for _, kind := range []string{"DatabaseCluster", "BackupStorage", "MonitoringConfig", "Instance", "Backup"} {
			assert.False(t, v1Finalizer(kind, f), "detach would strip v2's finalizer %s from a %s", f, kind)
		}
		assert.False(t, backupFinalizer("", f), "detach would strip v2's finalizer %s from a backup", f)
	}
}

// TestOwnerChangeFollowsPlan checks that owner-audit removes from a backup
// credentials Secret the owner references its plan entry lists, and only
// those, while from any other object it removes every v1 owner.
func TestOwnerChangeFollowsPlan(t *testing.T) {
	t.Parallel()
	storage := metav1.OwnerReference{APIVersion: "everest.percona.com/v1alpha1", Kind: "BackupStorage", Name: "s3", UID: "bs"}
	db := metav1.OwnerReference{APIVersion: "everest.percona.com/v1alpha1", Kind: "DatabaseCluster", Name: "db1", UID: "dc"}
	user := metav1.OwnerReference{APIVersion: "example.com/v1", Kind: "Vault", Name: "v", UID: "vault"}
	secret := &metav1.PartialObjectMetadata{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: kindSecret},
		ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "s3-creds", UID: "s", OwnerReferences: []metav1.OwnerReference{storage, db, user}},
	}
	for name, tc := range map[string]struct {
		planned *planfile.SecretChange
		strip   []metav1.OwnerReference
	}{
		"not in the plan": {strip: []metav1.OwnerReference{storage, db}},
		"the plan removes the storage's": {
			planned: &planfile.SecretChange{RemoveOwnerReferences: []metav1.OwnerReference{storage}},
			strip:   []metav1.OwnerReference{storage},
		},
		"the plan removes none": {planned: &planfile.SecretChange{Labels: map[string]string{"a": "b"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ch, _ := changeOf(secret, "v1", tc.planned)
			assert.Equal(t, tc.strip, ch.strip)
			_, ops := ch.patch()
			if len(tc.strip) == 0 {
				for _, o := range ops {
					assert.NotEqual(t, pathOwnerReferences, o.Path, "the owner references are kept")
				}
				return
			}
			kept := slices.DeleteFunc(slices.Clone(secret.OwnerReferences), func(o metav1.OwnerReference) bool { return slices.Contains(tc.strip, o) })
			assert.Contains(t, ops, op{Op: opReplace, Path: pathOwnerReferences, Value: kept})
		})
	}
}

// TestOwnerAuditRefusesUnplannedOwner checks that owner-audit refuses, as
// a precondition and before it changes anything, a backup credentials
// Secret with an owner reference to a v1 object the plan doesn't remove:
// the garbage collector would delete it with that owner at finalize.
func TestOwnerAuditRefusesUnplannedOwner(t *testing.T) {
	t.Parallel()
	storage := metav1.OwnerReference{APIVersion: "everest.percona.com/v1alpha1", Kind: "BackupStorage", Name: "s3", UID: "bs"}
	feature := metav1.OwnerReference{APIVersion: "enginefeatures.everest.percona.com/v1alpha1", Kind: "SplitHorizonDNSConfig", Name: "dns", UID: "dns"}
	user := metav1.OwnerReference{APIVersion: "example.com/v1", Kind: "Vault", Name: "v", UID: "vault"}
	plan := &planfile.Plan{Secrets: planfile.Secrets{Changes: []planfile.SecretChange{{
		Namespace: "db", Name: "s3-creds", RemoveOwnerReferences: []metav1.OwnerReference{storage},
	}}}}
	for name, tc := range map[string]struct {
		owners  []metav1.OwnerReference
		refused string
	}{
		"only planned owners":      {owners: []metav1.OwnerReference{storage, user}},
		"a v1 owner after plan":    {owners: []metav1.OwnerReference{storage, feature}, refused: "Secret db/s3-creds: SplitHorizonDNSConfig dns"},
		"the planned owner absent": {owners: []metav1.OwnerReference{user}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "s3-creds", UID: "s", OwnerReferences: tc.owners}}
			c := fakeBuilder().WithObjects(secret).Build()
			err := CheckPlannedOwners(t.Context(), c, plan)
			if tc.refused == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, report.ErrPrecondition)
			require.ErrorContains(t, err, tc.refused)

			sc := fakeContext(c, &bytes.Buffer{})
			sc.Plan = plan
			s := &switcher{listKinds: func(*steps.Context) ([]schema.GroupVersionKind, error) { return nil, nil }}
			err = s.ownerAudit(t.Context(), sc)
			require.ErrorIs(t, err, report.ErrPrecondition)
			got := &corev1.Secret{}
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(secret), got))
			assert.Equal(t, tc.owners, got.OwnerReferences, "owner-audit changed nothing")
			require.ErrorIs(t, s.verifyOwnerAudit(t.Context(), sc), report.ErrPrecondition)
		})
	}
}

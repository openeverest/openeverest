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

package rollback

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

func webhook(name string, created time.Time, owner *appsv1.Deployment, ns, svc string) *admissionregistrationv1.ValidatingWebhookConfiguration {
	w := &admissionregistrationv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name), CreationTimestamp: metav1.NewTime(created)},
		Webhooks: []admissionregistrationv1.ValidatingWebhook{{
			Name:         name + ".example.com",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{Namespace: ns, Name: svc}},
		}},
	}
	if owner != nil {
		w.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: owner.Name, UID: owner.UID}}
	}
	return w
}

func deployment(ns, name string, uid types.UID) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid}}
}

func crd(group, plural, kind string, created time.Time) *unstructured.Unstructured {
	u := obj("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", plural+"."+group, types.UID(plural+"."+group))
	u.SetCreationTimestamp(metav1.NewTime(created))
	u.Object["spec"] = map[string]any{
		"group": group, "names": map[string]any{"kind": kind, "plural": plural},
		"versions": []any{map[string]any{"name": "v1alpha1", "served": true, "storage": true}},
	}
	return u
}

// TestDeleteV2CRDs: v2's CRDs created since switch are deleted when
// empty; v1's, and older ones, are kept; one that holds objects fails the
// step, naming it.
func TestDeleteV2CRDs(t *testing.T) {
	t.Parallel()

	switchStarted := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	after, before := switchStarted.Add(time.Minute), switchStarted.Add(-time.Hour)
	instances := crd("core.openeverest.io", "instances", "Instance", after)
	providers := crd("core.openeverest.io", "providers", "Provider", after)
	v1CRD := crd("everest.percona.com", "databaseclusters", "DatabaseCluster", after)
	older := crd("backup.openeverest.io", "backups", "Backup", before)
	o := (&fakeHelm{}).options(Options{SwitchStarted: switchStarted})
	run := stepByID(t, o, StepDeleteV2Leftovers)

	f := newFixture(t, nil, instances, v1CRD, older)
	require.NoError(t, run(t.Context(), f))
	gone := func(u *unstructured.Unstructured) bool {
		_, err := kube.Get(t.Context(), f.c, u.GroupVersionKind(), "", u.GetName())
		return apierrors.IsNotFound(err)
	}
	assert.True(t, gone(instances), "v2's, empty")
	assert.False(t, gone(v1CRD), "v1's")
	assert.False(t, gone(older), "older than switch")

	f = newFixture(t, nil, providers, obj("core.openeverest.io/v1alpha1", "Provider", "", "psmdb", "p-1"))
	err := run(t.Context(), f)
	require.ErrorContains(t, err, "providers.core.openeverest.io (1)")
	_, err = kube.Get(t.Context(), f.c, providers.GroupVersionKind(), "", providers.GetName())
	require.NoError(t, err, "kept while it holds objects")
}

// TestDeleteV2Leftovers: the webhook configuration a v2 operator created
// at run time is deleted once its owner Deployment is gone, even while
// the garbage collector hasn't deleted its Service yet; any other is left
// alone. verify fails while one is left.
func TestDeleteV2Leftovers(t *testing.T) {
	t.Parallel()

	switchStarted := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	after := switchStarted.Add(time.Minute)
	gone := deployment(sysNS, "percona-xtradb-cluster-operator", "d-gone")
	alive := deployment(sysNS, "percona-server-mongodb-operator", "d-alive")
	v1Operator := deployment("everest", "percona-xtradb-cluster-operator", "d-v1")
	orphaned := webhook("percona-xtradbcluster-webhook", after, gone, sysNS, "percona-xtradb-cluster-operator")
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "percona-xtradb-cluster-operator"}}
	running := webhook("running", after, alive, sysNS, "percona-server-mongodb-operator")
	ofV1 := webhook("of-v1", after, deployment("everest", "gone-v1", "d-x"), "everest", "gone-v1")
	chart := webhook("chart", after, nil, sysNS, "everest-operator")
	broken := webhook("broken", after, nil, sysNS, "gone")
	older := webhook("older", switchStarted.Add(-time.Hour), nil, sysNS, "gone")
	l := &state.Ledger{V2Releases: []state.ReleaseRecord{{Name: "percona-xtradb-cluster", Namespace: sysNS, Chart: "percona-xtradb-cluster"}}}
	certs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "pxc-webhook-ssl", UID: "certs", CreationTimestamp: metav1.NewTime(after)}}
	v1Certs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "everest", Name: "pxc-webhook-ssl", UID: "v1-certs", CreationTimestamp: metav1.NewTime(after)}}
	tokens := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "everest-auth-tokens", UID: "tokens", CreationTimestamp: metav1.NewTime(after)}}
	f := newFixture(t, l, orphaned, svc, running, alive, ofV1, v1Operator, chart, broken, older, certs, v1Certs, tokens,
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "everest-operator"}},
	)
	o := (&fakeHelm{}).options(Options{SwitchStarted: switchStarted})

	require.True(t, slices.ContainsFunc(Steps(o), func(s steps.Step) bool { return s.ID == StepDeleteV2Leftovers && s.AlwaysRun }), "re-runs reach it")
	require.NoError(t, stepByID(t, o, StepDeleteV2Leftovers)(t.Context(), f))
	assert.Contains(t, f.out.String(), "delete ValidatingWebhookConfiguration percona-xtradbcluster-webhook")
	got := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(orphaned), got)), "the orphaned webhook is gone")
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(certs), &corev1.Secret{})), "the PXC operator's certificate of v2 is gone")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(v1Certs), &corev1.Secret{}), "v1's PXC operator's is kept")
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(tokens), &corev1.Secret{})), "v2's server's token registry is gone")
	for _, kept := range []client.Object{running, ofV1, chart, broken, older} {
		require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(kept), got), "%s is kept", kept.GetName())
	}

	err := stepByID(t, o, StepVerify)(t.Context(), f)
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "ValidatingWebhookConfiguration broken (it calls everest-system/gone")
	assert.NotContains(t, err.Error(), "older", "it predates switch")
}

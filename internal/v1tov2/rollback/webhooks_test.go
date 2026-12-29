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
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/common"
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
		"versions": []any{map[string]any{
			"name": crdVersion(group), "served": true, "storage": true,
			"schema": map[string]any{"openAPIV3Schema": map[string]any{"type": "object", "x-kubernetes-preserve-unknown-fields": true}},
		}},
	}
	return u
}

// crdVersion is the version a CRD of group serves: v1 for OpenEverest v2,
// v1alpha1 for Everest v1.
func crdVersion(group string) string {
	if strings.HasSuffix(group, ".openeverest.io") {
		return "v1"
	}
	return "v1alpha1"
}

// setVersion sets key of the version of u, a CRD that crd returned.
func setVersion(t *testing.T, u *unstructured.Unstructured, key string, value any) {
	t.Helper()
	versions, _, err := unstructured.NestedSlice(u.Object, "spec", "versions")
	require.NoError(t, err)
	m, ok := versions[0].(map[string]any)
	require.True(t, ok)
	m[key] = value
	require.NoError(t, unstructured.SetNestedSlice(u.Object, versions, "spec", "versions"))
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

	assert.Equal(t, []string{"patch /" + instances.GetName(), "delete /" + instances.GetName()}, f.writes.list(), "frozen, then deleted")

	f = newFixture(t, nil, providers, obj("core.openeverest.io/v1", "Provider", "", "psmdb", "p-1"))
	err := run(t.Context(), f)
	require.ErrorContains(t, err, "providers.core.openeverest.io (1)")
	_, err = kube.Get(t.Context(), f.c, providers.GroupVersionKind(), "", providers.GetName())
	require.NoError(t, err, "kept while it holds objects")
	assert.Empty(t, f.writes.list(), "nor frozen")
}

// TestDeleteV2CRDsFailsClosed: a CRD whose objects can't be counted, as
// it serves no version or has no storage version, fails the step and is
// kept; so is one an object of which was created before its freeze held,
// which is unfrozen so that the object can be changed and deleted; so is
// one whose freeze the API server doesn't prove. A CRD a crashed run left
// frozen while it holds objects is unfrozen too.
func TestDeleteV2CRDsFailsClosed(t *testing.T) {
	t.Parallel()

	switchStarted := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	o := (&fakeHelm{}).options(Options{SwitchStarted: switchStarted})
	run := stepByID(t, o, StepDeleteV2Leftovers)
	kept := func(f *fixture, u *unstructured.Unstructured) *unstructured.Unstructured {
		got, err := kube.Get(t.Context(), f.c, u.GroupVersionKind(), "", u.GetName())
		require.NoError(t, err, "%s is kept", u.GetName())
		return got
	}

	unserved := crd("core.openeverest.io", "providers", "Provider", switchStarted.Add(time.Minute))
	setVersion(t, unserved, "served", false)
	f := newFixture(t, nil, unserved)
	require.ErrorContains(t, run(t.Context(), f), "the CRD providers.core.openeverest.io serves no version, so its objects can't be counted")
	kept(f, unserved)

	noStorage := crd("core.openeverest.io", "providers", "Provider", switchStarted.Add(time.Minute))
	setVersion(t, noStorage, "storage", false)
	f = newFixture(t, nil, noStorage)
	require.ErrorContains(t, run(t.Context(), f), "the CRD providers.core.openeverest.io has no storage version")
	kept(f, noStorage)
	assert.Empty(t, f.writes.list())

	racing := crd("core.openeverest.io", "providers", "Provider", switchStarted.Add(time.Minute))
	f = newFixture(t, nil, racing)
	watching, ok := f.c.(client.WithWatch)
	require.True(t, ok)
	var once sync.Once
	f.sc.Client = interceptor.NewClient(watching, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, o client.Object, p client.Patch, opts ...client.PatchOption) error {
			// A Provider is created while the freeze is on its way.
			once.Do(func() {
				require.NoError(t, c.Create(ctx, obj("core.openeverest.io/v1", "Provider", "", "late", "p-late")))
			})
			return c.Patch(ctx, o, p, opts...)
		},
	})
	require.ErrorContains(t, run(t.Context(), f), "providers.core.openeverest.io (1)")
	isFrozen := func(f *fixture, u *unstructured.Unstructured) bool {
		versions, _, _ := unstructured.NestedSlice(kept(f, u).Object, "spec", "versions")
		return strings.Contains(fmt.Sprint(versions), freezeMessage)
	}
	assert.False(t, isFrozen(f, racing), "unfrozen, so that the Provider can be changed and deleted")
	assert.Contains(t, f.out.String(), "unfreeze the CRD providers.core.openeverest.io")

	leftFrozen := crd("core.openeverest.io", "providers", "Provider", switchStarted.Add(time.Minute))
	f = newFixture(t, nil, leftFrozen, obj("core.openeverest.io/v1", "Provider", "", "psmdb", "p-1"))
	require.NoError(t, freezeCRD(t.Context(), f.sc, leftFrozen))
	require.ErrorContains(t, run(t.Context(), f), "providers.core.openeverest.io (1)")
	assert.False(t, isFrozen(f, leftFrozen), "a crashed run's freeze is removed")

	unproven := crd("core.openeverest.io", "providers", "Provider", switchStarted.Add(time.Minute))
	f = newFixture(t, nil, unproven)
	watching, ok = f.c.(client.WithWatch)
	require.True(t, ok)
	f.sc.Client = interceptor.NewClient(watching, interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return nil // an API server that hasn't seen the freeze
		},
	})
	quick := (&fakeHelm{}).options(Options{SwitchStarted: switchStarted, CRDFreezeTimeout: time.Second})
	err := stepByID(t, quick, StepDeleteV2Leftovers)(t.Context(), f)
	require.ErrorContains(t, err, "the freeze of the CRD providers.core.openeverest.io doesn't hold after 1s, so it isn't deleted")
	require.ErrorContains(t, err, "a dry-run create passed")
	kept(f, unproven)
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
	// A Deployment of the same name created again is another owner.
	recreated := deployment(sysNS, "recreated-operator", "d-new")
	ofOldOwner := webhook("of-old-owner", after, deployment(sysNS, "recreated-operator", "d-old"), sysNS, "recreated-operator")
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "percona-xtradb-cluster-operator"}}
	running := webhook("running", after, alive, sysNS, "percona-server-mongodb-operator")
	ofV1 := webhook("of-v1", after, deployment("everest", "gone-v1", "d-x"), "everest", "gone-v1")
	chart := webhook("chart", after, nil, sysNS, "everest-operator")
	broken := webhook("broken", after, nil, sysNS, "gone")
	older := webhook("older", switchStarted.Add(-time.Hour), nil, sysNS, "gone")
	l := &state.Ledger{V2Releases: []state.ReleaseRecord{{Name: "percona-xtradb-cluster", Namespace: sysNS, Chart: "percona-xtradb-cluster"}}}
	certs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "pxc-webhook-ssl", UID: "certs", CreationTimestamp: metav1.NewTime(after)}}
	v1Certs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "everest", Name: "pxc-webhook-ssl", UID: "v1-certs", CreationTimestamp: metav1.NewTime(after)}}
	tokens := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: common.EverestAuthTokensSecretName, UID: "tokens", CreationTimestamp: metav1.NewTime(after)}}
	lease := func(name, holder string, created time.Time) *coordinationv1.Lease {
		return &coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: name, UID: types.UID(name), CreationTimestamp: metav1.NewTime(created)},
			Spec:       coordinationv1.LeaseSpec{HolderIdentity: new(holder + "_0b8e")},
		}
	}
	staleLease := lease("08db1feb.percona.com", "pxc-operator-gone", after)
	heldLease := lease("08db0feb.percona.com", "psmdb-operator-0", after)
	olderLease := lease("08db3feb.percona.com", "pg-operator-gone", switchStarted.Add(-time.Hour))
	// Its holder pod is gone, but it was just renewed: another holder may
	// use that name.
	renewedLease := lease("08db2feb.percona.com", "gone-too", after)
	renewedLease.Spec.RenewTime = &metav1.MicroTime{Time: time.Now()}
	renewedLease.Spec.LeaseDurationSeconds = new(int32(60))
	otherLease := lease("openeverest-v1-to-v2", "host", after)
	holderPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "psmdb-operator-0"}}
	f := newFixture(t, l, orphaned, recreated, ofOldOwner, svc, running, alive, ofV1, v1Operator, chart, broken, older, certs, v1Certs, tokens,
		staleLease, heldLease, olderLease, otherLease, renewedLease, holderPod,
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "everest-operator"}},
	)
	o := (&fakeHelm{}).options(Options{SwitchStarted: switchStarted})

	require.True(t, slices.ContainsFunc(Steps(o), func(s steps.Step) bool { return s.ID == StepDeleteV2Leftovers && s.AlwaysRun }), "re-runs reach it")
	require.NoError(t, stepByID(t, o, StepDeleteV2Leftovers)(t.Context(), f))
	assert.Contains(t, f.out.String(), "delete ValidatingWebhookConfiguration percona-xtradbcluster-webhook")
	got := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(orphaned), got)), "the orphaned webhook is gone")
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(ofOldOwner), got)), "its owner was created again: it is gone too")
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(certs), &corev1.Secret{})), "the PXC operator's certificate of v2 is gone")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(v1Certs), &corev1.Secret{}), "v1's PXC operator's is kept")
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(tokens), &corev1.Secret{})), "v2's server's token registry is gone")
	err := f.c.Get(t.Context(), client.ObjectKeyFromObject(staleLease), &coordinationv1.Lease{})
	assert.True(t, apierrors.IsNotFound(err), "the Lease of v2's gone PXC operator is gone")
	assert.Contains(t, f.out.String(), "delete the Lease everest-system/08db1feb.percona.com: v2's operator, which held it, is gone")
	for _, kept := range []client.Object{heldLease, olderLease, otherLease, renewedLease} {
		require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(kept), &coordinationv1.Lease{}), "the Lease %s is kept", kept.GetName())
	}
	for _, kept := range []client.Object{running, ofV1, chart, broken, older} {
		require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(kept), got), "%s is kept", kept.GetName())
	}

	err = stepByID(t, o, StepVerify)(t.Context(), f)
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "ValidatingWebhookConfiguration broken (it calls everest-system/gone")
	assert.NotContains(t, err.Error(), "older", "it predates switch")
}

// TestDeleteRunTimeLeasesKeepsATakenLease: a new holder that takes the
// Lease between rollback's read and its delete changes its
// resourceVersion: the delete fails on its precondition, and the Lease
// stays.
func TestDeleteRunTimeLeasesKeepsATakenLease(t *testing.T) {
	t.Parallel()
	switchStarted := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "08db1feb.percona.com", CreationTimestamp: metav1.NewTime(switchStarted.Add(time.Minute))},
		Spec:       coordinationv1.LeaseSpec{HolderIdentity: new("pxc-operator-gone_0b8e")},
	}
	l := &state.Ledger{V2Releases: []state.ReleaseRecord{{Name: "percona-xtradb-cluster", Namespace: sysNS, Chart: "percona-xtradb-cluster"}}}
	f := newFixture(t, l, lease)
	taken := false
	sc := *f.sc
	inner, ok := f.c.(client.WithWatch)
	require.True(t, ok)
	sc.Client = interceptor.NewClient(inner, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if _, ok := obj.(*coordinationv1.Lease); ok && !taken {
				taken = true
				got := &coordinationv1.Lease{}
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), got))
				got.Spec.HolderIdentity = new("pxc-operator-new_9f1c")
				require.NoError(t, c.Update(ctx, got))
			}
			return c.Delete(ctx, obj, opts...)
		},
	})

	r := &rollback{o: Options{SwitchStarted: switchStarted}}
	require.NoError(t, r.deleteRunTimeLeases(t.Context(), &sc, l))
	got := &coordinationv1.Lease{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(lease), got), "the taken Lease stays")
	assert.Equal(t, "pxc-operator-new_9f1c", *got.Spec.HolderIdentity)
	assert.NotContains(t, f.out.String(), "delete the Lease")
}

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
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

func TestMain(m *testing.M) {
	kubetest.Main(m)
}

var pxcGVK = schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBCluster"} //nolint:gochecknoglobals // a constant GVK.

// v1Manager is the field manager of v1's writes to the custom resource.
const v1Manager = "everest-operator"

// TestHandoverRollsOnce checks, on a real API server, that adoption
// changes the spec of the custom resource once, in the provider's first
// apply, whether the handover or the provider sets the controller first:
// the operator then rolls the pods once. The v1 fields v2 doesn't render
// (a storage, the schedule, PMM, and PXC's PITR on the storage that goes)
// leave in that apply.
func TestHandoverRollsOnce(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	_, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{Paths: []string{"testdata/pxc-crd.yaml"}})
	require.NoError(t, err)
	c := kubetest.Client(t, cfg)

	for _, order := range []struct {
		name          string
		providerFirst bool
	}{
		{name: "the handover sets the controller first"},
		{name: "the provider sets the controller first", providerFirst: true},
	} {
		for _, pitr := range []struct {
			name string
			// rendered is the PITR the provider renders.
			rendered map[string]any
		}{
			{name: "PITR on, on the provider's storage", rendered: map[string]any{"enabled": true, "storageName": "s3-main"}},
			{name: "PITR off", rendered: map[string]any{"enabled": false}},
		} {
			t.Run(order.name+", "+pitr.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				ns := kubetest.Namespace(t, c)
				d, ref := pxcAdoption(ctx, t, c, ns)
				var out bytes.Buffer
				store := state.NewStore(c, ns)
				_, err := store.Update(ctx, func(p *state.Progress) error {
					p.MigrationID, p.State = migration, state.StateAdopting
					return nil
				})
				require.NoError(t, err)
				sc := &steps.Context{Client: c, Progress: store, Out: steps.NewPrinter(&out, false, nil)}
				a := &adoption{db: d, opts: testOptions(), res: &Result{}}

				before := generation(ctx, t, c, ns)
				require.NoError(t, a.giveV1Fields(ctx, sc))
				assert.Equal(t, before, generation(ctx, t, c, ns), "giving the fields to the provider changes no spec")
				assert.Contains(t, out.String(), "give /spec/pmm/enabled (set to false: the database isn't monitored under v2) to provider-percona-xtradb-cluster")

				in := instanceStandIn(ctx, t, c, ns)
				apply := func() { providerApply(ctx, t, c, ns, in, pitr.rendered, "v2") }
				if order.providerFirst {
					apply()
				}
				at, err := a.handOver(ctx, sc, in, ref)
				require.NoError(t, err)
				require.NoError(t, a.recordHandover(ctx, sc, in, at))
				require.NotNil(t, a.res.HandoverAt)
				recorded := *a.res.HandoverAt
				if order.providerFirst {
					assert.Contains(t, out.String(), "is controlled by the Instance already")
					assert.True(t, at.IsZero(), "no handover patch")
					assert.True(t, recorded.Equal(&metav1.Time{Time: in.GetCreationTimestamp().Time}), "the Instance's creation, which is no later than the provider's takeover")
				} else {
					assert.False(t, at.IsZero(), "the handover time is the server's")
					assert.Equal(t, before, generation(ctx, t, c, ns), "the handover changes no spec")
					apply()
				}
				apply() // The provider's next apply changes nothing.

				cr := pxc(ctx, t, c, ns)
				assert.Equal(t, before+1, cr.GetGeneration(), "the spec changes once: the pods roll once")
				_, has, _ := unstructured.NestedFieldNoCopy(cr.Object, "spec", "pmm", "enabled")
				assert.False(t, has, "PMM is off")
				storages, _, _ := unstructured.NestedMap(cr.Object, "spec", "backup", "storages")
				assert.Equal(t, []string{"s3-main"}, keys(storages), "v1's PITR storage is gone")
				_, has, _ = unstructured.NestedFieldNoCopy(cr.Object, "spec", "backup", "schedule")
				assert.False(t, has, "v1's schedule is gone")
				got, _, _ := unstructured.NestedMap(cr.Object, "spec", "backup", "pitr")
				assert.Equal(t, pitr.rendered, got, "the PITR is the provider's")
				paths, _ := d.v1Fields(cr)
				assert.Empty(t, paths, "no v1 field is left to remove")
				owner := metav1.GetControllerOf(cr)
				require.NotNil(t, owner)
				assert.Equal(t, in.GetUID(), owner.UID)

				// A resume after the provider applied a change, a second
				// later: the server moves the provider's managed fields'
				// time, not the handover's.
				time.Sleep(1100 * time.Millisecond)
				providerApply(ctx, t, c, ns, in, pitr.rendered, "v2-again")
				again, err := a.handOver(ctx, sc, in, ref)
				require.NoError(t, err)
				assert.False(t, again.After(at), "the handover time doesn't move")
				require.NoError(t, a.recordHandover(ctx, sc, in, again))
				assert.True(t, recorded.Equal(a.res.HandoverAt), "the recorded handover time doesn't move")
			})
		}
	}
}

// pxcAdoption creates v1's PXC cluster orders in ns, monitored and with
// PITR on its own storage, and returns its adoption by an unmonitored
// Instance, and its handover reference.
func pxcAdoption(ctx context.Context, t *testing.T, c client.Client, ns string) (*Database, kube.ObjRef) {
	t.Helper()
	storage := func(bucket string) map[string]any {
		return map[string]any{"type": "s3", "s3": map[string]any{"bucket": bucket}}
	}
	cr := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"pxc": map[string]any{"labels": map[string]any{"v1": "yes"}},
		"pmm": map[string]any{"enabled": true, "image": "percona/pmm-client:3", "serverHost": "pmm"},
		"backup": map[string]any{
			"pitr":     map[string]any{"enabled": true, "storageName": "s3-main-pitr"},
			"storages": map[string]any{"s3-main": storage("b/orders"), "s3-main-pitr": storage("b/orders/pitr")},
			"schedule": []any{map[string]any{"name": "daily", "schedule": "0 0 * * *", "storageName": "s3-main"}},
		},
	}}}
	cr.SetGroupVersionKind(pxcGVK)
	cr.SetNamespace(ns)
	cr.SetName("orders")
	require.NoError(t, c.Create(ctx, cr, client.FieldOwner(v1Manager)))

	in := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"providerRef": map[string]any{"name": "percona-xtradb-cluster"},
	}}}
	in.SetGroupVersionKind(InstanceGVK())
	in.SetNamespace(ns)
	in.SetName("orders")
	ref := kube.ObjRef{APIVersion: pxcGVK.GroupVersion().String(), Kind: pxcGVK.Kind, Namespace: ns, Name: "orders", UID: cr.GetUID()}
	return &Database{
		Plan: planfile.DatabasePlan{
			Namespace: ns, Name: "orders", Engine: "pxc",
			Handover:   []kube.ObjRef{ref},
			StripPaths: []string{"/spec/backup/storages/s3-main-pitr", "/spec/backup/schedule"},
		},
		Instance: in,
	}, ref
}

// instanceStandIn returns an object to make the controller of the custom
// resource, as the Instance: the test's API server has no Instance CRD,
// and no garbage collector.
func instanceStandIn(ctx context.Context, t *testing.T, c client.Client, ns string) *unstructured.Unstructured {
	t.Helper()
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "orders-instance"}}
	require.NoError(t, c.Create(ctx, cm))
	in := &unstructured.Unstructured{}
	in.SetGroupVersionKind(InstanceGVK())
	in.SetNamespace(ns)
	in.SetName("orders")
	in.SetUID(cm.GetUID())
	in.SetCreationTimestamp(cm.GetCreationTimestamp())
	return in
}

// providerApply applies what the PXC provider renders for the Instance in:
// its controller reference, its labels, its storage and pitr, and no PMM.
func providerApply(ctx context.Context, t *testing.T, c client.Client, ns string, in *unstructured.Unstructured, pitr map[string]any, label string) {
	t.Helper()
	ref := controllerRef(in)
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"pxc": map[string]any{"labels": map[string]any{"app.kubernetes.io/managed-by": label}},
		"backup": map[string]any{
			"pitr":     pitr,
			"storages": map[string]any{"s3-main": map[string]any{"type": "s3", "s3": map[string]any{"bucket": "b/orders"}}},
		},
	}}}
	obj.SetGroupVersionKind(pxcGVK)
	obj.SetNamespace(ns)
	obj.SetName("orders")
	obj.SetOwnerReferences([]metav1.OwnerReference{ref})
	require.NoError(t, c.Apply(ctx, client.ApplyConfigurationFromUnstructured(obj),
		client.FieldOwner("provider-percona-xtradb-cluster"), client.ForceOwnership,
	))
}

func pxc(ctx context.Context, t *testing.T, c client.Client, ns string) *unstructured.Unstructured {
	t.Helper()
	cr, err := kube.Get(ctx, c, pxcGVK, ns, "orders")
	require.NoError(t, err)
	return cr
}

func generation(ctx context.Context, t *testing.T, c client.Client, ns string) int64 {
	t.Helper()
	return pxc(ctx, t, c, ns).GetGeneration()
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestGiveFields(t *testing.T) {
	t.Parallel()
	now := metav1.Now()
	fields := metav1.NewFieldsV1
	entries := []metav1.ManagedFieldsEntry{
		{
			Manager: v1Manager, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "pxc.percona.com/v1", FieldsType: "FieldsV1",
			FieldsV1: fields(`{"f:spec":{"f:pmm":{".":{},"f:enabled":{},"f:image":{}},"f:backup":{"f:storages":{"f:s3-main":{"f:type":{}},"f:s3-main-pitr":{".":{},"f:type":{}}}}}}`),
		},
		{
			Manager: "kubectl", Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "pxc.percona.com/v1", FieldsType: "FieldsV1",
			FieldsV1: fields(`{"f:spec":{"f:pmm":{"f:enabled":{}}}}`),
		},
		{
			Manager: "provider-percona-xtradb-cluster", Operation: metav1.ManagedFieldsOperationApply, APIVersion: "pxc.percona.com/v1", FieldsType: "FieldsV1",
			FieldsV1: fields(`{"f:spec":{"f:pxc":{"f:labels":{}}}}`),
		},
	}
	got, err := giveFields(entries, "pxc.percona.com/v1", "provider-percona-xtradb-cluster",
		[]string{"/spec/pmm/enabled", "/spec/backup/storages/s3-main-pitr", "/spec/backup/schedule"}, now,
	)
	require.NoError(t, err)
	require.Len(t, got, 2, "kubectl owned nothing else: its entry goes")
	assert.Equal(t, v1Manager, got[0].Manager)
	assert.JSONEq(t, `{"f:spec":{"f:pmm":{".":{},"f:image":{}},"f:backup":{"f:storages":{"f:s3-main":{"f:type":{}}}}}}`, string(got[0].FieldsV1.GetRawBytes()))
	assert.Equal(t, "provider-percona-xtradb-cluster", got[1].Manager)
	assert.JSONEq(t, `{"f:spec":{"f:pxc":{"f:labels":{}},"f:pmm":{"f:enabled":{}},`+
		`"f:backup":{"f:storages":{"f:s3-main-pitr":{".":{},"f:type":{}}},"f:schedule":{}}}}`, string(got[1].FieldsV1.GetRawBytes()),
	)
	assert.Nil(t, got[1].Time, "the provider's entry keeps its time")

	again, err := giveFields(got, "pxc.percona.com/v1", "provider-percona-xtradb-cluster",
		[]string{"/spec/pmm/enabled", "/spec/backup/storages/s3-main-pitr", "/spec/backup/schedule"}, now,
	)
	require.NoError(t, err)
	same, err := sameEntries(got, again)
	require.NoError(t, err)
	assert.True(t, same, "giving them again changes nothing")

	fresh, err := giveFields(entries[:1], "pxc.percona.com/v1", "provider-percona-xtradb-cluster", []string{"/spec/pmm/enabled"}, now)
	require.NoError(t, err)
	require.Len(t, fresh, 2)
	assert.Equal(t, metav1.ManagedFieldsOperationApply, fresh[1].Operation)
	assert.Equal(t, &now, fresh[1].Time)
	assert.JSONEq(t, `{"f:spec":{"f:pmm":{"f:enabled":{}}}}`, string(fresh[1].FieldsV1.GetRawBytes()))
}

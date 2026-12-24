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
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// v1Manager is the field manager of v1's writes to the custom resource.
const v1Manager = "everest-operator"

// adoptionCase is a v1 cluster of an engine, and what its provider renders
// for an unmonitored Instance: PMM goes, as do v1's backup fields the
// Instance doesn't have.
type adoptionCase struct {
	name     string
	engine   string
	provider string
	strip    []string
	// v1 is the spec v1 left; rendered, the spec the provider applies,
	// given label, which changes the spec in each apply that changes it.
	v1       map[string]any
	rendered func(label string) map[string]any
	// check checks the spec the provider's apply left.
	check func(t *testing.T, spec map[string]any)
}

func s3(bucket string) map[string]any {
	return map[string]any{"type": "s3", "s3": map[string]any{"bucket": bucket, "credentialsSecret": "s3", "region": "us-east-1"}}
}

// adoptionCases are a cluster of each engine, as v1 leaves them, with
// the CRDs of the operators v2 runs.
func adoptionCases() []adoptionCase {
	pxc := func(name string, pitr map[string]any) adoptionCase {
		return adoptionCase{
			name: name, engine: "pxc", provider: "percona-xtradb-cluster",
			strip: []string{"/spec/backup/storages/s3-main-pitr", "/spec/backup/schedule"},
			v1: map[string]any{
				"crVersion": "1.19.1", "secretsName": "orders-secrets",
				"pmm": map[string]any{"enabled": true, "image": "percona/pmm-client:3", "serverHost": "pmm"},
				"backup": map[string]any{
					"image":    "percona/percona-xtrabackup:8.0",
					"pitr":     map[string]any{"enabled": true, "storageName": "s3-main-pitr"},
					"storages": map[string]any{"s3-main": s3("b/orders"), "s3-main-pitr": s3("b/orders/pitr")},
					"schedule": []any{map[string]any{"name": "daily", "schedule": "0 0 * * *", "storageName": "s3-main"}},
				},
			},
			rendered: func(label string) map[string]any {
				return map[string]any{
					"crVersion": label,
					"backup": map[string]any{
						"image": "percona/percona-xtrabackup:8.0", "pitr": pitr,
						"storages": map[string]any{"s3-main": s3("b/orders")},
					},
				}
			},
			check: func(t *testing.T, spec map[string]any) {
				t.Helper()
				assert.NotContains(t, spec, "pmm", "PMM is off")
				storages, _, _ := unstructured.NestedMap(spec, "backup", "storages")
				assert.Equal(t, []string{"s3-main"}, slices.Sorted(maps.Keys(storages)), "v1's PITR storage is gone")
				_, has, _ := unstructured.NestedFieldNoCopy(spec, "backup", "schedule")
				assert.False(t, has, "v1's schedule is gone")
				got, _, _ := unstructured.NestedMap(spec, "backup", "pitr")
				assert.Equal(t, pitr, got, "the PITR is the provider's")
			},
		}
	}
	return []adoptionCase{
		pxc("pxc, PITR on, on the provider's storage", map[string]any{"enabled": true, "storageName": "s3-main"}),
		pxc("pxc, PITR off", map[string]any{"enabled": false}),
		{
			name: "psmdb", engine: "psmdb", provider: "percona-server-mongodb",
			strip: []string{"/spec/backup/storages/s3-old", "/spec/backup/tasks", "/spec/backup/pitr/enabled"},
			v1: map[string]any{
				"image": "percona/percona-server-mongodb:7.0", "crVersion": "1.19.0",
				"secrets": map[string]any{"users": "orders-secrets"},
				"pmm":     map[string]any{"enabled": true, "image": "percona/pmm-client:3", "serverHost": "pmm"},
				"backup": map[string]any{
					"enabled": true, "image": "percona/percona-backup-mongodb:2",
					"storages": map[string]any{"s3-main": s3("b/orders"), "s3-old": s3("b/old")},
					"tasks":    []any{map[string]any{"name": "daily", "enabled": true, "schedule": "0 0 * * *", "storageName": "s3-main"}},
					"pitr":     map[string]any{"enabled": true},
				},
			},
			// The PSMDB provider renders a PMM block, without enabled.
			rendered: func(label string) map[string]any {
				return map[string]any{
					"image": "percona/percona-server-mongodb:7.0", "crVersion": label,
					"pmm": map[string]any{"image": ""},
					"backup": map[string]any{
						"enabled": true, "image": "percona/percona-backup-mongodb:2",
						"storages": map[string]any{"s3-main": s3("b/orders")},
					},
				}
			},
			check: func(t *testing.T, spec map[string]any) {
				t.Helper()
				pmm, _, _ := unstructured.NestedMap(spec, "pmm")
				delete(pmm, "querySource") // The CRD's default.
				assert.Equal(t, map[string]any{"image": ""}, pmm, "PMM is the provider's: off")
				storages, _, _ := unstructured.NestedMap(spec, "backup", "storages")
				assert.Equal(t, []string{"s3-main"}, slices.Sorted(maps.Keys(storages)), "v1's other storage is gone")
				_, has, _ := unstructured.NestedFieldNoCopy(spec, "backup", "tasks")
				assert.False(t, has, "v1's tasks are gone")
				_, has, _ = unstructured.NestedFieldNoCopy(spec, "backup", "pitr", "enabled")
				assert.False(t, has, "v1's PITR is gone")
			},
		},
		{
			name: "postgresql", engine: "postgresql", provider: "percona-postgresql",
			v1: map[string]any{
				"crVersion": "2.8.0", "image": "percona/percona-postgresql:16", "postgresVersion": int64(16),
				"instances": []any{pgInstance()},
				"backups":   pgBackups(),
				"pmm": map[string]any{ //nolint:gosec // a Secret's name.
					"enabled": true, "image": "percona/pmm-client:3", "secret": "orders-pmm-secret",
					"serverHost": "pmm", "querySource": "pgstatmonitor",
				},
			},
			// The PG provider renders no PMM block.
			rendered: func(label string) map[string]any {
				return map[string]any{
					"crVersion": map[string]string{"v2": "3.1.1", "v2-again": "3.1.2"}[label], // The CRD wants a version. "image": "percona/percona-postgresql:16", "postgresVersion": int64(16),
					"instances": []any{pgInstance()}, "backups": pgBackups(),
				}
			},
			check: func(t *testing.T, spec map[string]any) {
				t.Helper()
				assert.NotContains(t, spec, "pmm", "PMM is off, whole: the CRD requires enabled of a PMM block")
			},
		},
	}
}

func pgInstance() map[string]any {
	return map[string]any{
		"name": "instance1", "replicas": int64(1),
		"dataVolumeClaimSpec": map[string]any{
			"accessModes": []any{"ReadWriteOnce"},
			"resources":   map[string]any{"requests": map[string]any{"storage": "1Gi"}},
		},
	}
}

func pgBackups() map[string]any {
	return map[string]any{"pgbackrest": map[string]any{
		"image": "percona/percona-pgbackrest:2",
		"repos": []any{map[string]any{"name": "repo1", "volume": map[string]any{"volumeClaimSpec": map[string]any{
			"accessModes": []any{"ReadWriteOnce"},
			"resources":   map[string]any{"requests": map[string]any{"storage": "1Gi"}},
		}}}},
	}}
}

// TestHandoverRollsOnce checks, on a real API server with the CRDs of the
// operators v2 runs, that adoption changes the spec of the custom resource
// of each engine once, in the provider's first apply, which the API server
// accepts, whether the handover or the provider sets the controller first:
// the operator then rolls the pods once. The v1 fields v2 doesn't render
// leave in that apply, PMM whole. The handover time is the server's, and
// doesn't move as the provider applies again.
func TestHandoverRollsOnce(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	_, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{Paths: []string{"testdata"}})
	require.NoError(t, err)
	c := kubetest.Client(t, cfg)

	for _, order := range []struct {
		name          string
		providerFirst bool
	}{
		{name: "the handover sets the controller first"},
		{name: "the provider sets the controller first", providerFirst: true},
	} {
		for _, tc := range adoptionCases() {
			t.Run(tc.name+", "+order.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				ns := kubetest.Namespace(t, c)
				d, ref := clusterAdoption(ctx, t, c, ns, tc)
				var out bytes.Buffer
				store := state.NewStore(c, ns)
				_, err := store.Update(ctx, func(p *state.Progress) error {
					p.MigrationID, p.State = migration, state.StateAdopting
					return nil
				})
				require.NoError(t, err)
				sc := &steps.Context{Client: c, Progress: store, Out: steps.NewPrinter(&out, false, nil)}
				a := &adoption{db: d, opts: testOptions(), res: &Result{}}
				gvk, err := d.crGVK()
				require.NoError(t, err)
				get := func() *unstructured.Unstructured {
					cr, err := kube.Get(ctx, c, gvk, ns, "orders")
					require.NoError(t, err)
					return cr
				}

				before := get().GetGeneration()
				require.NoError(t, a.giveV1Fields(ctx, sc))
				assert.Equal(t, before, get().GetGeneration(), "giving the fields to the provider changes no spec")
				assert.Contains(t, out.String(), "give /spec/pmm to provider-"+tc.provider)

				in := instanceStandIn(ctx, t, c, ns)
				apply := func(label string) {
					t.Helper()
					obj := &unstructured.Unstructured{Object: map[string]any{"spec": tc.rendered(label)}}
					obj.SetGroupVersionKind(gvk)
					obj.SetNamespace(ns)
					obj.SetName("orders")
					obj.SetOwnerReferences([]metav1.OwnerReference{controllerRef(in)})
					require.NoError(t, c.Apply(ctx, client.ApplyConfigurationFromUnstructured(obj),
						client.FieldOwner(providerFieldManager(d)), client.ForceOwnership,
					), "the API server accepts the provider's apply",
					)
				}
				if order.providerFirst {
					apply("v2")
				}
				at, err := a.handOver(ctx, sc, in, ref)
				require.NoError(t, err)
				require.NoError(t, a.recordHandover(ctx, sc, in, at))
				require.NotNil(t, a.res.HandoverAt)
				recorded := *a.res.HandoverAt
				if order.providerFirst {
					assert.Contains(t, out.String(), "is controlled by the Instance already")
					assert.True(t, at.IsZero(), "no handover patch")
					assert.True(t, recorded.Equal(&metav1.Time{Time: in.GetCreationTimestamp().Time}),
						"the Instance's creation, which is no later than the provider's takeover",
					)
				} else {
					assert.False(t, at.IsZero(), "the handover time is the server's")
					assert.Equal(t, before, get().GetGeneration(), "the handover changes no spec")
					apply("v2")
				}
				apply("v2") // The provider's next apply changes nothing.

				cr := get()
				assert.Equal(t, before+1, cr.GetGeneration(), "the spec changes once: the pods roll once")
				spec, _, _ := unstructured.NestedMap(cr.Object, "spec")
				tc.check(t, spec)
				paths := d.v1Fields(cr)
				assert.Empty(t, paths, "no v1 field is left to remove")
				owner := metav1.GetControllerOf(cr)
				require.NotNil(t, owner)
				assert.Equal(t, in.GetUID(), owner.UID)

				// A resume after the provider applied a change, a second
				// later: the server moves the provider's managed fields'
				// time, not the handover's.
				time.Sleep(1100 * time.Millisecond)
				apply("v2-again")
				again, err := a.handOver(ctx, sc, in, ref)
				require.NoError(t, err)
				assert.False(t, again.After(at), "the handover time doesn't move")
				require.NoError(t, a.recordHandover(ctx, sc, in, again))
				assert.True(t, recorded.Equal(a.res.HandoverAt), "the recorded handover time doesn't move")
			})
		}
	}
}

// clusterAdoption creates tc's v1 cluster orders in ns, and returns its
// adoption by an unmonitored Instance, and its handover reference.
func clusterAdoption(ctx context.Context, t *testing.T, c client.Client, ns string, tc adoptionCase) (*Database, kube.ObjRef) {
	t.Helper()
	in := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"providerRef": map[string]any{"name": tc.provider},
	}}}
	in.SetGroupVersionKind(InstanceGVK())
	in.SetNamespace(ns)
	in.SetName("orders")
	d := &Database{
		Plan:     planfile.DatabasePlan{Namespace: ns, Name: "orders", Engine: tc.engine, StripPaths: tc.strip},
		Instance: in,
	}
	gvk, err := d.crGVK()
	require.NoError(t, err)
	cr := &unstructured.Unstructured{Object: map[string]any{"spec": tc.v1}}
	cr.SetGroupVersionKind(gvk)
	cr.SetNamespace(ns)
	cr.SetName("orders")
	require.NoError(t, c.Create(ctx, cr, client.FieldOwner(v1Manager)))
	ref := kube.ObjRef{APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind, Namespace: ns, Name: "orders", UID: cr.GetUID()}
	d.Plan.Handover = []kube.ObjRef{ref}
	return d, ref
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

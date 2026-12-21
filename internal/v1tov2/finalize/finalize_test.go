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

package finalize

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

const (
	testNS   = "db-a"
	systemNS = "everest-system"
)

//nolint:gochecknoglobals // constants.
var (
	dcGVK      = schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseCluster"}
	storageGVK = schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "BackupStorage"}
	pxcGVK     = schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBCluster"}
	subGVK     = schema.GroupVersionKind{Group: olmGroup, Version: "v1alpha1", Kind: "Subscription"}
)

func newCRD(gvk schema.GroupVersionKind, plural string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"group": gvk.Group,
			"names": map[string]any{"kind": gvk.Kind, "plural": plural},
			"scope": "Namespaced",
			"versions": []any{
				map[string]any{"name": gvk.Version, "served": true, "storage": true},
			},
		},
	}}
	u.SetGroupVersionKind(crdGVK)
	u.SetName(plural + "." + gvk.Group)
	u.SetUID(types.UID("crd-" + plural))
	return u
}

func newObject(gvk schema.GroupVersionKind, name string, finalizers ...string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(testNS)
	u.SetName(name)
	u.SetUID(types.UID(gvk.Kind + "-" + name))
	u.SetFinalizers(finalizers)
	return u
}

func newDC(name string) *unstructured.Unstructured {
	dc := newObject(dcGVK, name, "everest.percona.com/upstream-cluster-cleanup")
	dc.Object["spec"] = map[string]any{"engine": map[string]any{"type": "pxc"}}
	return dc
}

// adopted returns the Instance of the database name and its PXC cluster,
// controlled by the Instance, with ready.
func adopted(name string, ready bool) []client.Object {
	in := &unstructured.Unstructured{Object: make(map[string]any)}
	in.SetGroupVersionKind(schema.GroupVersionKind{Group: "core.openeverest.io", Version: "v1alpha1", Kind: "Instance"})
	in.SetNamespace(testNS)
	in.SetName(name)
	in.SetUID(types.UID("instance-" + name))
	status := "False"
	if ready {
		status = "True"
	}
	in.Object["status"] = map[string]any{"conditions": []any{map[string]any{
		"type": "Ready", "status": status, "reason": "Running", "message": "", "lastTransitionTime": "2026-12-14T18:00:00Z",
	}}}
	cr := newObject(pxcGVK, name)
	cr.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: name, UID: in.GetUID(), Controller: new(true),
	}})
	return []client.Object{in, cr}
}

func TestCheck(t *testing.T) {
	t.Parallel()

	uncontrolled := adopted("loose", true)
	uncontrolled[1].SetOwnerReferences(nil)
	testCases := []struct {
		name      string
		objs      []client.Object
		opts      Options
		err       string
		adopted   int
		unadopted int
	}{
		{
			name:    "every database adopted",
			objs:    append([]client.Object{newDC("a")}, adopted("a", true)...),
			adopted: 1,
		},
		{
			name:      "a database without an Instance",
			objs:      []client.Object{newDC("a"), newObject(pxcGVK, "a")},
			err:       "these databases have no Instance: db-a/a (it has no Instance). Adopt them, or pass --drop-unadopted",
			unadopted: 1,
		},
		{
			name:      "a database without an Instance, dropped",
			objs:      []client.Object{newDC("a"), newObject(pxcGVK, "a")},
			opts:      Options{DropUnadopted: true},
			unadopted: 1,
		},
		{
			name: "an Instance not Ready, even with --drop-unadopted",
			objs: append([]client.Object{newDC("a")}, adopted("a", false)...),
			opts: Options{DropUnadopted: true},
			err:  "these databases aren't adopted yet: db-a/a (its Instance isn't Ready)",
		},
		{
			name: "an Instance that doesn't control its cluster",
			objs: append([]client.Object{newDC("loose")}, uncontrolled...),
			err:  "db-a/loose (its Instance doesn't control its PerconaXtraDBCluster)",
		},
		{
			name: "OLM's CRDs, when v1 didn't install OLM",
			opts: Options{RemoveOLMCRDs: true},
			err:  "v1 didn't install OLM",
		},
		{
			name: "OLM's CRDs, while OLM objects remain",
			objs: []client.Object{newCRD(subGVK, "subscriptions"), newObject(subGVK, "other-operator")},
			opts: Options{RemoveOLMCRDs: true, OLMInstalledByV1: true},
			err:  "OLM objects remain, which something else uses: Subscription db-a/other-operator",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, tc.objs...)
			r, err := Check(t.Context(), c, tc.opts)
			if tc.err != "" {
				require.ErrorIs(t, err, report.ErrPrecondition)
				require.ErrorContains(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			assert.Len(t, r.Adopted, tc.adopted)
			assert.Len(t, r.Unadopted, tc.unadopted)
		})
	}
}

// deletes records the options of every Delete.
type deletes struct {
	mu   sync.Mutex
	opts map[string]*client.DeleteOptions
}

func (d *deletes) funcs() interceptor.Funcs {
	return interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			do := &client.DeleteOptions{}
			do.ApplyOptions(opts)
			d.mu.Lock()
			d.opts[obj.GetObjectKind().GroupVersionKind().Kind+"/"+obj.GetName()] = do
			d.mu.Unlock()
			return c.Delete(ctx, obj, opts...)
		},
	}
}

func newContext(t *testing.T, c client.Client) (*steps.Context, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	store := state.NewStore(c, systemNS)
	_, err := store.Update(t.Context(), func(p *state.Progress) error {
		p.MigrationID = "mig-1"
		p.State = state.StateFinalizing
		p.Databases = []state.DatabaseProgress{{Namespace: testNS, Name: "a", Engine: "pxc", State: state.DBAdopted}}
		return nil
	})
	require.NoError(t, err)
	ledger := state.NewLedgerStore(state.NewBlobStore(c, systemNS), store, t.TempDir())
	require.NoError(t, ledger.Save(t.Context(), &state.Ledger{SystemNamespaceUID: "system-uid"}))
	return &steps.Context{Client: c, Progress: store, Ledger: ledger, Out: steps.NewPrinter(&out, false, nil), Workdir: t.TempDir()}, &out
}

func TestFinalizeRemovesV1(t *testing.T) {
	t.Parallel()

	system := v1test.NewNamespace(systemNS, nil)
	system.UID = "system-uid"
	owned := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: testNS, Name: "s3-creds", UID: "secret-uid",
		OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "everest.percona.com/v1alpha1", Kind: "BackupStorage", Name: "s3", UID: "BackupStorage-s3"},
			{APIVersion: "v1", Kind: "ConfigMap", Name: "keep", UID: "cm"},
		},
	}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "datadir-a-pxc-0", UID: "pvc-0"}}
	objs := make([]client.Object, 0, 10)
	objs = append(objs,
		system, v1test.NewDBNamespace(testNS), owned, pvc,
		newCRD(dcGVK, "databaseclusters"), newCRD(storageGVK, "backupstorages"),
		newDC("a"), newObject(storageGVK, "s3", "everest.percona.com/in-use-protection"),
	)
	objs = append(objs, adopted("a", true)...)
	d := &deletes{opts: make(map[string]*client.DeleteOptions)}
	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), d.funcs())
	sc, out := newContext(t, c)
	_, err := state.SaveSnapshot(t.Context(), c, systemNS, &state.Snapshot{
		Namespace: testNS, Name: "a", Engine: "pxc",
		CR:   kube.ObjRef{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster", Namespace: testNS, Name: "a", UID: "PerconaXtraDBCluster-a"},
		PVCs: map[string]types.UID{"datadir-a-pxc-0": "pvc-0"},
	})
	require.NoError(t, err)

	opts := Options{SystemNamespace: systemNS, Timeout: time.Second, Poll: 10 * time.Millisecond, ReadyTimeout: time.Second}
	r, err := Check(t.Context(), c, opts)
	require.NoError(t, err)
	res := &Result{}
	for _, s := range Steps(opts, r, res) {
		require.NoError(t, s.Run(t.Context(), sc), s.ID)
	}

	for _, name := range []string{"DatabaseCluster/a", "BackupStorage/s3"} {
		do := d.opts[name]
		require.NotNil(t, do, name)
		require.NotNil(t, do.PropagationPolicy, name)
		assert.Equal(t, metav1.DeletePropagationOrphan, *do.PropagationPolicy, name)
		require.NotNil(t, do.Preconditions, name)
		assert.NotEmpty(t, *do.Preconditions.UID, name)
	}
	assert.ElementsMatch(t, []string{"DatabaseCluster db-a/a", "BackupStorage db-a/s3"}, res.StrippedFinalizers)
	assert.ElementsMatch(t, []string{"DatabaseCluster db-a/a", "BackupStorage db-a/s3"}, res.Deleted)
	assert.ElementsMatch(t, []string{"databaseclusters.everest.percona.com", "backupstorages.everest.percona.com"}, res.CRDs)
	assert.Equal(t, []string{"Secret db-a/s3-creds"}, res.StrippedOwnerRefs)

	got := &corev1.Secret{}
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: "s3-creds"}, got))
	assert.Equal(t, []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "keep", UID: "cm"}}, got.OwnerReferences,
		"only the reference to v1 is removed",
	)
	_, err = kube.Get(t.Context(), c, dcGVK, testNS, "a")
	assert.True(t, apierrors.IsNotFound(err))
	cs, err := crds(t.Context(), c, v1Groups...)
	require.NoError(t, err)
	assert.Empty(t, cs)

	p, err := sc.Progress.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, state.StateDone, p.State)
	assert.True(t, p.Ledger.IsZero(), "the ledger is deleted")
	_, err = state.LoadSnapshot(t.Context(), c, systemNS, testNS, "a")
	require.ErrorIs(t, err, state.ErrNoSnapshot)
	assert.Contains(t, out.String(), "v1 is gone; 1 databases are as adopt left them")
	assert.Contains(t, out.String(), "kept: pass --remove-olm-crds")
}

func TestFinalizeDropsUnadopted(t *testing.T) {
	t.Parallel()

	objs := []client.Object{
		v1test.NewNamespace(systemNS, nil), newCRD(dcGVK, "databaseclusters"), newDC("loose"), newObject(pxcGVK, "loose"),
	}
	d := &deletes{opts: make(map[string]*client.DeleteOptions)}
	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), d.funcs())
	sc, _ := newContext(t, c)
	opts := Options{SystemNamespace: systemNS, DropUnadopted: true, KeepExport: true, Timeout: time.Second, Poll: 10 * time.Millisecond}
	r, err := Check(t.Context(), c, opts)
	require.NoError(t, err)
	res := &Result{}
	steps := Steps(opts, r, res)
	for _, s := range steps[:2] {
		require.NoError(t, s.Run(t.Context(), sc), s.ID)
	}
	assert.Equal(t, []string{"db-a/loose"}, res.Dropped)
	_, err = kube.Get(t.Context(), c, pxcGVK, testNS, "loose")
	require.NoError(t, err, "the cluster keeps running")
	assert.Equal(t, metav1.DeletePropagationOrphan, *d.opts["DatabaseCluster/loose"].PropagationPolicy)
	p, err := sc.Progress.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, state.DBDropped, p.Database(testNS, "loose").State)
}

func TestVerifyFindsChanges(t *testing.T) {
	t.Parallel()

	system := v1test.NewNamespace(systemNS, nil)
	system.UID = "system-uid"
	objs := append([]client.Object{system, v1test.NewDBNamespace(testNS)}, adopted("a", true)...)
	c := v1test.NewClient(t, nil, objs...)
	sc, _ := newContext(t, c)
	_, err := state.SaveSnapshot(t.Context(), c, systemNS, &state.Snapshot{
		Namespace: testNS, Name: "a", Engine: "pxc",
		CR:   kube.ObjRef{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster", Namespace: testNS, Name: "a", UID: "old"},
		PVCs: map[string]types.UID{"datadir-a-pxc-0": "pvc-0"},
	})
	require.NoError(t, err)
	f := &finalizer{opts: Options{SystemNamespace: systemNS, ReadyTimeout: time.Second}.withDefaults(), readiness: &Readiness{}, res: &Result{}}
	err = f.verify(t.Context(), sc)
	require.ErrorIs(t, err, report.ErrVerification)
	require.ErrorContains(t, err, "db-a/a: its PerconaXtraDBCluster was re-created")
	assert.ErrorContains(t, err, "db-a/a: PVC datadir-a-pxc-0 is gone")
}

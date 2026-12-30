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
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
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
	in.SetGroupVersionKind(schema.GroupVersionKind{Group: "core.openeverest.io", Version: "v1", Kind: "Instance"})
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
		APIVersion: "core.openeverest.io/v1", Kind: "Instance", Name: name, UID: in.GetUID(), Controller: new(true),
	}})
	return []client.Object{in, cr}
}

func TestCheck(t *testing.T) {
	t.Parallel()

	uncontrolled := adopted("loose", true)
	uncontrolled[1].SetOwnerReferences(nil)
	collector := adopted("a", false)
	collectorCR, ok := collector[1].(*unstructured.Unstructured)
	require.True(t, ok)
	collectorCR.Object["status"] = map[string]any{
		"state":   "error",
		"message": []any{"Error: exec binlog collector pod a-pitr-84b85db96d-2f9ql: failed to execute command in pod"},
	}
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
			name: "an Instance not Ready while PXC's binlog collector fails",
			objs: append([]client.Object{newDC("a")}, collector...),
			err: "these databases aren't adopted yet: db-a/a (its Instance isn't Ready: its binlog collector, the pod a-pitr-…, " +
				"keeps exiting, as " + inventory.PXCCollectorIssue,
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
		{
			name: "OLM's CRDs, with only the Operators OLM made for v1",
			objs: []client.Object{newCRD(operatorGVK, "operators"), olmOperator(v1Operator)},
			opts: Options{RemoveOLMCRDs: true, OLMInstalledByV1: true, OLMOperators: []kube.ObjRef{v1OperatorRef()}},
		},
		{
			name: "OLM's CRDs, with an Operator the ledger doesn't record",
			objs: []client.Object{newCRD(operatorGVK, "operators"), olmOperator("other.elsewhere")},
			opts: Options{RemoveOLMCRDs: true, OLMInstalledByV1: true, OLMOperators: []kube.ObjRef{v1OperatorRef()}},
			err:  "OLM objects remain, which something else uses: Operator other.elsewhere",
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
	// A backup the PXC operator's own schedule took after switch detached
	// v1, as v1 had them: owned by a DatabaseClusterBackup, with the
	// operator's finalizer that deletes its data with it.
	scheduled := newObject(schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBClusterBackup"},
		"cron-a-s3-20261221", "percona.com/delete-backup",
	)
	scheduled.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "everest.percona.com/v1alpha1", Kind: "DatabaseClusterBackup", Name: "cron-a-s3-20261221", UID: "dcb",
	}})
	objs := make([]client.Object, 0, 11)
	objs = append(objs,
		system, v1test.NewDBNamespace(testNS), owned, pvc, scheduled,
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
	assert.ElementsMatch(t, []string{"Secret db-a/s3-creds", "PerconaXtraDBClusterBackup db-a/cron-a-s3-20261221"}, res.StrippedOwnerRefs)
	backup, err := kube.Get(t.Context(), c, scheduled.GroupVersionKind(), testNS, scheduled.GetName())
	require.NoError(t, err, "finalize deletes no backup of the operators")
	assert.Empty(t, backup.GetOwnerReferences(), "nothing of v1 can take it with it")
	assert.Equal(t, []string{"percona.com/delete-backup"}, backup.GetFinalizers(), "the operator's retention stays the operator's")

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

// TestFinalizeKeepsTheDataOfConvertedBackups: finalize deletes the v1
// backup adopt converted to a v2 Backup without deleting its data. What
// deletes a backup's files is the delete-backup finalizer of the
// operator's backup, which v1 deletes with its DatabaseClusterBackup
// unless that one has dbb-storage-protection. Even with both as v1 left
// them, the operator's backup owned by the DatabaseClusterBackup and with
// its finalizer, finalize orphans it: it deletes the DatabaseClusterBackup
// with orphan propagation once nothing of v1 owns anything, and never
// deletes the operator's backup, nor the converted Backup.
func TestFinalizeKeepsTheDataOfConvertedBackups(t *testing.T) {
	t.Parallel()

	dbbGVK := schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseClusterBackup"}
	system := v1test.NewNamespace(systemNS, nil)
	system.UID = "system-uid"
	dbb := newObject(dbbGVK, "a-b1", "foregroundDeletion")
	native := newObject(schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBClusterBackup"}, "a-b1",
		"percona.com/delete-backup",
	)
	native.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: dbbGVK.GroupVersion().String(), Kind: dbbGVK.Kind, Name: "a-b1", UID: dbb.GetUID(),
		Controller: new(true), BlockOwnerDeletion: new(true),
	}})
	converted := newObject(schema.GroupVersionKind{Group: "backup.openeverest.io", Version: "v1", Kind: "Backup"}, "a-b1")
	converted.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy, state.V1BackupLabel: "a-b1"})
	converted.Object["spec"] = map[string]any{
		"origin":         map[string]any{"type": "External", "external": map[string]any{"path": "a/dc/a-2026-12-21-13:56:00-full"}},
		"deletionPolicy": "Retain",
	}
	objs := append([]client.Object{
		system, v1test.NewDBNamespace(testNS), dbb, native, converted,
		newCRD(dcGVK, "databaseclusters"), newCRD(dbbGVK, "databaseclusterbackups"), newDC("a"),
	}, adopted("a", true)...,
	)
	d := &deletes{opts: make(map[string]*client.DeleteOptions)}
	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), d.funcs())
	sc, _ := newContext(t, c)
	_, err := state.SaveSnapshot(t.Context(), c, systemNS, &state.Snapshot{
		Namespace: testNS, Name: "a", Engine: "pxc",
		CR: kube.ObjRef{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster", Namespace: testNS, Name: "a", UID: "PerconaXtraDBCluster-a"},
	})
	require.NoError(t, err)

	opts := Options{SystemNamespace: systemNS, Timeout: time.Second, Poll: 10 * time.Millisecond, ReadyTimeout: time.Second}
	r, err := Check(t.Context(), c, opts)
	require.NoError(t, err)
	res := &Result{}
	for _, s := range Steps(opts, r, res) {
		require.NoError(t, s.Run(t.Context(), sc), s.ID)
	}

	assert.Contains(t, res.StrippedFinalizers, "DatabaseClusterBackup db-a/a-b1")
	assert.Contains(t, res.StrippedOwnerRefs, "PerconaXtraDBClusterBackup db-a/a-b1", "the operator's backup no longer goes with v1's")
	do := d.opts["DatabaseClusterBackup/a-b1"]
	require.NotNil(t, do, "finalize deletes the v1 backup")
	require.NotNil(t, do.PropagationPolicy)
	assert.Equal(t, metav1.DeletePropagationOrphan, *do.PropagationPolicy)
	_, err = kube.Get(t.Context(), c, dbbGVK, testNS, "a-b1")
	assert.True(t, apierrors.IsNotFound(err), "gone, not held by a finalizer")
	for _, o := range []*unstructured.Unstructured{native, converted} {
		assert.NotContains(t, d.opts, o.GetKind()+"/"+o.GetName(), "finalize never deletes the %s", o.GetKind())
		_, err := kube.Get(t.Context(), c, o.GroupVersionKind(), testNS, o.GetName())
		require.NoError(t, err, "the %s is kept", o.GetKind())
	}
	kept, err := kube.Get(t.Context(), c, native.GroupVersionKind(), testNS, native.GetName())
	require.NoError(t, err)
	assert.Empty(t, kept.GetOwnerReferences())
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
	recreated := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "datadir-a-pxc-1", UID: "pvc-1-new"}}
	kept := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "datadir-a-pxc-2", UID: "pvc-2"}}
	objs := append([]client.Object{system, v1test.NewDBNamespace(testNS), recreated, kept}, adopted("a", true)...)
	c := v1test.NewClient(t, nil, objs...)
	sc, _ := newContext(t, c)
	_, err := state.SaveSnapshot(t.Context(), c, systemNS, &state.Snapshot{
		Namespace: testNS, Name: "a", Engine: "pxc",
		CR:   kube.ObjRef{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster", Namespace: testNS, Name: "a", UID: "old"},
		PVCs: map[string]types.UID{"datadir-a-pxc-0": "pvc-0", "datadir-a-pxc-1": "pvc-1", "datadir-a-pxc-2": "pvc-2"},
	})
	require.NoError(t, err)
	f := &finalizer{opts: Options{SystemNamespace: systemNS, ReadyTimeout: time.Second}.withDefaults(), readiness: &Readiness{}, res: &Result{}}
	err = f.verify(t.Context(), sc)
	require.ErrorIs(t, err, report.ErrVerification)
	require.ErrorContains(t, err, "db-a/a: its PerconaXtraDBCluster was re-created")
	require.ErrorContains(t, err, "db-a/a: PVC datadir-a-pxc-0 is gone")
	require.ErrorContains(t, err, "db-a/a: PVC datadir-a-pxc-1 was re-created")
	assert.NotContains(t, err.Error(), "datadir-a-pxc-2")
}

func TestDeleteCRDsRefusesACRDWithObjects(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, newCRD(dcGVK, "databaseclusters"), newCRD(storageGVK, "backupstorages"), newDC("left"))
	sc, _ := newContext(t, c)
	f := &finalizer{opts: Options{SystemNamespace: systemNS, Timeout: time.Second, Poll: 10 * time.Millisecond}.withDefaults(), res: &Result{}}
	err := f.deleteCRDsOf(t.Context(), sc, "v1's CRDs", v1Groups...)
	require.ErrorContains(t, err, "the CRD databaseclusters.everest.percona.com still has 1 objects, e.g. DatabaseCluster db-a/left")
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "databaseclusters.everest.percona.com"}, newCRD(dcGVK, "databaseclusters")),
		"deleting it would make its finalizer delete the object",
	)
	_, err = kube.Get(t.Context(), c, dcGVK, testNS, "left")
	require.NoError(t, err)
}

// step returns the step of finalize whose ID is id.
func step(t *testing.T, o Options, id string) steps.Step {
	t.Helper()
	for _, s := range Steps(o, &Readiness{}, &Result{}) {
		if s.ID == id {
			return s
		}
	}
	require.Failf(t, "no step", "%s", id)
	return steps.Step{}
}

func TestStepsAreTheLedgers(t *testing.T) {
	t.Parallel()
	var ids []string
	for _, s := range Steps(Options{}, &Readiness{}, &Result{}) {
		if s.ID != StepVerify {
			ids = append(ids, s.ID)
		}
	}
	assert.Equal(t, ledger.FinalizeSteps(), ids, "the ledger lists the actions of each step that changes something")
}

func TestDeleteLeftovers(t *testing.T) {
	t.Parallel()
	lease := func(name string, uid types.UID, holder ...string) *coordinationv1.Lease {
		l := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: name, UID: uid}}
		if len(holder) > 0 {
			l.Spec.HolderIdentity = &holder[0]
		}
		return l
	}
	// A v2 operator in the same namespace, which took a v1 Lease over.
	v2Operator := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "percona-server-mongodb-operator-7d9f-x2x"}}
	webhookCert := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "pxc-webhook-ssl", UID: "webhook-cert"}}
	other := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: "app", UID: "app"}}
	live := v1test.NewClient(t, nil,
		lease("08db0feb.percona.com", "lease-pxc", "percona-xtradb-cluster-operator-6c8d-abcde_0a1b"),
		lease("08db1feb.percona.com", "lease-psmdb-new"),
		lease("08db2feb.percona.com", "lease-taken", v2Operator.Name+"_9f8e"),
		webhookCert, other, v2Operator,
	)
	c := interceptor.NewClient(live, uidPreconditions())
	sc, out := newContext(t, c)
	require.NoError(t, sc.Ledger.Save(t.Context(), &state.Ledger{SystemNamespaceUID: "system-uid", OLM: []state.OLMRecord{{
		Namespace: testNS,
		Leftovers: []kube.ObjRef{
			{APIVersion: "coordination.k8s.io/v1", Kind: "Lease", Namespace: testNS, Name: "08db0feb.percona.com", UID: "lease-pxc"},
			{APIVersion: "coordination.k8s.io/v1", Kind: "Lease", Namespace: testNS, Name: "08db1feb.percona.com", UID: "lease-psmdb"},
			{APIVersion: "coordination.k8s.io/v1", Kind: "Lease", Namespace: testNS, Name: "08db2feb.percona.com", UID: "lease-taken"},
			{APIVersion: "coordination.k8s.io/v1", Kind: "Lease", Namespace: testNS, Name: "08db3feb.percona.com", UID: "lease-pg"},
			{APIVersion: "v1", Kind: "Secret", Namespace: testNS, Name: "pxc-webhook-ssl", UID: "webhook-cert"},
		},
	}}}))

	res := &Result{}
	o := Options{SystemNamespace: systemNS}
	s := step(t, o, StepDeleteLeftovers)
	f := &finalizer{opts: o.withDefaults(), res: res}
	require.NoError(t, f.deleteLeftovers(t.Context(), sc), s.ID)

	assert.Equal(t, []string{"Lease db-a/08db0feb.percona.com", "Secret db-a/pxc-webhook-ssl"}, res.Deleted,
		"the operator's Lease and its webhook certificate; the Lease already gone is skipped",
	)
	err := c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: "08db1feb.percona.com"}, &coordinationv1.Lease{})
	require.NoError(t, err, "a Lease created again since prepare is kept")
	assert.Contains(t, out.String(), "kept Lease db-a/08db1feb.percona.com")
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: "08db2feb.percona.com"}, &coordinationv1.Lease{}),
		"a Lease a running pod holds is kept",
	)
	assert.Contains(t, out.String(), "kept Lease db-a/08db2feb.percona.com: the running pod "+v2Operator.Name+" holds it")
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: "app"}, &corev1.Secret{}), "nothing unrecorded is touched")
}

func TestRemoveOLMCRDsDeletesOLMClusterRoles(t *testing.T) {
	t.Parallel()
	role := func(name string, labels map[string]string) *rbacv1.ClusterRole {
		return &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name), Labels: labels}}
	}
	olm := map[string]string{ledger.OLMManagedLabel: "true", "rbac.authorization.k8s.io/aggregate-to-admin": "true"}
	c := v1test.NewClient(t, nil,
		newCRD(subGVK, "subscriptions"),
		role("perconapgclusters.pgv2.percona.com-v2-admin", olm),
		role("perconaxtradbclusters.pxc.percona.com-v1-view", olm),
		role("everest-admin-cluster-role", nil),
	)
	sc, _ := newContext(t, c)
	res := &Result{}
	o := Options{SystemNamespace: systemNS, RemoveOLMCRDs: true, OLMInstalledByV1: true, Timeout: time.Second, Poll: 10 * time.Millisecond}
	s := step(t, o, StepRemoveOLMCRDs)
	f := &finalizer{opts: o.withDefaults(), res: res}
	require.NoError(t, f.removeOLMCRDs(t.Context(), sc), s.ID)

	assert.Equal(t, []string{"subscriptions.operators.coreos.com"}, res.CRDs)
	olmRoles := []string{
		"ClusterRole perconapgclusters.pgv2.percona.com-v2-admin", "ClusterRole perconaxtradbclusters.pxc.percona.com-v1-view",
	}
	assert.ElementsMatch(t, olmRoles, res.Deleted)
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "everest-admin-cluster-role"}, &rbacv1.ClusterRole{}),
		"a ClusterRole OLM didn't create is kept",
	)
}

// v1Operator is the OLM Operator object of v1's PXC operator in testNS.
const v1Operator = "percona-xtradb-cluster-operator." + testNS

//nolint:gochecknoglobals // a constant.
var operatorGVK = schema.GroupVersionKind{Group: olmGroup, Version: "v1", Kind: "Operator"}

// olmOperator returns the cluster-scoped OLM Operator name.
func olmOperator(name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
	u.SetGroupVersionKind(operatorGVK)
	u.SetName(name)
	u.SetUID(types.UID("op-" + name))
	return u
}

// v1OperatorRef is the ledger's record of v1Operator.
func v1OperatorRef() kube.ObjRef {
	return kube.ObjRef{APIVersion: operatorGVK.GroupVersion().String(), Kind: "Operator", Name: v1Operator, UID: "op-" + v1Operator}
}

func TestRemoveOLMCRDsDeletesTheOperatorsOLMMadeForV1(t *testing.T) {
	t.Parallel()

	label := olmGroup + "/" + v1Operator
	perconaCRD := newCRD(pxcGVK, "perconaxtradbclusters")
	perconaCRD.SetLabels(map[string]string{label: "", ledger.OLMManagedLabel: "true"})
	recreated := olmOperator("percona-server-mongodb-operator." + testNS)
	testCases := []struct {
		name string
		objs []client.Object
		err  string
	}{
		{name: "recorded", objs: []client.Object{olmOperator(v1Operator)}},
		{name: "gone already"},
		{
			name: "created again since prepare",
			objs: []client.Object{olmOperator(v1Operator), recreated},
			err:  "OLM objects remain, which something else uses: Operator " + recreated.GetName(),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := &deletes{opts: make(map[string]*client.DeleteOptions)}
			// The fake client writes the objects it is given: each subtest
			// gives it copies, as they share recreated.
			objs := []client.Object{newCRD(operatorGVK, "operators"), perconaCRD.DeepCopy()}
			for _, obj := range tc.objs {
				objs = append(objs, obj.DeepCopyObject().(client.Object)) //nolint:forcetypeassert // a copy of a client.Object
			}
			c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), d.funcs())
			sc, _ := newContext(t, c)
			// The ledger records the recreated one with another UID.
			stale := v1OperatorRef()
			stale.Name, stale.UID = recreated.GetName(), "op-before"
			require.NoError(t, sc.Ledger.Save(t.Context(), &state.Ledger{SystemNamespaceUID: "system-uid", OLM: []state.OLMRecord{{
				Namespace: testNS, Operators: []kube.ObjRef{v1OperatorRef(), stale},
			}}}))
			res := &Result{}
			o := Options{SystemNamespace: systemNS, RemoveOLMCRDs: true, OLMInstalledByV1: true, Timeout: time.Second, Poll: 10 * time.Millisecond}
			f := &finalizer{opts: o.withDefaults(), res: res}
			err := f.removeOLMCRDs(t.Context(), sc)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				_, err = kube.Get(t.Context(), c, operatorGVK, "", recreated.GetName())
				require.NoError(t, err, "an Operator the ledger doesn't record by its UID is kept")
				return
			}
			require.NoError(t, err)
			_, err = kube.Get(t.Context(), c, operatorGVK, "", v1Operator)
			assert.True(t, apierrors.IsNotFound(err), "the Operator is deleted")
			if len(tc.objs) > 0 {
				do := d.opts["Operator/"+v1Operator]
				require.NotNil(t, do)
				assert.Equal(t, metav1.DeletePropagationOrphan, *do.PropagationPolicy)
				assert.Equal(t, types.UID("op-"+v1Operator), *do.Preconditions.UID)
				assert.Contains(t, res.Deleted, "Operator "+v1Operator)
			}
			got, err := kube.Get(t.Context(), c, crdGVK, "", perconaCRD.GetName())
			require.NoError(t, err, "the Percona CRD stays")
			assert.NotContains(t, got.GetLabels(), label, "OLM's label goes, so that a later OLM doesn't make the Operator again")
			assert.Contains(t, res.CRDs, "operators.operators.coreos.com")
		})
	}
}

func TestRemoveOLMCRDsKeepsClusterRolesWithoutTheFlag(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{
		Name: "perconapgclusters.pgv2.percona.com-v2-admin", Labels: map[string]string{ledger.OLMManagedLabel: "true"},
	}})
	sc, _ := newContext(t, c)
	res := &Result{}
	f := &finalizer{opts: Options{SystemNamespace: systemNS}.withDefaults(), res: res}
	require.NoError(t, f.removeOLMCRDs(t.Context(), sc))
	assert.Empty(t, res.Deleted)
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "perconapgclusters.pgv2.percona.com-v2-admin"}, &rbacv1.ClusterRole{}))
}

// uidPreconditions makes a delete honour its UID precondition, as the API
// server does and the fake client doesn't.
func uidPreconditions() interceptor.Funcs {
	return interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			do := &client.DeleteOptions{}
			do.ApplyOptions(opts)
			if do.Preconditions != nil && do.Preconditions.UID != nil {
				live := &unstructured.Unstructured{}
				live.SetGroupVersionKind(obj.GetObjectKind().GroupVersionKind())
				if err := c.Get(ctx, client.ObjectKeyFromObject(obj), live); err != nil {
					return err
				}
				if live.GetUID() != *do.Preconditions.UID {
					gvk := live.GroupVersionKind()
					return apierrors.NewConflict(schema.GroupResource{Group: gvk.Group, Resource: gvk.Kind}, obj.GetName(),
						errors.New("the UID in the precondition doesn't match"),
					)
				}
			}
			return c.Delete(ctx, obj, opts...)
		},
	}
}

// TestRemoveV1Platform checks that finalize deletes v1's platform Secrets
// and ConfigMaps, and nothing of v2's, removes v1's marker from the DB
// namespaces v2 marked and the switched annotation from the system
// namespace, keeps the origin label, records all of it in the ledger
// first, and finds nothing left of it at verify.
func TestRemoveV1Platform(t *testing.T) {
	t.Parallel()
	system := v1test.NewNamespace(systemNS, map[string]string{common.OriginLabel: common.OriginV1})
	system.UID = "system-uid"
	system.Annotations = map[string]string{contract.SwitchedAnnotation: "mig-1"}
	marked := v1test.NewDBNamespace(testNS)
	marked.UID = "db-uid"
	marked.Labels[common.ManagedNamespaceLabel] = common.ManagedNamespaceValue
	// Not v2's: switch didn't mark it, so v1's marker is all it has.
	unmarked := v1test.NewDBNamespace("other")
	unmarked.UID = "other-uid"
	objs := []client.Object{system, marked, unmarked}
	for _, kind := range []string{"Secret", "ConfigMap"} {
		for _, name := range names.V1Platform(kind) {
			objs = append(objs, platformObject(kind, name))
		}
		for _, name := range names.V2Platform(kind) {
			objs = append(objs, platformObject(kind, name))
		}
	}
	tls := platformObject("Secret", names.DefaultServerTLSSecret)
	objs = append(objs, tls)
	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), uidPreconditions())
	sc, out := newContext(t, c)

	res := &Result{}
	o := Options{SystemNamespace: systemNS}
	f := &finalizer{opts: o.withDefaults(), res: res}
	require.NoError(t, f.removeV1Platform(t.Context(), sc))

	for _, kind := range []string{"Secret", "ConfigMap"} {
		for _, name := range names.V1Platform(kind) {
			_, err := kube.Get(t.Context(), c, schema.GroupVersionKind{Version: "v1", Kind: kind}, systemNS, name)
			assert.True(t, apierrors.IsNotFound(err), "v1's %s %s is deleted", kind, name)
			assert.Contains(t, res.Deleted, kind+" "+systemNS+"/"+name)
		}
		for _, name := range names.V2Platform(kind) {
			_, err := kube.Get(t.Context(), c, schema.GroupVersionKind{Version: "v1", Kind: kind}, systemNS, name)
			require.NoError(t, err, "v2's %s %s is kept", kind, name)
		}
	}
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(tls), &corev1.Secret{}), "the server's TLS Secret is v2's")

	got := &corev1.Namespace{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: testNS}, got))
	assert.NotContains(t, got.Labels, inventory.DBNamespaceLabel, "v1's marker is gone")
	assert.Equal(t, common.ManagedNamespaceValue, got.Labels[common.ManagedNamespaceLabel], "v2's stays")
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: "other"}, got))
	assert.Equal(t, inventory.DBNamespaceLabelValue, got.Labels[inventory.DBNamespaceLabel], "a namespace v2 doesn't manage is left alone")
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: systemNS}, got))
	assert.NotContains(t, got.Annotations, contract.SwitchedAnnotation)
	assert.Equal(t, common.OriginV1, got.Labels[common.OriginLabel], "telemetry still reports a migrated install")
	assert.ElementsMatch(t, []string{"Namespace " + testNS, "Namespace " + systemNS}, res.Unmarked)
	assert.Contains(t, out.String(), "remove the label "+inventory.DBNamespaceLabel+" from Namespace "+testNS)

	l, err := sc.Ledger.Load(t.Context())
	require.NoError(t, err)
	removed := make(map[string]state.V1Removal)
	for _, r := range l.V1Removals {
		removed[r.Object.Kind+" "+r.Object.Name] = r
	}
	assert.True(t, removed["Secret "+names.V1(names.Accounts)].Deleted)
	assert.Equal(t, map[string]string{inventory.DBNamespaceLabel: inventory.DBNamespaceLabelValue}, removed["Namespace "+testNS].Labels)
	assert.Equal(t, map[string]string{contract.SwitchedAnnotation: "mig-1"}, removed["Namespace "+systemNS].Annotations)

	left, err := f.v1PlatformRemains(t.Context(), sc)
	require.NoError(t, err)
	assert.Empty(t, left)
	n := len(res.Deleted)
	require.NoError(t, f.removeV1Platform(t.Context(), sc), "running again")
	assert.Len(t, res.Deleted, n, "running again removes nothing")
}

// TestVerifyChecksEmptyDBNamespaces checks that verify looks for v1's
// Helm releases in every DB namespace the ledger recorded, also one with
// no database once remove-v1-platform has taken v1's label off it.
// Reported by shreyashsri79.
func TestVerifyChecksEmptyDBNamespaces(t *testing.T) {
	t.Parallel()
	const empty = "db-empty"
	system := v1test.NewNamespace(systemNS, nil)
	system.UID = "system-uid"
	dbNames := []string{testNS, empty}
	dbNamespaces := make([]client.Object, 0, len(dbNames))
	refs := make([]kube.ObjRef, 0, len(dbNames))
	for _, name := range dbNames {
		ns := v1test.NewDBNamespace(name)
		ns.UID = types.UID(name + "-uid")
		ns.Labels[common.ManagedNamespaceLabel] = common.ManagedNamespaceValue
		dbNamespaces = append(dbNamespaces, ns)
		refs = append(refs, kube.ObjRef{Kind: "Namespace", Name: name, UID: ns.UID})
	}
	rel := v1test.NewHelmRelease("dbns", 1, release.StatusDeployed, "1.17.1")
	rel.Namespace = empty
	rel.Chart.Metadata.Name = helmx.DBNamespaceChart
	objs := append([]client.Object{system}, dbNamespaces...)
	for _, o := range v1test.ReleaseSecrets(t, rel) {
		o.SetNamespace(empty)
		objs = append(objs, o)
	}
	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), uidPreconditions())
	sc, _ := newContext(t, c)
	require.NoError(t, sc.Ledger.Save(t.Context(), &state.Ledger{SystemNamespaceUID: "system-uid", DBNamespaces: refs}))

	o := Options{SystemNamespace: systemNS}
	f := &finalizer{opts: o.withDefaults(), res: &Result{}}
	want := "the v1 Helm release " + empty + "/dbns remains"
	left, err := f.v1Remains(t.Context(), sc)
	require.NoError(t, err)
	assert.Contains(t, left, want, "before remove-v1-platform")

	require.NoError(t, f.removeV1Platform(t.Context(), sc))
	got := &corev1.Namespace{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: empty}, got))
	require.NotContains(t, got.Labels, inventory.DBNamespaceLabel, "remove-v1-platform took v1's label off")
	left, err = f.v1Remains(t.Context(), sc)
	require.NoError(t, err)
	assert.Contains(t, left, want, "after remove-v1-platform")
}

// platformObject returns a Secret or ConfigMap of the system namespace.
func platformObject(kind, name string) client.Object { //nolint:ireturn // a Secret or a ConfigMap.
	meta := metav1.ObjectMeta{Namespace: systemNS, Name: name, UID: types.UID(kind + "-" + name)}
	if kind == "Secret" {
		return &corev1.Secret{ObjectMeta: meta}
	}
	return &corev1.ConfigMap{ObjectMeta: meta}
}

// TestRemoveV1Credentials checks that finalize deletes v1's credentials
// Secret of each adopted database only once its cluster reads another
// Secret that exists, records the deletions in the ledger first, keeps the
// others with a note, and finds nothing left to delete at its verify.
func TestRemoveV1Credentials(t *testing.T) {
	t.Parallel()
	psmdbGVK := schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"}
	pgGVK := schema.GroupVersionKind{Group: "pgv2.percona.com", Version: "v2", Kind: "PerconaPGCluster"}
	cr := func(gvk schema.GroupVersionKind, name string, path []string, value any) client.Object {
		u := newObject(gvk, name)
		require.NoError(t, unstructured.SetNestedField(u.Object, value, path...))
		return u
	}
	secret := func(name string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: name, UID: types.UID("Secret-" + name)}}
	}
	objs := []client.Object{
		v1test.NewNamespace(systemNS, nil), v1test.NewDBNamespace(testNS),
		// The cluster reads v2's Secret: v1's goes.
		cr(pxcGVK, "moved", []string{"spec", "secretsName"}, "moved-credentials"),
		secret("everest-secrets-moved"), secret("moved-credentials"),
		// A provider that names v1's Secret: it stays.
		cr(psmdbGVK, "stays", []string{"spec", "secrets", "users"}, "everest-secrets-stays"),
		secret("everest-secrets-stays"),
		// The cluster reads a Secret that doesn't exist yet: v1's stays.
		cr(pxcGVK, "early", []string{"spec", "secretsName"}, "early-credentials"),
		secret("everest-secrets-early"),
		// PostgreSQL, the postgres user under the operator's default name.
		cr(pgGVK, "pg", []string{"spec", "users"}, []any{map[string]any{"name": "postgres"}}),
		secret("everest-secrets-pg"), secret("pg-pguser-postgres"),
		// No v1 Secret: nothing to do.
		cr(pxcGVK, "fresh", []string{"spec", "secretsName"}, "fresh-credentials"), secret("fresh-credentials"),
	}
	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), uidPreconditions())
	sc, out := newContext(t, c)

	res := &Result{}
	db := func(name, engine string) Database { return Database{Namespace: testNS, Name: name, Engine: engine} }
	f := &finalizer{opts: Options{SystemNamespace: systemNS}.withDefaults(), res: res, readiness: &Readiness{Adopted: []Database{
		db("moved", "pxc"), db("stays", "psmdb"), db("early", "pxc"), db("pg", "postgresql"), db("fresh", "pxc"),
	}}}
	require.NoError(t, f.removeV1Credentials(t.Context(), sc))

	for name, gone := range map[string]bool{
		"everest-secrets-moved": true, "moved-credentials": false,
		"everest-secrets-stays": false, "everest-secrets-early": false,
		"everest-secrets-pg": true, "pg-pguser-postgres": false, "fresh-credentials": false,
	} {
		err := c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: name}, &corev1.Secret{})
		assert.Equal(t, gone, apierrors.IsNotFound(err), "%s: deleted %t (%v)", name, gone, err)
	}
	assert.ElementsMatch(t, []string{"Secret " + testNS + "/everest-secrets-moved", "Secret " + testNS + "/everest-secrets-pg"}, res.Deleted)
	assert.ElementsMatch(t, []string{
		"kept Secret " + testNS + "/everest-secrets-stays: the cluster of " + testNS + "/stays still reads it, as its provider names it",
		"kept Secret " + testNS + "/everest-secrets-early: the cluster of " + testNS + "/early reads early-credentials, which doesn't exist yet",
	}, res.Notes)
	assert.Contains(t, out.String(), "kept Secret "+testNS+"/everest-secrets-stays")

	l, err := sc.Ledger.Load(t.Context())
	require.NoError(t, err)
	recorded := make([]string, 0, len(l.V1Removals))
	for _, r := range l.V1Removals {
		assert.True(t, r.Deleted, r.Object.Name)
		recorded = append(recorded, r.Object.Name)
	}
	assert.ElementsMatch(t, []string{"everest-secrets-moved", "everest-secrets-pg"}, recorded, "recorded in the ledger")

	require.NoError(t, f.verifyV1Credentials(t.Context(), sc))
	n := len(res.Deleted)
	require.NoError(t, f.removeV1Credentials(t.Context(), sc), "running again")
	assert.Len(t, res.Deleted, n, "running again deletes nothing")

	t.Run("verify finds a Secret left", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, objs...)
		sc, _ := newContext(t, c)
		f := &finalizer{opts: f.opts, res: &Result{}, readiness: &Readiness{Adopted: []Database{db("moved", "pxc")}}}
		assert.ErrorContains(t, f.verifyV1Credentials(t.Context(), sc), "Secret "+testNS+"/everest-secrets-moved remains")
	})
}

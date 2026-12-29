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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func stepByID(t *testing.T, o Options, id string) func(context.Context, *fixture) error {
	t.Helper()
	for _, s := range Steps(o) {
		if s.ID == id {
			return func(ctx context.Context, f *fixture) error { return s.Run(ctx, f.sc) }
		}
	}
	t.Fatalf("no step %s", id)
	return nil
}

// TestStepsDoNothingWithNothingRecorded runs every step but verify, which
// waits for v1, on a ledger and an export that record nothing: nothing is
// written, and Helm isn't asked for anything.
func TestStepsDoNothingWithNothingRecorded(t *testing.T) {
	t.Parallel()

	for _, s := range Steps(Options{}) {
		if s.ID == StepVerify {
			continue
		}
		t.Run(s.ID, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			h := &fakeHelm{}
			run := stepByID(t, h.options(Options{}), s.ID)
			require.NoError(t, run(t.Context(), f))
			require.NoError(t, run(t.Context(), f), "a step runs again")
			assert.Empty(t, f.writes.list())
			assert.Empty(t, h.calls)
		})
	}
}

func TestDeleteV2Objects(t *testing.T) {
	t.Parallel()

	ours := map[string]string{state.ManagedByLabel: state.ManagedBy}
	bsOurs := obj("backup.openeverest.io/v1", "BackupStorage", "db", "s3", "bs-1")
	bsOurs.SetLabels(ours)
	bsTheirs := obj("backup.openeverest.io/v1", "BackupStorage", "db", "theirs", "bs-2")
	mdOurs := obj("monitoring.openeverest.io/v1", "MonitoringDestination", "db", "pmm", "md-1")
	mdOurs.SetAnnotations(map[string]string{state.CreatedByAnnotation: "m-1"})
	token := secret("db", "pmm-pmm-token", "s-1", ours)
	blob := secret(sysNS, "openeverest-v1-to-v2-export-1-0", "s-2", map[string]string{state.ManagedByLabel: state.ManagedBy, state.BlobLabel: "export"})
	creds := secret("db", "s3", "s-3", map[string]string{common.OpenEverestBackupStorageClassLabel: "s3"})
	accounts := secret(sysNS, "everest-accounts", "s-4", ours)

	// The fake client can't list the metadata of kinds it has no types of,
	// as uninstall.Check does: the BackupStorage that isn't the migration's
	// is checked apart.
	f := newFixture(t, nil, bsTheirs)
	theirs, err := ourObjects(t.Context(), f.c, bsTheirs.GroupVersionKind())
	require.NoError(t, err)
	assert.Empty(t, theirs)

	f = newFixture(t, nil, bsOurs, mdOurs, token, blob, creds, accounts)
	h := &fakeHelm{}
	require.NoError(t, stepByID(t, h.options(Options{}), StepDeleteV2Objects)(t.Context(), f))

	for _, u := range []*unstructured.Unstructured{bsOurs, mdOurs} {
		_, err := kube.Get(t.Context(), f.c, u.GroupVersionKind(), u.GetNamespace(), u.GetName())
		assert.True(t, apierrors.IsNotFound(err), "%s deleted", u.GetName())
	}
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(token), &corev1.Secret{})))
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(blob), &corev1.Secret{}), "the migration's state stays")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(creds), &corev1.Secret{}), "v1's credentials stay")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(accounts), &corev1.Secret{}), "restore-platform restores it")
}

// convertedBackup returns a Backup adopt converted from the v1 backup
// name, or the user's when not ours.
func convertedBackup(name string, uid types.UID, policy string, ours bool) *unstructured.Unstructured {
	b := obj("backup.openeverest.io/v1", "Backup", "db", name, uid)
	if ours {
		b.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy, state.V1BackupLabel: name})
		b.SetAnnotations(map[string]string{state.CreatedByAnnotation: "m-1"})
	}
	b.Object["spec"] = map[string]any{
		"storageRef":     map[string]any{"name": "s3"},
		"deletionPolicy": policy,
		"origin":         map[string]any{"type": "External", "external": map[string]any{"path": "orders/uid/" + name}},
	}
	return b
}

// TestDeleteV2ObjectsDeletesConvertedBackups: after an adopt interrupted
// before its Instance, rollback deletes the Backups adopt converted v1's
// backups to, which are Retain, so v1's backups stay in the storage, and
// none of the user's.
func TestDeleteV2ObjectsDeletesConvertedBackups(t *testing.T) {
	t.Parallel()

	ours := convertedBackup("orders-b1", "b-1", "Retain", true)
	theirs := convertedBackup("mine", "b-2", "Retain", false)
	f := newFixture(t, nil, ours, theirs)
	require.NoError(t, stepByID(t, (&fakeHelm{}).options(Options{}), StepDeleteV2Objects)(t.Context(), f))

	_, err := kube.Get(t.Context(), f.c, ours.GroupVersionKind(), ours.GetNamespace(), ours.GetName())
	assert.True(t, apierrors.IsNotFound(err), "the converted Backup is deleted")
	_, err = kube.Get(t.Context(), f.c, theirs.GroupVersionKind(), theirs.GetNamespace(), theirs.GetName())
	require.NoError(t, err, "the user's Backup stays")
	assert.Equal(t, []string{"delete db/orders-b1"}, f.writes.list())
	require.NoError(t, stepByID(t, (&fakeHelm{}).options(Options{}), StepDeleteV2Objects)(t.Context(), f), "a step runs again")
}

// TestDeleteV2ObjectsKeepsConvertedData: a converted Backup that would
// delete its data on deletion is never deleted.
func TestDeleteV2ObjectsKeepsConvertedData(t *testing.T) {
	t.Parallel()

	f := newFixture(t, nil, convertedBackup("orders-b1", "b-1", "Delete", true))
	err := stepByID(t, (&fakeHelm{}).options(Options{}), StepDeleteV2Objects)(t.Context(), f)
	require.ErrorContains(t, err, "deleting it would delete a backup of v1's")
	assert.Empty(t, f.writes.list())
}

func TestDeleteV2ObjectsWaitsForWhatV2Protects(t *testing.T) {
	t.Parallel()

	held := secret("db", "theirs", "s-1", nil)
	held.Finalizers = []string{common.OpenEverestInUseProtectionFinalizer}
	f := newFixture(t, nil, held)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := stepByID(t, (&fakeHelm{}).options(Options{}), StepDeleteV2Objects)(ctx, f)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "v2 still protects Secret db/theirs")
	assert.Contains(t, err.Error(), "delete them, then run rollback again")
}

func TestUninstallV2(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	before, after := started.Add(-time.Hour), started.Add(time.Minute)
	core := newRelease(sysNS, "everest-system", 1, release.StatusDeployed, helmx.CoreChart, "2.0.0", after)
	v1Main := newRelease(sysNS, "everest-system", 1, release.StatusDeployed, helmx.CoreChart, "1.17.1", before)
	pxc := newRelease(sysNS, "percona-xtradb-cluster", 1, release.StatusDeployed, "percona-xtradb-cluster", "0.6.0", after)
	pendingPG := newRelease(sysNS, "percona-postgresql", 1, release.StatusPendingInstall, "percona-postgresql", "0.8.0", after)
	oldOther := newRelease(sysNS, "other", 1, release.StatusFailed, "other", "1.0.0", before)
	coreRec := state.ReleaseRecord{Name: "everest-system", Namespace: sysNS, Chart: helmx.CoreChart, Version: "2.0.0", Records: []kube.ObjRef{{UID: "core-1"}}}
	pxcRec := state.ReleaseRecord{Name: "percona-xtradb-cluster", Namespace: sysNS, Chart: "percona-xtradb-cluster", Records: []kube.ObjRef{{UID: "pxc-1"}}}

	testCases := []struct {
		name      string
		core      bool
		records   []*corev1.Secret
		ledger    []state.ReleaseRecord
		wantCalls []string
		wantErr   error
	}{
		{
			name:      "the providers switch recorded, and an interrupted install",
			records:   []*corev1.Secret{recordSecret(t, pxc, "pxc-1"), recordSecret(t, pendingPG, "pg-1"), recordSecret(t, oldOther, "o-1")},
			ledger:    []state.ReleaseRecord{coreRec, pxcRec},
			wantCalls: []string{"uninstall everest-system/percona-xtradb-cluster", "recover everest-system/percona-postgresql"},
		},
		{
			name:      "core, recorded",
			core:      true,
			records:   []*corev1.Secret{recordSecret(t, core, "core-1")},
			ledger:    []state.ReleaseRecord{coreRec, pxcRec},
			wantCalls: []string{"uninstall everest-system/everest-system"},
		},
		{
			name:      "core, created since switch but not recorded",
			core:      true,
			records:   []*corev1.Secret{recordSecret(t, core, "core-2")},
			ledger:    []state.ReleaseRecord{coreRec},
			wantCalls: []string{"uninstall everest-system/everest-system"},
		},
		{
			// switch failed at install-core: v2's images couldn't be pulled,
			// so the hook of its uninstall couldn't run either.
			name:      "core, failed to install",
			core:      true,
			records:   []*corev1.Secret{recordSecret(t, newRelease(sysNS, "everest-system", 1, release.StatusFailed, helmx.CoreChart, "2.0.0", after), "core-1")},
			ledger:    []state.ReleaseRecord{coreRec},
			wantCalls: []string{"uninstall everest-system/everest-system"},
		},
		{
			name:    "a release with a v1 record is never uninstalled",
			core:    true,
			records: []*corev1.Secret{recordSecret(t, v1Main, "v1-1"), recordSecret(t, newRelease(sysNS, "everest-system", 2, release.StatusDeployed, helmx.CoreChart, "2.0.0", before), "core-1")},
			ledger:  []state.ReleaseRecord{coreRec},
		},
		{
			name:    "core, neither recorded nor created since switch",
			core:    true,
			records: []*corev1.Secret{recordSecret(t, newRelease(sysNS, "everest-system", 1, release.StatusDeployed, helmx.CoreChart, "2.0.0", before), "core-2")},
			ledger:  []state.ReleaseRecord{coreRec},
			wantErr: helmx.ErrNotOurs,
		},
		{
			name:    "the v1 release of the same name is never uninstalled",
			core:    true,
			records: []*corev1.Secret{recordSecret(t, v1Main, "v1-1")},
			ledger:  []state.ReleaseRecord{coreRec},
		},
		{
			name:   "nothing installed",
			core:   true,
			ledger: []state.ReleaseRecord{coreRec},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := make([]client.Object, 0, len(tc.records))
			h := &fakeHelm{releases: make(map[string]*release.Release)}
			for _, s := range tc.records {
				objs = append(objs, s)
				rel, err := helmx.ReleaseFromRecord(s)
				require.NoError(t, err)
				h.releases[rel.Namespace+"/"+rel.Name] = rel
			}
			f := newFixture(t, &state.Ledger{V2Releases: tc.ledger}, objs...)
			id := StepUninstallProviders
			if tc.core {
				id = StepUninstallCore
			}
			err := stepByID(t, h.options(Options{SwitchStarted: started}), id)(t.Context(), f)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.Empty(t, h.calls)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantCalls, h.calls)
			for _, o := range h.uninstall {
				assert.True(t, o.DisableHooks, "v2's hooks run its images, which may be what made switch fail")
			}
		})
	}
}

// TestUninstallCoreChecksInUse: the core release isn't uninstalled while
// v2 protects objects, as its pre-delete hook would refuse.
func TestUninstallCoreChecksInUse(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	core := newRelease(sysNS, "everest-system", 1, release.StatusDeployed, helmx.CoreChart, "2.0.0", started.Add(time.Minute))
	held := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "s3", Finalizers: []string{"openeverest.io/in-use-protection"}}}
	f := newFixture(t, &state.Ledger{V2Releases: []state.ReleaseRecord{{Name: "everest-system", Namespace: sysNS, Chart: helmx.CoreChart, Records: []kube.ObjRef{{UID: "core-1"}}}}},
		recordSecret(t, core, "core-1"), held,
	)
	h := &fakeHelm{releases: map[string]*release.Release{sysNS + "/everest-system": core}}
	err := stepByID(t, h.options(Options{SwitchStarted: started}), StepUninstallCore)(t.Context(), f)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "db/s3")
	assert.Empty(t, h.calls)
}

func TestRestoreOwnership(t *testing.T) {
	t.Parallel()

	storage := obj("everest.percona.com/v1alpha1", "BackupStorage", "db", "s3", "bs-1")
	creds := secret("db", "s3", "s-1", map[string]string{common.OpenEverestBackupStorageClassLabel: "s3", "keep": "me"})
	creds.Annotations = map[string]string{common.AttachedStoragesAnnotation: "0"}
	backup := obj("pxc.percona.com/v1", "PerconaXtraDBClusterBackup", "db", "b-1", "pb-1")
	backup.SetFinalizers([]string{"internal.percona.com/release-lock"}) // the operator's, since switch
	moved := secret("db", "moved", "s-2", nil)

	controller := true
	toStorage := metav1.OwnerReference{APIVersion: "everest.percona.com/v1alpha1", Kind: "BackupStorage", Name: "s3", UID: "bs-1", Controller: &controller}
	toGone := metav1.OwnerReference{APIVersion: "everest.percona.com/v1alpha1", Kind: "DatabaseClusterBackup", Name: "b-1", UID: "dbb-1"}
	l := &state.Ledger{
		StrippedOwnerRefs: []state.OwnerRefRecord{
			{Object: kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "db", Name: "s3", UID: "s-1"}, OwnerRefs: []metav1.OwnerReference{toStorage}},
			{Object: ref(backup), OwnerRefs: []metav1.OwnerReference{toGone}},
			{Object: kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "db", Name: "moved", UID: "s-old"}, OwnerRefs: []metav1.OwnerReference{toStorage}},
		},
		StrippedFinalizers: []state.FinalizerRecord{{Object: ref(backup), Finalizers: []string{"percona.com/delete-backup"}}},
		AddedLabels:        []state.LabelRecord{{Object: kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "db", Name: "s3", UID: "s-1"}, Labels: map[string]string{common.OpenEverestBackupStorageClassLabel: "s3"}}},
	}
	f := newFixture(t, l, storage, creds, backup, moved)
	o := (&fakeHelm{}).options(Options{})
	run := stepByID(t, o, StepRestoreOwnership)
	err := (&rollback{o: o}).notRestored(t.Context(), f.sc, l)
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "would add the owner references BackupStorage")
	assert.Contains(t, err.Error(), "would add the finalizers percona.com/delete-backup")
	require.NoError(t, run(t.Context(), f))
	require.NoError(t, (&rollback{o: o}).notRestored(t.Context(), f.sc, l), "verify finds it all restored")

	got := &corev1.Secret{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(creds), got))
	assert.Equal(t, []metav1.OwnerReference{toStorage}, got.OwnerReferences)
	assert.Equal(t, map[string]string{"keep": "me"}, got.Labels)
	assert.Empty(t, got.Annotations)

	b := f.get(t, ref(backup))
	assert.Equal(t, []string{"percona.com/delete-backup", "internal.percona.com/release-lock"}, b.GetFinalizers(), "v1's first, as before switch")
	assert.Empty(t, b.GetOwnerReferences(), "its owner is gone")
	assert.Contains(t, f.out.String(), "skip the owner DatabaseClusterBackup b-1")

	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(moved), got))
	assert.Empty(t, got.OwnerReferences, "another object has the name now")

	n := len(f.writes.list())
	require.NoError(t, run(t.Context(), f))
	assert.Len(t, f.writes.list(), n, "running again changes nothing")
}

// TestRestoreOwnershipPutsBackMarks: rollback puts back the marks adopt
// removed from the operators' backups, for v1's schedules and v1 to find
// them as before, and leaves a mark the object has again alone.
func TestRestoreOwnershipPutsBackMarks(t *testing.T) {
	t.Parallel()

	psmdb := obj("psmdb.percona.com/v1", "PerconaServerMongoDBBackup", "db", "cron-a-1", "psmdb-b-1")
	psmdb.SetLabels(map[string]string{"app.kubernetes.io/instance": "a"})
	pxc := obj("pxc.percona.com/v1", "PerconaXtraDBClusterBackup", "db", "cron-b-1", "pxc-b-1")
	pg := obj("pgv2.percona.com/v2", "PerconaPGBackup", "db", "c-repo1-full-x1", "pg-b-1")
	again := obj("psmdb.percona.com/v1", "PerconaServerMongoDBBackup", "db", "cron-a-2", "psmdb-b-2")
	again.SetLabels(map[string]string{"percona.com/backup-ancestor": "since"})
	l := &state.Ledger{RemovedMarks: []state.MarkRecord{
		{Object: ref(psmdb), Labels: map[string]string{"percona.com/backup-ancestor": "daily"}},
		{
			Object:        ref(pxc),
			Labels:        map[string]string{"percona.com/backup-ancestor": "a1b2c-daily", "percona.com/backup-type": "cron"},
			SchedulerName: "daily",
		},
		{Object: ref(pg), GenerateName: "c-repo1-full-"},
		{Object: ref(again), Labels: map[string]string{"percona.com/backup-ancestor": "daily"}},
	}}
	f := newFixture(t, l, psmdb, pxc, pg, again)
	o := (&fakeHelm{}).options(Options{})
	err := (&rollback{o: o}).notRestored(t.Context(), f.sc, l)
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "would put back the label percona.com/backup-ancestor")
	assert.Contains(t, err.Error(), "would put back generateName")
	run := stepByID(t, o, StepRestoreOwnership)
	require.NoError(t, run(t.Context(), f))
	require.NoError(t, (&rollback{o: o}).notRestored(t.Context(), f.sc, l), "verify finds it all restored")

	assert.Equal(t, map[string]string{"app.kubernetes.io/instance": "a", "percona.com/backup-ancestor": "daily"}, f.get(t, ref(psmdb)).GetLabels())
	got := f.get(t, ref(pxc))
	assert.Equal(t, map[string]string{"percona.com/backup-ancestor": "a1b2c-daily", "percona.com/backup-type": "cron"}, got.GetLabels())
	name, _, _ := unstructured.NestedString(got.Object, "schedulerName")
	assert.Equal(t, "daily", name)
	assert.Equal(t, "c-repo1-full-", f.get(t, ref(pg)).GetGenerateName())
	assert.Equal(t, map[string]string{"percona.com/backup-ancestor": "since"}, f.get(t, ref(again)).GetLabels(), "the value it has now stays")

	n := len(f.writes.list())
	require.NoError(t, run(t.Context(), f))
	assert.Len(t, f.writes.list(), n, "running again changes nothing")
}

func TestRemovePins(t *testing.T) {
	t.Parallel()

	pxc := obj("pxc.percona.com/v1", "PerconaXtraDBCluster", "db", "pxc", "pxc-1")
	require.NoError(t, unstructured.SetNestedField(pxc.Object, "percona/pxc-operator:1.18.0", "spec", "initContainer", "image"))
	pxc.SetAnnotations(map[string]string{state.InitImagePinAnnotation: `{"field":"/spec/initContainer/image"}`, "other": "kept"})
	psmdb := obj("psmdb.percona.com/v1", "PerconaServerMongoDB", "db", "mongo", "psmdb-1")
	require.NoError(t, unstructured.SetNestedField(psmdb.Object, "pinned", "spec", "initImage"))
	other := obj("psmdb.percona.com/v1", "PerconaServerMongoDB", "db", "other", "psmdb-new")
	require.NoError(t, unstructured.SetNestedField(other.Object, "pinned", "spec", "initImage"))
	l := &state.Ledger{Pins: []state.PinRecord{
		{Object: ref(pxc), Field: "/spec/initContainer/image", Image: "percona/pxc-operator:1.18.0"},
		{Object: ref(psmdb), Field: "/spec/initImage", Image: "pinned", Previous: "mine"},
		{Object: kube.ObjRef{APIVersion: "psmdb.percona.com/v1", Kind: "PerconaServerMongoDB", Namespace: "db", Name: "other", UID: "psmdb-old"}, Field: "/spec/initImage", Image: "pinned"},
	}}
	f := newFixture(t, l, pxc, psmdb, other)
	run := stepByID(t, (&fakeHelm{}).options(Options{}), StepRemovePins)
	require.NoError(t, run(t.Context(), f))

	got := f.get(t, ref(pxc))
	_, found, _ := unstructured.NestedFieldNoCopy(got.Object, "spec", "initContainer", "image")
	assert.False(t, found)
	assert.Equal(t, map[string]string{"other": "kept"}, got.GetAnnotations())
	img, _, _ := unstructured.NestedString(f.get(t, ref(psmdb)).Object, "spec", "initImage")
	assert.Equal(t, "mine", img)
	img, _, _ = unstructured.NestedString(f.get(t, ref(other)).Object, "spec", "initImage")
	assert.Equal(t, "pinned", img, "another object has the name now")

	n := len(f.writes.list())
	require.NoError(t, run(t.Context(), f))
	assert.Len(t, f.writes.list(), n, "running again changes nothing")
}

func TestRestorePlatform(t *testing.T) {
	t.Parallel()

	exported := obj("v1", "Secret", sysNS, "everest-accounts", "old-uid")
	exported.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "Helm"})
	exported.SetAnnotations(map[string]string{helmReleaseNameAnnotation: "everest-system", helmReleaseNamespaceAnnotation: sysNS})
	exported.Object["data"] = map[string]any{"users.yaml": "djE="}
	exported.Object["type"] = "Opaque"
	rbac := obj("v1", "ConfigMap", sysNS, "everest-rbac", "old-rbac")
	rbac.Object["data"] = map[string]any{"enabled": "true"}

	live := secret(sysNS, "everest-accounts", "live-uid", map[string]string{"app.kubernetes.io/managed-by": state.ManagedBy})
	live.Data = map[string][]byte{"users.yaml": []byte("v2")}
	live.Type = corev1.SecretTypeOpaque
	blocklist := secret(sysNS, "everest-blocklist", "bl-uid", map[string]string{state.ManagedByLabel: state.ManagedBy})
	jwt := secret(sysNS, "everest-jwt", "jwt-uid", nil)
	// switch kept v1's TLS Secret, removing only Helm's ownership; a user
	// then changed a password under v2, in the accounts Secret it kept.
	tls := secret(sysNS, "everest-server-tls", "tls-uid", map[string]string{"team": "a"})
	tls.Annotations = map[string]string{resourcePolicyAnnotation: "keep", "note": "x"}
	tls.Data = map[string][]byte{"tls.crt": []byte("renewed")}
	exportedTLS := obj("v1", "Secret", sysNS, "everest-server-tls", "tls-uid")
	exportedTLS.SetLabels(map[string]string{managedByLabel: "Helm"})
	exportedTLS.SetAnnotations(map[string]string{helmReleaseNameAnnotation: "everest-system", helmReleaseNamespaceAnnotation: sysNS})
	exportedTLS.Object["data"] = map[string]any{"tls.crt": "djE="}

	f := newFixture(t, nil, live, blocklist, jwt, tls)
	o := (&fakeHelm{}).options(Options{Export: &Export{Platform: []*unstructured.Unstructured{exported, rbac, exportedTLS}}})
	run := stepByID(t, o, StepRestorePlatform)
	require.ErrorIs(t, stepByID(t, o, StepVerify)(t.Context(), f), report.ErrVerification, "not restored yet")
	require.NoError(t, run(t.Context(), f))

	got := &corev1.Secret{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(live), got))
	assert.Equal(t, types.UID("live-uid"), got.UID)
	assert.Equal(t, []byte("v1"), got.Data["users.yaml"])
	assert.Equal(t, exported.GetLabels(), got.Labels)
	assert.Equal(t, exported.GetAnnotations(), got.Annotations)
	cm := &corev1.ConfigMap{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKey{Namespace: sysNS, Name: "everest-rbac"}, cm))
	assert.Equal(t, "true", cm.Data["enabled"])
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(blocklist), got)), "switch created it")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(jwt), got), "not the migration's")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(tls), got))
	assert.Equal(t, []byte("renewed"), got.Data["tls.crt"], "what changed under v2 stays")
	assert.Equal(t, map[string]string{managedByLabel: "Helm", "team": "a"}, got.Labels)
	assert.Equal(t, map[string]string{helmReleaseNameAnnotation: "everest-system", helmReleaseNamespaceAnnotation: sysNS, "note": "x"}, got.Annotations)
	notRestored, err := (&rollback{o: o}).platformNotRestored(t.Context(), f.sc)
	require.NoError(t, err)
	assert.Empty(t, notRestored)

	n := len(f.writes.list())
	require.NoError(t, run(t.Context(), f))
	assert.Len(t, f.writes.list(), n, "running again changes nothing")
}

func TestRestorePlatformRestoresTheServerService(t *testing.T) {
	t.Parallel()

	v1Labels := map[string]string{"app.kubernetes.io/name": "everest", "app.kubernetes.io/component": "everest", managedByLabel: "Helm"}
	v1Annotations := map[string]string{helmReleaseNameAnnotation: "everest", helmReleaseNamespaceAnnotation: sysNS}
	exported := obj("v1", "Service", sysNS, "everest", "svc-uid")
	exported.SetLabels(v1Labels)
	exported.SetAnnotations(v1Annotations)
	v1Selector := map[string]string{"app.kubernetes.io/name": "everest-server"}
	exported.Object["spec"] = map[string]any{
		"type":     "NodePort",
		"selector": map[string]any{"app.kubernetes.io/name": "everest-server"},
		// encoding/json decodes the export's numbers as float64.
		"ports": []any{map[string]any{"name": "https", "port": float64(443), "targetPort": "https", "nodePort": float64(30443)}},
	}
	gone := obj("v1", "Service", sysNS, "everest-operator-metrics", "metrics-uid")
	elsewhere := obj("v1", "Service", "everest", "everest", "db-uid")
	// switch handed it over to v2's controller, which points it at v2's
	// server, without Helm's or GitOps' marks.
	live := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: sysNS, Name: "everest", UID: "svc-uid",
			Labels: map[string]string{
				"app.kubernetes.io/name": "everest", "app.kubernetes.io/component": "everest",
				common.ServerServiceLabel: common.ServerServiceValue,
			},
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeNodePort,
			Selector: common.ServerSelectorLabels(),
			Ports:    []corev1.ServicePort{{Name: "https", Port: 443, TargetPort: intstr.FromInt32(common.ServerPort), NodePort: 30443}},
		},
	}
	other := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "everest", Name: "everest", UID: "db-uid", Labels: map[string]string{"team": "a"}}}

	f := newFixture(t, nil, live, other)
	o := (&fakeHelm{}).options(Options{Export: &Export{Services: []*unstructured.Unstructured{exported, gone, elsewhere}}})
	run := stepByID(t, o, StepRestorePlatform)
	require.NoError(t, run(t.Context(), f))

	got := &corev1.Service{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(live), got))
	assert.Equal(t, v1Labels, got.Labels, "without v2's controller's label")
	assert.Equal(t, v1Annotations, got.Annotations)
	assert.Equal(t, v1Selector, got.Spec.Selector, "v1's server")
	assert.Equal(t, intstr.FromString("https"), got.Spec.Ports[0].TargetPort)
	assert.Equal(t, int32(30443), got.Spec.Ports[0].NodePort, "its node port")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(other), got))
	assert.Equal(t, map[string]string{"team": "a"}, got.Labels, "not of the system namespace")

	n := len(f.writes.list())
	require.NoError(t, run(t.Context(), f))
	assert.Len(t, f.writes.list(), n, "running again changes nothing")
}

// TestRestorePlatformDeletesV2s checks that restore-platform deletes v2's
// platform objects that switch created, or v2 since switch started, and
// leaves v1's, untouched by switch, as they are.
func TestRestorePlatformDeletesV2s(t *testing.T) {
	t.Parallel()

	started := time.Now().Add(-time.Hour).UTC()
	created := func(name string, at time.Time, annotations map[string]string) *corev1.Secret {
		s := secret(sysNS, name, types.UID(name+"-uid"), nil)
		s.CreationTimestamp = metav1.NewTime(at)
		s.Annotations = annotations
		return s
	}
	ours := map[string]string{state.CreatedByAnnotation: "mig-1"}
	accounts := created("openeverest-accounts", started.Add(time.Minute), ours)
	initial := created("openeverest-initial-admin-password", started.Add(time.Minute), ours)
	jwt := created("openeverest-jwt", started.Add(2*time.Minute), map[string]string{resourcePolicyAnnotation: "keep"})
	blocklist := created("openeverest-session-blocklist", started.Add(3*time.Minute), nil)
	before := created("openeverest-auth-tokens", started.Add(-time.Hour), nil)
	rbac := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "openeverest-rbac", UID: "rbac-uid", Annotations: ours}}
	settings := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Namespace: sysNS, Name: "openeverest-settings", UID: "settings-uid", CreationTimestamp: metav1.NewTime(started.Add(-time.Hour)),
	}}
	v1Accounts := secret(sysNS, "everest-accounts", "v1-uid", map[string]string{managedByLabel: "Helm"})
	v1Accounts.Annotations = map[string]string{helmReleaseNameAnnotation: "everest", helmReleaseNamespaceAnnotation: sysNS}
	v1Accounts.Data = map[string][]byte{"users.yaml": []byte("v1")}
	exported := obj("v1", "Secret", sysNS, "everest-accounts", "v1-uid")
	exported.SetLabels(v1Accounts.Labels)
	exported.SetAnnotations(v1Accounts.Annotations)
	exported.Object["data"] = map[string]any{"users.yaml": "djE="}

	f := newFixture(t, nil, accounts, initial, jwt, blocklist, before, rbac, settings, v1Accounts)
	o := (&fakeHelm{}).options(Options{SwitchStarted: started, Export: &Export{Platform: []*unstructured.Unstructured{exported}}})
	run := stepByID(t, o, StepRestorePlatform)
	require.NoError(t, run(t.Context(), f))

	for _, s := range []*corev1.Secret{accounts, initial, jwt, blocklist} {
		assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(s), &corev1.Secret{})), "%s is deleted", s.Name)
	}
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(rbac), &corev1.ConfigMap{})), "switch created it")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(before), &corev1.Secret{}), "it was there before switch")
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(settings), &corev1.ConfigMap{}), "it was there before switch")
	got := &corev1.Secret{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(v1Accounts), got))
	assert.Equal(t, v1Accounts.ResourceVersion, got.ResourceVersion, "v1's accounts are left as they are")
	assert.Equal(t, []byte("v1"), got.Data["users.yaml"])
}

func TestRestoreHelmOwnership(t *testing.T) {
	t.Parallel()

	exp := obj("v1", "Namespace", "", "db", "")
	exp.SetLabels(map[string]string{managedByLabel: "everest", "team": "a"})
	exp.SetAnnotations(map[string]string{helmReleaseNameAnnotation: "db", helmReleaseNamespaceAnnotation: "db"})
	gone := obj("v1", "Namespace", "", "everest-olm", "")
	gone.SetAnnotations(map[string]string{helmReleaseNameAnnotation: "everest-system"})
	// switch marked it as v2's, and the system namespace as migrated.
	live := v1test.NewNamespace("db", map[string]string{
		"other": "x", common.ManagedNamespaceLabel: common.ManagedNamespaceValue, common.OriginLabel: common.OriginV1,
	})
	live.Annotations = map[string]string{contract.SwitchedAnnotation: "mig-1"}

	f := newFixture(t, nil, live)
	run := stepByID(t, (&fakeHelm{}).options(Options{Export: &Export{Namespaces: []*unstructured.Unstructured{exp, gone}}}), StepRestoreHelmOwnership)
	require.NoError(t, run(t.Context(), f))

	got := &corev1.Namespace{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKey{Name: "db"}, got))
	assert.Equal(t, map[string]string{managedByLabel: "everest", "other": "x"}, got.Labels)
	assert.Equal(t, exp.GetAnnotations(), got.Annotations)

	n := len(f.writes.list())
	require.NoError(t, run(t.Context(), f))
	assert.Len(t, f.writes.list(), n, "running again changes nothing")
}

func TestApproveInstallPlans(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	// plan returns an InstallPlan OLM made at at+age for the Subscriptions
	// owners.
	plan := func(name string, age int, approved bool, owners []string, csvs ...string) *unstructured.Unstructured {
		u := obj("operators.coreos.com/v1alpha1", "InstallPlan", "db", name, types.UID(name))
		u.SetCreationTimestamp(metav1.NewTime(at.Add(time.Duration(age) * time.Second)))
		for _, o := range owners {
			u.SetOwnerReferences(append(u.GetOwnerReferences(), metav1.OwnerReference{APIVersion: "operators.coreos.com/v1alpha1", Kind: "Subscription", Name: o, UID: types.UID("sub-" + o)}))
		}
		u.Object["spec"] = map[string]any{"approved": approved, "approval": "Manual", "clusterServiceVersionNames": toAny(csvs)}
		return u
	}
	csv := func(name string) *unstructured.Unstructured {
		u := obj("operators.coreos.com/v1alpha1", "ClusterServiceVersion", "db", name, types.UID(name))
		u.Object["status"] = map[string]any{"phase": csvSucceeded}
		return u
	}
	sub := func(name, csv string) state.SubscriptionRecord {
		return state.SubscriptionRecord{ObjRef: kube.ObjRef{APIVersion: "operators.coreos.com/v1alpha1", Kind: "Subscription", Namespace: "db", Name: name}, InstalledCSV: csv}
	}
	l := &state.Ledger{OLM: []state.OLMRecord{{
		Namespace:     "db",
		Subscriptions: []state.SubscriptionRecord{sub("pxc", "pxc.v1.18.0"), sub("psmdb", "psmdb.v1.21.0")},
	}}}
	both := []string{"pxc", "psmdb"}
	// installs has OLM install the CSVs of the InstallPlan once approved.
	installs := func(f *fixture) {
		watching, ok := f.c.(client.WithWatch)
		require.True(t, ok)
		f.sc.Client = interceptor.NewClient(watching, interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, o client.Object, p client.Patch, opts ...client.PatchOption) error {
				if err := c.Patch(ctx, o, p, opts...); err != nil {
					return err
				}
				u, ok := o.(*unstructured.Unstructured)
				require.True(t, ok)
				csvs, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "clusterServiceVersionNames")
				for _, name := range csvs {
					require.NoError(t, c.Create(ctx, csv(name)))
				}
				return nil
			},
		})
	}
	old := plan("install-old", 0, true, both, "pxc.v1.17.0")
	old.Object["status"] = map[string]any{"phase": "Complete"}
	f := newFixture(t, l,
		plan("install-partial", 7, false, []string{"pxc"}, "pxc.v1.18.0"),
		plan("install-ours", 5, false, both, "pxc.v1.18.0", "psmdb.v1.21.0"),
		plan("install-older", 2, false, both, "pxc.v1.18.0", "psmdb.v1.21.0"),
		plan("install-newer", 9, false, both, "pxc.v1.19.0"),
		old,
	)
	installs(f)
	run := stepByID(t, (&fakeHelm{}).options(Options{}), StepApproveInstallPlans)
	require.NoError(t, run(t.Context(), f))

	approved := func(f *fixture, name string) bool {
		b, _, _ := unstructured.NestedBool(f.get(t, kube.ObjRef{APIVersion: "operators.coreos.com/v1alpha1", Kind: "InstallPlan", Namespace: "db", Name: name}).Object, "spec", "approved")
		return b
	}
	assert.True(t, approved(f, "install-ours"), "the newest that installs every CSV")
	assert.False(t, approved(f, "install-partial"), "it leaves a CSV out")
	assert.False(t, approved(f, "install-older"), "OLM superseded it")
	assert.False(t, approved(f, "install-newer"), "v1 didn't run that version")
	assert.Contains(t, f.out.String(), "left unapproved: InstallPlan db/install-newer for pxc.v1.19.0")

	// Once v1's CSVs all succeeded, a pending InstallPlan for them, as v1
	// may leave, is left alone: OLM would replay it.
	require.NoError(t, f.c.Create(t.Context(), plan("install-again", 20, false, both, "pxc.v1.18.0")))
	require.NoError(t, run(t.Context(), f))
	assert.False(t, approved(f, "install-again"), "the CSVs it installs already run")

	// Once the approved InstallPlan completed, while its CSVs are still
	// installing, a pending InstallPlan OLM superseded, or v1 left, is left
	// alone: OLM would replay or fail it.
	ours := plan("install-ours", 5, true, both, "pxc.v1.18.0", "psmdb.v1.21.0")
	ours.Object["status"] = map[string]any{"phase": "Complete"}
	installing := func(name string) *unstructured.Unstructured {
		u := csv(name)
		u.Object["status"] = map[string]any{"phase": "Installing"}
		return u
	}
	f = newFixture(t, l, ours, installing("pxc.v1.18.0"), installing("psmdb.v1.21.0"),
		plan("install-superseded", 2, false, both, "pxc.v1.18.0"),
	)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	require.Error(t, run(ctx, f), "the CSVs don't succeed")
	assert.False(t, approved(f, "install-superseded"), "the CSVs it installs exist already")

	// While an approved InstallPlan is still running, none other is
	// approved; nor one OLM is still updating.
	running := plan("install-running", 0, true, both, "pxc.v1.18.0")
	running.Object["status"] = map[string]any{"phase": "Installing"}
	f = newFixture(t, l, running, plan("install-next", 5, false, both, "pxc.v1.18.0", "psmdb.v1.21.0"))
	ctx, cancel = context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	require.Error(t, run(ctx, f))
	assert.False(t, approved(f, "install-next"))

	f = newFixture(t, l, plan("install-changing", 5, false, both, "pxc.v1.18.0", "psmdb.v1.21.0"))
	settling := (&fakeHelm{}).options(Options{OLMSettle: time.Hour})
	ctx, cancel = context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	require.Error(t, stepByID(t, settling, StepApproveInstallPlans)(ctx, f))
	assert.False(t, approved(f, "install-changing"), "it hasn't stayed as it is for long enough")
}

// TestApproveInstallPlansStuck: the wait stops when a Subscription has
// said for a while that OLM can't resolve it, not when it just started
// to.
func TestApproveInstallPlansStuck(t *testing.T) {
	t.Parallel()

	subscription := func(ns string, since time.Time) *unstructured.Unstructured {
		u := obj("operators.coreos.com/v1alpha1", "Subscription", ns, "pxc", types.UID("sub-"+ns))
		u.Object["status"] = map[string]any{"conditions": []any{map[string]any{
			"type": "ResolutionFailed", "status": "True", "message": "no operators found in channel",
			"lastTransitionTime": since.UTC().Format(time.RFC3339),
		}}}
		return u
	}
	rec := func(ns string) state.OLMRecord {
		return state.OLMRecord{Namespace: ns, Subscriptions: []state.SubscriptionRecord{{
			ObjRef:       kube.ObjRef{APIVersion: "operators.coreos.com/v1alpha1", Kind: "Subscription", Namespace: ns, Name: "pxc"},
			InstalledCSV: "pxc.v1.18.0",
		}}}
	}
	l := &state.Ledger{OLM: []state.OLMRecord{rec("db-a"), rec("db-b")}}
	f := newFixture(t, l, subscription("db-a", time.Now()), subscription("db-b", time.Now().Add(-time.Hour)))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := stepByID(t, (&fakeHelm{}).options(Options{}), StepApproveInstallPlans)(ctx, f)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OLM can't install the Subscription db-b/pxc: ResolutionFailed")
	assert.Contains(t, err.Error(), "no operators found in channel")
	assert.Equal(t, csvTimeout+olmNamespaceTimeout, olmTimeout(2))
}

func toAny(s []string) []any {
	a := make([]any, len(s))
	for i, v := range s {
		a[i] = v
	}
	return a
}

func TestCheckNotAdopted(t *testing.T) {
	t.Parallel()

	controller := true
	adopted := obj("pxc.percona.com/v1", "PerconaXtraDBCluster", "db", "a", "a-1")
	adopted.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "core.openeverest.io/v1", Kind: "Instance", Name: "a", UID: "i-1", Controller: &controller}})
	free := obj("pxc.percona.com/v1", "PerconaXtraDBCluster", "db", "b", "b-1")
	l := &state.Ledger{PerconaCRs: []state.PerconaCRRecord{{ObjRef: ref(adopted)}, {ObjRef: ref(free)}, {ObjRef: kube.ObjRef{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster", Namespace: "db", Name: "gone"}}}}

	f := newFixture(t, l, adopted, free)
	err := CheckNotAdopted(t.Context(), f.c, l)
	require.ErrorIs(t, err, report.ErrPrecondition)
	assert.Contains(t, err.Error(), "db/a (Instance a)")
	assert.NotContains(t, err.Error(), "db/b")

	f = newFixture(t, l, free)
	require.NoError(t, CheckNotAdopted(t.Context(), f.c, l))
}

func TestVerifyPods(t *testing.T) {
	t.Parallel()

	pod := func(name string, uid types.UID, restarts int32) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: name, UID: uid},
			Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "pxc", RestartCount: restarts}}},
		}
	}
	l := &state.Ledger{
		PerconaCRs: []state.PerconaCRRecord{{ObjRef: kube.ObjRef{Namespace: "db", Name: "mysql"}}},
		SwitchSnapshot: &state.PodSnapshot{Pods: []state.PodRecord{
			{Namespace: "db", Name: "mysql-pxc-0", UID: "p0", Restarts: map[string]int32{"pxc": 1}},
			{Namespace: "db", Name: "mysql-pxc-1", UID: "p1", Restarts: map[string]int32{"pxc": 0}},
			{Namespace: "db", Name: "mysql-pxc-2", UID: "p2", Restarts: map[string]int32{"pxc": 0}},
			{Namespace: "db", Name: "mysql-backup-x1", UID: "j1"},
			{Namespace: "db", Name: "percona-xtradb-cluster-operator-5d4-abc", UID: "op"},
		}},
	}
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "mysql-pxc"}}

	f := newFixture(t, l, sts, pod("mysql-pxc-0", "p0", 1), pod("mysql-pxc-1", "p1", 0), pod("mysql-pxc-2", "p2", 0))
	require.NoError(t, verifyPods(t.Context(), f.c, l), "a Job's pod and an operator's pod may go")

	f = newFixture(t, l, sts, pod("mysql-pxc-0", "p0", 2), pod("mysql-pxc-1", "p1-new", 0))
	err := verifyPods(t.Context(), f.c, l)
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "container pxc of pod db/mysql-pxc-0 restarted 1 times")
	assert.Contains(t, err.Error(), "pod db/mysql-pxc-1 was replaced")
	assert.Contains(t, err.Error(), "pod db/mysql-pxc-2 was replaced")
}

func TestVerifyKept(t *testing.T) {
	t.Parallel()

	cr := obj("pxc.percona.com/v1", "PerconaXtraDBCluster", "db", "a", "a-new")
	v2 := newRelease(sysNS, "everest-system", 1, release.StatusDeployed, helmx.CoreChart, "2.0.0", time.Now())
	l := &state.Ledger{
		SystemNamespaceUID: "other-uid",
		PerconaCRs:         []state.PerconaCRRecord{{ObjRef: kube.ObjRef{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster", Namespace: "db", Name: "a", UID: "a-1"}}},
		V2Releases:         []state.ReleaseRecord{{Name: "everest-system", Namespace: sysNS}},
	}
	f := newFixture(t, l, cr, recordSecret(t, v2, "r-1"))
	r := &rollback{o: Options{SystemNamespace: sysNS}}
	err := r.verifyKept(t.Context(), f.sc, l)
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "the namespace everest-system was recreated")
	assert.Contains(t, err.Error(), "was recreated (uid a-new)")
	assert.Contains(t, err.Error(), "the v2 release everest-system/everest-system is still installed")
}

func TestArchive(t *testing.T) {
	t.Parallel()

	p := &state.Progress{State: state.StateRollingBack, Ledger: state.BlobRef{Name: "ledger", Generation: 3}, Export: state.BlobRef{Name: "export", Generation: 1}}
	for _, ph := range []string{state.PhasePrepare, state.PhaseSwitch, state.PhaseRollback, state.AdoptScope("db", "a")} {
		p.Phase(ph).State = state.StepDone
	}
	p.Databases = []state.DatabaseProgress{{Namespace: "db", Name: "a", State: state.DBv1, Step: "copy-secrets"}}
	Archive(p, time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC), "host/1")

	assert.Equal(t, state.StateRolledBack, p.State)
	assert.Empty(t, p.Phases)
	assert.True(t, p.Ledger.IsZero(), "the next prepare records a ledger anew")
	assert.True(t, p.Export.IsZero(), "the next prepare exports v1 anew")
	assert.Equal(t, state.DatabaseProgress{Namespace: "db", Name: "a", State: state.DBv1}, p.Databases[0])
	require.NotEmpty(t, p.History)
	assert.Equal(t, "rolled back to v1", p.History[len(p.History)-1].Result)
	require.NoError(t, state.CheckOrder(p, state.PhasePrepare, false))
	require.ErrorIs(t, state.CheckOrder(p, state.PhaseSwitch, false), report.ErrPrecondition)
	require.ErrorIs(t, state.CheckOrder(p, state.PhaseRollback, false), report.ErrPrecondition)
}

// TestApproveInstallPlansFailed: the wait stops, with OLM's message, as
// soon as OLM failed an InstallPlan of v1's operators, or a Subscription
// says so; a failed InstallPlan of other operators doesn't stop it.
func TestApproveInstallPlansFailed(t *testing.T) {
	t.Parallel()

	rec := state.OLMRecord{Namespace: "db", Subscriptions: []state.SubscriptionRecord{{
		ObjRef:       kube.ObjRef{APIVersion: "operators.coreos.com/v1alpha1", Kind: "Subscription", Namespace: "db", Name: "pxc"},
		InstalledCSV: "pxc.v1.18.0",
	}}}
	l := &state.Ledger{OLM: []state.OLMRecord{rec}}
	failed := func(name, csv string) *unstructured.Unstructured {
		u := obj("operators.coreos.com/v1alpha1", "InstallPlan", "db", name, types.UID(name))
		u.Object["spec"] = map[string]any{"approved": true, "approval": "Manual", "clusterServiceVersionNames": []any{csv}}
		u.Object["status"] = map[string]any{"phase": "Failed", "conditions": []any{map[string]any{
			"type": "Installed", "status": "False", "reason": "InstallComponentFailed",
			"message": "error validating existing CRs against new CRD's schema for \"perconaxtradbclusters.pxc.percona.com\"",
		}}}
		return u
	}
	run := func(f *fixture) error {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		return stepByID(t, (&fakeHelm{}).options(Options{}), StepApproveInstallPlans)(ctx, f)
	}

	err := run(newFixture(t, l, failed("install-other", "pxc.v1.19.0"), failed("install-v1", "pxc.v1.18.0")))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OLM failed the InstallPlan db/install-v1 for pxc.v1.18.0: InstallComponentFailed: error validating existing CRs")
	require.NotErrorIs(t, err, context.DeadlineExceeded, "it doesn't wait out the timeout")

	sub := obj("operators.coreos.com/v1alpha1", "Subscription", "db", "pxc", "sub")
	sub.Object["status"] = map[string]any{"conditions": []any{map[string]any{
		"type": "InstallPlanFailed", "status": "True", "reason": "InstallComponentFailed", "message": "the CRD would lose a stored version",
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339),
	}}}
	err = run(newFixture(t, l, sub))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OLM can't install the Subscription db/pxc: InstallPlanFailed")
	assert.Contains(t, err.Error(), "the CRD would lose a stored version")
}

func TestRanCSV(t *testing.T) {
	t.Parallel()
	sub := func(name, installed string) state.SubscriptionRecord {
		return state.SubscriptionRecord{ObjRef: kube.ObjRef{Namespace: "a-team", Name: name}, InstalledCSV: installed}
	}
	// olm records subs and CSVs given as name=phase.
	olm := func(subs []state.SubscriptionRecord, csvs ...string) state.OLMRecord {
		rec := state.OLMRecord{Namespace: "a-team", Subscriptions: subs, CSVPhases: make(map[string]string)}
		for _, c := range csvs {
			name, phase, _ := strings.Cut(c, "=")
			rec.CSVs = append(rec.CSVs, kube.ObjRef{Namespace: "a-team", Name: name})
			rec.CSVPhases[name] = phase
		}
		return rec
	}
	pg, psmdb, pxc := "percona-postgresql-operator", "percona-server-mongodb-operator", "percona-xtradb-cluster-operator"
	for name, tc := range map[string]struct {
		rec  state.OLMRecord
		want map[string]string
	}{
		"installed": {
			rec:  olm([]state.SubscriptionRecord{sub(psmdb, psmdb+".v1.23.1")}, psmdb+".v1.23.1=Succeeded"),
			want: map[string]string{psmdb: psmdb + ".v1.23.1"},
		},
		"ran without OLM recording it on the Subscription": {
			rec:  olm([]state.SubscriptionRecord{sub(pg, ""), sub(psmdb, psmdb+".v1.23.1")}, pg+".v3.1.0=Succeeded", psmdb+".v1.23.1=Succeeded"),
			want: map[string]string{pg: pg + ".v3.1.0", psmdb: psmdb + ".v1.23.1"},
		},
		"never ran": {
			rec:  olm([]state.SubscriptionRecord{sub(pg, "")}, psmdb+".v1.23.1=Succeeded"),
			want: map[string]string{pg: ""},
		},
		"didn't succeed": {
			rec:  olm([]state.SubscriptionRecord{sub(pg, ""), sub(pxc, "")}, pg+".v3.1.0=Failed", pxc+".v1.20.0=Pending"),
			want: map[string]string{pg: "", pxc: ""},
		},
		"of another package that starts with its name": {
			rec:  olm([]state.SubscriptionRecord{sub(pxc, "")}, pxc+"-foo.v1.0.0=Succeeded"),
			want: map[string]string{pxc: ""},
		},
		"two CSVs it could have run": {
			rec:  olm([]state.SubscriptionRecord{sub(pg, "")}, pg+".v3.0.0=Succeeded", pg+".v3.1.0=Succeeded"),
			want: map[string]string{pg: ""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			starting := startingCSVs(&state.Ledger{OLM: []state.OLMRecord{tc.rec}})
			for _, s := range tc.rec.Subscriptions {
				assert.Equal(t, tc.want[s.Name], ranCSV(tc.rec, s), s.Name)
				assert.Equal(t, tc.want[s.Name], starting["a-team/"+s.Name], "startingCSV of "+s.Name)
			}
		})
	}
}

// TestSubscriptionsNotReadyRanCSV: verify expects a Subscription to have
// installed the CSV v1 ran, also when OLM never recorded it on the
// Subscription in v1.
func TestSubscriptionsNotReadyRanCSV(t *testing.T) {
	t.Parallel()
	pg := "percona-postgresql-operator"
	l := &state.Ledger{OLM: []state.OLMRecord{{
		Namespace: "db",
		Subscriptions: []state.SubscriptionRecord{{
			ObjRef: kube.ObjRef{APIVersion: "operators.coreos.com/v1alpha1", Kind: "Subscription", Namespace: "db", Name: pg},
		}},
		CSVs:      []kube.ObjRef{{Namespace: "db", Name: pg + ".v3.1.0"}},
		CSVPhases: map[string]string{pg + ".v3.1.0": csvSucceeded},
	}}}
	sub := func(installed string) *unstructured.Unstructured {
		u := obj("operators.coreos.com/v1alpha1", "Subscription", "db", pg, "sub")
		if installed != "" {
			u.Object["status"] = map[string]any{"installedCSV": installed}
		}
		return u
	}

	f := newFixture(t, l, sub(""))
	pending, err := subscriptionsNotReady(t.Context(), f.sc, l)
	require.NoError(t, err)
	assert.Equal(t, []string{"Subscription db/" + pg + `: installed "", v1 ran ` + pg + ".v3.1.0"}, pending)

	f = newFixture(t, l, sub(pg+".v3.1.0"))
	pending, err = subscriptionsNotReady(t.Context(), f.sc, l)
	require.NoError(t, err)
	assert.Empty(t, pending)
}

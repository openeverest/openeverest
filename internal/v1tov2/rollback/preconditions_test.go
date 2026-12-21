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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	pkgcommon "github.com/openeverest/openeverest/v2/pkg/common"
)

// TestSwitchStarted: a re-run of a done switch moves the start of its
// phase, not the start rollback goes by.
func TestSwitchStarted(t *testing.T) {
	t.Parallel()

	first := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	rerun := metav1.NewTime(first.Add(time.Hour))
	p := &state.Progress{Phases: map[string]*state.PhaseProgress{state.PhaseSwitch: {StartedAt: &rerun}}}
	l := &state.Ledger{SwitchSnapshot: &state.PodSnapshot{At: metav1.NewTime(first)}}
	assert.Equal(t, first, SwitchStarted(p, l))
	assert.Equal(t, rerun.Time, SwitchStarted(p, &state.Ledger{}), "switch stopped before its snapshot")
	assert.True(t, SwitchStarted(&state.Progress{}, nil).IsZero())
}

// TestCheckNoUserV2Objects: any object of v2's API groups that the
// migration didn't create, that no v2 release of the ledger manages and
// that nothing of the migration's owns, refuses rollback before it
// changes anything; so does a v2 CRD whose objects can't be counted.
func TestCheckNoUserV2Objects(t *testing.T) {
	t.Parallel()

	now := time.Now()
	crds := []client.Object{
		crd("core.openeverest.io", "instances", "Instance", now),
		crd("core.openeverest.io", "providers", "Provider", now),
		crd("core.openeverest.io", "clusterinstancepresets", "ClusterInstancePreset", now),
		crd("backup.openeverest.io", "backupstorages", "BackupStorage", now),
		crd("monitoring.openeverest.io", "monitoringdestinations", "MonitoringDestination", now),
		crd("monitoring.openeverest.io", "monitoringbindings", "MonitoringBinding", now),
		crd("backup.openeverest.io", "backupimports", "BackupImport", now),
		crd("backup.openeverest.io", "backups", "Backup", now),
	}
	l := &state.Ledger{V2Releases: []state.ReleaseRecord{{Name: "provider-psmdb", Namespace: sysNS, Chart: "provider-percona-server-mongodb"}}}
	storage := obj("backup.openeverest.io/v1alpha1", "BackupStorage", "db", "s3", "bs-1")
	storage.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
	instance := obj("core.openeverest.io/v1alpha1", "Instance", "db", "adopted", "i-ours")
	instance.SetAnnotations(map[string]string{state.CreatedByAnnotation: "adopt"})
	binding := obj("monitoring.openeverest.io/v1alpha1", "MonitoringBinding", "db", "adopted-pmm", "mb-1")
	binding.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: "adopted", UID: "i-ours"}})
	imp := obj("backup.openeverest.io/v1alpha1", "BackupImport", "db", "v1-adopted-s3", "bi-1")
	imp.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
	imported := obj("backup.openeverest.io/v1alpha1", "Backup", "db", "import-1", "b-1")
	imported.SetLabels(map[string]string{pkgcommon.BackupImportNameLabel: "v1-adopted-s3"})
	provider := obj("core.openeverest.io/v1alpha1", "Provider", "", "percona-server-mongodb", "p-1")
	provider.SetAnnotations(map[string]string{helmReleaseNameAnnotation: "provider-psmdb", helmReleaseNamespaceAnnotation: sysNS})
	ours := []client.Object{storage, instance, binding, provider, imp, imported}
	f := newFixture(t, l, append(slices.Clone(crds), ours...)...)
	require.NoError(t, CheckNoUserV2Objects(t.Context(), f.c, l), "the migration's own objects, and those of its releases")

	userInstance := obj("core.openeverest.io/v1alpha1", "Instance", "db", "new-db", "i-1")
	destination := obj("monitoring.openeverest.io/v1alpha1", "MonitoringDestination", "db", "pmm", "md-1")
	userProvider := obj("core.openeverest.io/v1alpha1", "Provider", "", "cassandra", "p-2")
	userProvider.SetAnnotations(map[string]string{helmReleaseNameAnnotation: "provider-cassandra", helmReleaseNamespaceAnnotation: sysNS})
	preset := obj("core.openeverest.io/v1alpha1", "ClusterInstancePreset", "", "small", "cip-1")
	userImported := obj("backup.openeverest.io/v1alpha1", "Backup", "db", "import-2", "b-2")
	userImported.SetLabels(map[string]string{pkgcommon.BackupImportNameLabel: "mine"})
	userBinding := obj("monitoring.openeverest.io/v1alpha1", "MonitoringBinding", "db", "new-db-pmm", "mb-2")
	userBinding.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: "new-db", UID: "i-1"}})
	objs := append(slices.Clone(crds), ours...)
	f = newFixture(t, l, append(objs, userInstance, destination, userProvider, preset, userBinding, userImported)...)
	err := CheckNoUserV2Objects(t.Context(), f.c, l)
	require.ErrorIs(t, err, report.ErrPrecondition)
	for _, want := range []string{
		"Instance db/new-db (core.openeverest.io)", "MonitoringDestination db/pmm", "Provider cassandra (core.openeverest.io)",
		"ClusterInstancePreset small", "MonitoringBinding db/new-db-pmm", "Backup db/import-2",
	} {
		assert.Contains(t, err.Error(), want)
	}
	for _, notWant := range []string{"s3", "adopted", "percona-server-mongodb", "import-1"} {
		assert.NotContains(t, err.Error(), notWant)
	}
	assert.Empty(t, f.writes.n)

	unserved := crd("core.openeverest.io", "instancepresets", "InstancePreset", now)
	setVersion(t, unserved, "served", false)
	f = newFixture(t, l, unserved)
	err = CheckNoUserV2Objects(t.Context(), f.c, l)
	require.ErrorContains(t, err, "the CRD instancepresets.core.openeverest.io serves no version")
}

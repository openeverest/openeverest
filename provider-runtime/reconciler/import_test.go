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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

const testImportProvider = "test-provider"

// fakeImporter is a stub BackupImporter that returns a canned result so the
// reconciler's dedup/create/status logic can be exercised without touching a
// real BackupStorage.
type fakeImporter struct {
	result controller.BackupImportExecutionStatus
	err    error
}

func (f *fakeImporter) ImportBackups(
	_ context.Context,
	_ *backupv1.BackupImport,
	_ *backupv1.BackupStorage,
) (controller.BackupImportExecutionStatus, error) {
	return f.result, f.err
}

//nolint:ireturn // testing only
func newImportFakeClient(objs ...client.Object) client.Client {
	return fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(objs...).
		WithStatusSubresource(&backupv1.BackupImport{}).
		Build()
}

func providerManagedBackupClass(name string) *backupv1.BackupClass { //nolint:unparam // predates #4158, which only renamed the API types on this line
	return &backupv1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: backupv1.BackupClassSpec{
			ExecutionMode:   backupv1.BackupExecutionModeProviderManaged,
			ProviderManaged: &backupv1.ProviderManagedSpec{ProviderRef: common.ObjectRef{Name: testImportProvider}},
			BackupImport:    backupv1.BackupCapabilitySupported,
		},
	}
}

func backupImport(namespace, name, className, storageName string) *backupv1.BackupImport {
	return &backupv1.BackupImport{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Generation: 1},
		Spec: backupv1.BackupImportSpec{
			ClassRef:   common.ObjectRef{Name: className},
			StorageRef: common.ObjectRef{Name: storageName},
		},
	}
}

func externalBackup(name, storageName, path string) *backupv1.Backup {
	now := metav1.Now()
	return &backupv1.Backup{
		ObjectMeta: metav1.ObjectMeta{Namespace: testImportNamespace, Name: name},
		Spec: backupv1.BackupSpec{
			ClassRef:   common.ObjectRef{Name: "external-class"},
			StorageRef: common.ObjectRef{Name: storageName},
			Origin: backupv1.BackupOrigin{
				Type: backupv1.BackupOriginTypeExternal,
				External: &backupv1.BackupOriginExternal{
					Path:        path,
					StartedAt:   now,
					CompletedAt: now,
				},
			},
		},
	}
}

const testImportNamespace = "default"

func testStorage() *backupv1.BackupStorage {
	return &backupv1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testImportNamespace,
			Name:      "storage-1",
		},
		Status: backupv1.BackupStorageStatus{
			Conditions: []metav1.Condition{{
				Type:   backupv1.BackupStorageConditionAccepted,
				Status: metav1.ConditionTrue,
				Reason: backupv1.ReasonAccepted,
			}},
		},
	}
}

func TestBackupImportReconcile_Discovery(t *testing.T) {
	t.Parallel()

	importName := types.NamespacedName{Namespace: testImportNamespace, Name: "import-1"}

	tests := []struct {
		name             string
		existing         []*backupv1.Backup
		discovered       controller.BackupImportExecutionStatus
		wantCreated      int
		wantDiscovered   int
		wantTotalBackups int
	}{
		{
			name: "already exists",
			existing: []*backupv1.Backup{
				externalBackup("existing", "storage-1", "shared/path"),
			},
			discovered: controller.BackupImportExecutionStatus{
				State: backupv1.BackupImportStateSucceeded,
				Backups: []*backupv1.Backup{
					externalBackup("discovered-dup", "storage-1", "shared/path"),
				},
			},
			wantCreated:      0,
			wantDiscovered:   1,
			wantTotalBackups: 1,
		},
		{
			name: "backups sharing a path",
			discovered: controller.BackupImportExecutionStatus{
				State: backupv1.BackupImportStateSucceeded,
				Backups: []*backupv1.Backup{
					externalBackup("discovered-a", "storage-1", "same/path"),
					externalBackup("discovered-b", "storage-1", "same/path"),
				},
			},
			wantCreated:      1,
			wantDiscovered:   2,
			wantTotalBackups: 1,
		},
		{
			name: "backups different paths",
			discovered: controller.BackupImportExecutionStatus{
				State: backupv1.BackupImportStateSucceeded,
				Backups: []*backupv1.Backup{
					externalBackup("discovered-a", "storage-1", "path/a"),
					externalBackup("discovered-b", "storage-1", "path/b"),
				},
			},
			wantCreated:      2,
			wantDiscovered:   2,
			wantTotalBackups: 2,
		},
		{
			name: "backups different storage",
			discovered: controller.BackupImportExecutionStatus{
				State: backupv1.BackupImportStateSucceeded,
				Backups: []*backupv1.Backup{
					externalBackup("discovered-a", "storage-1", "path/a"),
					externalBackup("discovered-b", "storage-2", "path/a"),
				},
			},
			wantCreated:      2,
			wantDiscovered:   2,
			wantTotalBackups: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			storage := testStorage()
			imp := backupImport(testImportNamespace, importName.Name, "class-1", storage.Name)

			objs := []client.Object{imp, providerManagedBackupClass("class-1"), storage}
			for _, b := range tt.existing {
				objs = append(objs, b)
			}

			c := newImportFakeClient(objs...)
			importer := &fakeImporter{result: tt.discovered}

			r := &backupImportReconciler{
				client:       c,
				importer:     importer,
				providerName: testImportProvider,
			}
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: importName})
			require.NoError(t, err)

			bi := &backupv1.BackupImport{}
			err = c.Get(t.Context(), importName, bi)
			require.NoError(t, err)
			assert.Equal(t, backupv1.BackupImportStateSucceeded, bi.Status.State)
			assert.EqualValues(t, tt.wantDiscovered, bi.Status.DiscoveredCount)
			assert.EqualValues(t, tt.wantCreated, bi.Status.CreatedCount)
			backups := &backupv1.BackupList{}
			err = c.List(t.Context(), backups, client.InNamespace(testImportNamespace))
			require.NoError(t, err)
			assert.Len(t, backups.Items, tt.wantTotalBackups)
		})
	}
}

// flatImporter is a fakeImporter for a provider that lays its backup paths
// out flat.
type flatImporter struct {
	fakeImporter
}

func (*flatImporter) BackupPathStyle() backupv1.BackupPathStyle {
	return backupv1.BackupPathFlat
}

func instanceBackup(storageName, statusPath string) *backupv1.Backup {
	return &backupv1.Backup{
		ObjectMeta: metav1.ObjectMeta{Namespace: testImportNamespace, Name: "db-backup"},
		Spec: backupv1.BackupSpec{
			ClassRef:   common.ObjectRef{Name: "class-1"},
			StorageRef: common.ObjectRef{Name: storageName},
			Origin: backupv1.BackupOrigin{
				Type:        backupv1.BackupOriginTypeInstance,
				InstanceRef: &common.ObjectRef{Name: "db"},
			},
		},
		Status: backupv1.BackupStatus{Path: statusPath},
	}
}

// instance returns the Instance db with UID uid-1, reporting each of
// locations (storage name, location) in status.backup.storages.
func instance(locations ...[2]string) *oecorev1.Instance {
	in := &oecorev1.Instance{
		ObjectMeta: metav1.ObjectMeta{Namespace: testImportNamespace, Name: "db", UID: "uid-1"},
	}
	if len(locations) > 0 {
		in.Status.Backup = &oecorev1.InstanceBackupStatus{}
		for _, l := range locations {
			in.Status.Backup.Storages = append(
				in.Status.Backup.Storages,
				oecorev1.InstanceBackupStorageStatus{Name: l[0], Location: l[1]},
			)
		}
	}
	return in
}

// An import must not re-import, as External Backups, the backups an
// Instance in the namespace takes on the same storage.
func TestBackupImportReconcile_InstanceBackups(t *testing.T) {
	t.Parallel()

	importName := types.NamespacedName{Namespace: testImportNamespace, Name: "import-1"}
	location := backupv1.BackupStorageLocation{
		ObjectStore: &backupv1.ObjectStoreLocation{Bucket: "bucket", Prefix: "prod"},
	}
	instanceDir := func(style backupv1.BackupPathStyle, storage string) string {
		return backupv1.BackupPathFor(style, location, testImportNamespace, "db", "uid-1", storage)
	}
	// v1 wrote its backups outside the v2 layout.
	v1Backup := externalBackup("import-v1", "storage-1", "db/2026-12-01T10:00:00Z")

	tests := []struct {
		name        string
		flat        bool
		noPrefix    bool
		existing    []client.Object
		discovered  []*backupv1.Backup
		wantCreated []string
	}{
		{
			name: "another namespace's Instance on a shared bucket",
			existing: []client.Object{
				&backupv1.BackupStorage{
					ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "storage-b"},
					Spec:       backupv1.BackupStorageSpec{Location: location},
				},
				&oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "orders", UID: "uid-b"},
				},
			},
			discovered: []*backupv1.Backup{
				externalBackup("import-other-ns", "storage-1", "backups/team-b/orders/uid-b/storage-b/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{},
		},
		{
			name: "another namespace's deleted Instance on a shared bucket",
			existing: []client.Object{
				&backupv1.BackupStorage{
					ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "storage-b"},
					Spec:       backupv1.BackupStorageSpec{Location: location},
				},
			},
			discovered: []*backupv1.Backup{
				externalBackup("import-other-ns", "storage-1", "backups/team-b/orders/uid-b/storage-b/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{},
		},
		{
			name: "another namespace's deleted Instance, flat layout",
			flat: true,
			discovered: []*backupv1.Backup{
				externalBackup("import-other-ns", "storage-1", "backups_team-b_orders_uid-b_storage-b/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{},
		},
		{
			name: "another namespace's Instance on a different bucket",
			existing: []client.Object{
				&backupv1.BackupStorage{
					ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "storage-b"},
					Spec: backupv1.BackupStorageSpec{Location: backupv1.BackupStorageLocation{
						ObjectStore: &backupv1.ObjectStoreLocation{Bucket: "other-bucket", Prefix: "prod"},
					}},
				},
				&oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "orders", UID: "uid-b"},
				},
			},
			discovered: []*backupv1.Backup{
				// Namespace-less legacy path: team-b's other-bucket storage must
				// not be treated as shared with the importing storage.
				externalBackup("import-other-ns", "storage-1", "db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-other-ns"},
		},
		{
			name:     "own backup, nested layout",
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1.BackupPathNested, "storage-1"))},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup, flat layout",
			flat:     true,
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1.BackupPathFlat, "storage-1"))},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups_default_db_uid-1_storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "instance backs up to another storage",
			existing: []client.Object{instanceBackup("storage-2", instanceDir(backupv1.BackupPathNested, "storage-1"))},
			discovered: []*backupv1.Backup{
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-own"},
		},
		{
			name:     "own backup without a Backup, by the Instance's reported location",
			existing: []client.Object{instance([2]string{"storage-1", "prod/elsewhere/db"})},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "elsewhere/db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup without a Backup, by the Instance's assigned path",
			existing: []client.Object{instance()},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup without a Backup, flat layout",
			flat:     true,
			existing: []client.Object{instance()},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups_default_db_uid-1_storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "Instance reports a location on another storage",
			existing: []client.Object{instance([2]string{"storage-2", "prod/elsewhere/db"})},
			discovered: []*backupv1.Backup{
				externalBackup("import-other", "storage-1", "elsewhere/db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-other"},
		},
		{
			name:     "directory sharing a name prefix",
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1.BackupPathNested, "s"))},
			discovered: []*backupv1.Backup{
				externalBackup("import-other", "storage-1", "backups/default/db/uid-1/s2/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-other"},
		},
		{
			name:     "own backup, status.path recorded in the nested layout",
			flat:     true,
			existing: []client.Object{instanceBackup("storage-1", "prod/elsewhere/db")},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "elsewhere_db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup without a Backup, location reported in the nested layout",
			flat:     true,
			existing: []client.Object{instance([2]string{"storage-1", "prod/elsewhere/db"})},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "elsewhere_db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "storage without a prefix",
			noPrefix: true,
			existing: []client.Object{instance()},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "live Instance, Backup deleted with deletionPolicy Retain",
			existing: []client.Object{instance([2]string{"storage-1", instanceDir(backupv1.BackupPathNested, "storage-1")})},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-retained", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-19T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "deleted Instance, one Backup left",
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1.BackupPathNested, "storage-1"))},
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-retained", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-19T10:00:00Z"),
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name: "deleted Instance, no Backup left",
			discovered: []*backupv1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1", "import-own"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			storage := testStorage()
			storage.Spec.Location = location
			if tt.noPrefix {
				storage.Spec.Location = backupv1.BackupStorageLocation{
					ObjectStore: &backupv1.ObjectStoreLocation{Bucket: "bucket"},
				}
			}
			imp := backupImport(testImportNamespace, importName.Name, "class-1", storage.Name)
			objs := append([]client.Object{imp, providerManagedBackupClass("class-1"), storage}, tt.existing...)
			c := newImportFakeClient(objs...)

			result := controller.BackupImportExecutionStatus{State: backupv1.BackupImportStateSucceeded}
			for _, b := range tt.discovered {
				result.Backups = append(result.Backups, b.DeepCopy())
			}
			var importer controller.BackupImporter = &fakeImporter{result: result}
			if tt.flat {
				importer = &flatImporter{fakeImporter{result: result}}
			}

			r := &backupImportReconciler{client: c, importer: importer, providerName: testImportProvider}
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: importName})
			require.NoError(t, err)

			bi := &backupv1.BackupImport{}
			require.NoError(t, c.Get(t.Context(), importName, bi))
			assert.Equal(t, backupv1.BackupImportStateSucceeded, bi.Status.State)
			assert.EqualValues(t, len(tt.discovered), bi.Status.DiscoveredCount)
			assert.EqualValues(t, len(tt.wantCreated), bi.Status.CreatedCount)

			list := &backupv1.BackupList{}
			require.NoError(t, c.List(t.Context(), list, client.InNamespace(testImportNamespace)))
			var created []string
			for _, b := range list.Items {
				if b.Spec.Origin.External != nil {
					created = append(created, b.Name)
				}
			}
			assert.ElementsMatch(t, tt.wantCreated, created)
		})
	}
}

// observingImporter records the state the BackupImport has in the API
// server while the import runs.
type observingImporter struct {
	client client.Client
	seen   backupv1.BackupImportStatus
}

func (o *observingImporter) ImportBackups(
	ctx context.Context,
	imp *backupv1.BackupImport,
	_ *backupv1.BackupStorage,
) (controller.BackupImportExecutionStatus, error) {
	live := &backupv1.BackupImport{}
	if err := o.client.Get(ctx, client.ObjectKeyFromObject(imp), live); err != nil {
		return controller.BackupImportExecutionStatus{}, err
	}
	o.seen = live.Status
	return controller.BackupImportExecutionStatus{State: backupv1.BackupImportStateSucceeded}, nil
}

func TestBackupImportReconcile_RunningWhileImporting(t *testing.T) {
	t.Parallel()

	storage := testStorage()
	imp := backupImport(testImportNamespace, "import-1", "class-1", storage.Name)
	imp.Generation = 1
	c := newImportFakeClient(providerManagedBackupClass("class-1"), storage, imp)
	importer := &observingImporter{client: c}
	r := &backupImportReconciler{client: c, importer: importer, providerName: testImportProvider}

	_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(imp)})
	require.NoError(t, err)

	assert.Equal(t, backupv1.BackupImportStateRunning, importer.seen.State)
	assert.Equal(t, "discovering backups in BackupStorage "+storage.Name, importer.seen.Message)
	assert.Equal(t, int64(1), importer.seen.ObservedGeneration)
	got := &backupv1.BackupImport{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(imp), got))
	assert.Equal(t, backupv1.BackupImportStateSucceeded, got.Status.State)
}

func TestBackupImportReconcile_Status(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		withStorage   bool
		initialStatus backupv1.BackupImportStatus
		wantErr       bool
		wantState     backupv1.BackupImportState
	}{
		{
			name:        "succeeded status short-circuits the reconcile",
			withStorage: true,
			initialStatus: backupv1.BackupImportStatus{
				State: backupv1.BackupImportStateSucceeded,
			},
			wantState: backupv1.BackupImportStateSucceeded,
		},
		{
			name:        "failed status short-circuits the reconcile",
			withStorage: true,
			initialStatus: backupv1.BackupImportStatus{
				State: backupv1.BackupImportStateFailed,
			},
			wantState: backupv1.BackupImportStateFailed,
		},
		{
			name:        "missing storage waits in Pending",
			withStorage: false,
			wantState:   backupv1.BackupImportStatePending,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			objs := []client.Object{providerManagedBackupClass("class-1")}

			storageRef := "missing-storage"
			if tt.withStorage {
				storage := testStorage()
				storageRef = storage.Name
				objs = append(objs, storage)
			}

			importName := types.NamespacedName{
				Namespace: testImportNamespace,
				Name:      "import-1",
			}

			imp := backupImport(testImportNamespace, importName.Name, "class-1", storageRef)
			imp.Status = tt.initialStatus
			objs = append(objs, imp)

			c := newImportFakeClient(objs...)
			importer := &fakeImporter{}

			r := &backupImportReconciler{
				client:       c,
				importer:     importer,
				providerName: testImportProvider,
			}
			_, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: importName})
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			got := &backupv1.BackupImport{}
			err = c.Get(t.Context(), importName, got)
			require.NoError(t, err)
			assert.Equal(t, tt.wantState, got.Status.State)
		})
	}
}

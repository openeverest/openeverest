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

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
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
	_ *backupv1alpha1.BackupImport,
	_ *backupv1alpha1.BackupStorage,
) (controller.BackupImportExecutionStatus, error) {
	return f.result, f.err
}

//nolint:ireturn // testing only
func newImportFakeClient(objs ...client.Object) client.Client {
	return fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(objs...).
		WithStatusSubresource(&backupv1alpha1.BackupImport{}).
		Build()
}

func providerManagedBackupClass(name string) *backupv1alpha1.BackupClass {
	return &backupv1alpha1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: backupv1alpha1.BackupClassSpec{
			ExecutionMode:   backupv1alpha1.BackupExecutionModeProviderManaged,
			ProviderManaged: &backupv1alpha1.ProviderManagedSpec{ProviderRef: common.ObjectRef{Name: testImportProvider}},
			SupportsImport:  true,
		},
	}
}

func backupImport(namespace, name, className, storageName string) *backupv1alpha1.BackupImport {
	return &backupv1alpha1.BackupImport{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Generation: 1},
		Spec: backupv1alpha1.BackupImportSpec{
			ClassRef:   common.ObjectRef{Name: className},
			StorageRef: common.ObjectRef{Name: storageName},
		},
	}
}

func externalBackup(name, storageName, path string) *backupv1alpha1.Backup {
	now := metav1.Now()
	return &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Namespace: testImportNamespace, Name: name},
		Spec: backupv1alpha1.BackupSpec{
			ClassRef:   common.ObjectRef{Name: "external-class"},
			StorageRef: common.ObjectRef{Name: storageName},
			Origin: backupv1alpha1.BackupOrigin{
				Type: backupv1alpha1.BackupOriginTypeExternal,
				External: &backupv1alpha1.BackupOriginExternal{
					Path:        path,
					StartedAt:   now,
					CompletedAt: now,
				},
			},
		},
	}
}

const testImportNamespace = "default"

func testStorage() *backupv1alpha1.BackupStorage {
	return &backupv1alpha1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testImportNamespace,
			Name:      "storage-1",
		},
		Status: backupv1alpha1.BackupStorageStatus{
			Conditions: []metav1.Condition{{
				Type:   backupv1alpha1.BackupStorageConditionAccepted,
				Status: metav1.ConditionTrue,
				Reason: backupv1alpha1.ReasonAccepted,
			}},
		},
	}
}

func TestBackupImportReconcile_Discovery(t *testing.T) {
	t.Parallel()

	importName := types.NamespacedName{Namespace: testImportNamespace, Name: "import-1"}

	tests := []struct {
		name             string
		existing         []*backupv1alpha1.Backup
		discovered       controller.BackupImportExecutionStatus
		wantCreated      int
		wantDiscovered   int
		wantTotalBackups int
	}{
		{
			name: "already exists",
			existing: []*backupv1alpha1.Backup{
				externalBackup("existing", "storage-1", "shared/path"),
			},
			discovered: controller.BackupImportExecutionStatus{
				State: backupv1alpha1.BackupImportStateSucceeded,
				Backups: []*backupv1alpha1.Backup{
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
				State: backupv1alpha1.BackupImportStateSucceeded,
				Backups: []*backupv1alpha1.Backup{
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
				State: backupv1alpha1.BackupImportStateSucceeded,
				Backups: []*backupv1alpha1.Backup{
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
				State: backupv1alpha1.BackupImportStateSucceeded,
				Backups: []*backupv1alpha1.Backup{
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

			bi := &backupv1alpha1.BackupImport{}
			err = c.Get(t.Context(), importName, bi)
			require.NoError(t, err)
			assert.Equal(t, backupv1alpha1.BackupImportStateSucceeded, bi.Status.State)
			assert.EqualValues(t, tt.wantDiscovered, bi.Status.DiscoveredCount)
			assert.EqualValues(t, tt.wantCreated, bi.Status.CreatedCount)
			backups := &backupv1alpha1.BackupList{}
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

func (*flatImporter) BackupPathStyle() backupv1alpha1.BackupPathStyle {
	return backupv1alpha1.BackupPathFlat
}

func instanceBackup(storageName, statusPath string) *backupv1alpha1.Backup {
	return &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Namespace: testImportNamespace, Name: "db-backup"},
		Spec: backupv1alpha1.BackupSpec{
			ClassRef:   common.ObjectRef{Name: "class-1"},
			StorageRef: common.ObjectRef{Name: storageName},
			Origin: backupv1alpha1.BackupOrigin{
				Type:        backupv1alpha1.BackupOriginTypeInstance,
				InstanceRef: &common.ObjectRef{Name: "db"},
			},
		},
		Status: backupv1alpha1.BackupStatus{Path: statusPath},
	}
}

// instance returns the Instance db with UID uid-1, reporting each of
// locations (storage name, location) in status.backup.storages.
func instance(locations ...[2]string) *corev1alpha1.Instance {
	in := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Namespace: testImportNamespace, Name: "db", UID: "uid-1"},
	}
	if len(locations) > 0 {
		in.Status.Backup = &corev1alpha1.InstanceBackupStatus{}
		for _, l := range locations {
			in.Status.Backup.Storages = append(
				in.Status.Backup.Storages,
				corev1alpha1.InstanceBackupStorageStatus{Name: l[0], Location: l[1]},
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
	location := backupv1alpha1.BackupStorageLocation{
		ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: "bucket", Prefix: "prod"},
	}
	instanceDir := func(style backupv1alpha1.BackupPathStyle, storage string) string {
		return backupv1alpha1.BackupPathFor(style, location, testImportNamespace, "db", "uid-1", storage)
	}
	// v1 wrote its backups outside the v2 layout.
	v1Backup := externalBackup("import-v1", "storage-1", "db/2026-12-01T10:00:00Z")

	tests := []struct {
		name        string
		flat        bool
		noPrefix    bool
		existing    []client.Object
		discovered  []*backupv1alpha1.Backup
		wantCreated []string
	}{
		{
			name:     "own backup, nested layout",
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1alpha1.BackupPathNested, "storage-1"))},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup, flat layout",
			flat:     true,
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1alpha1.BackupPathFlat, "storage-1"))},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups_default_db_uid-1_storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "instance backs up to another storage",
			existing: []client.Object{instanceBackup("storage-2", instanceDir(backupv1alpha1.BackupPathNested, "storage-1"))},
			discovered: []*backupv1alpha1.Backup{
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-own"},
		},
		{
			name:     "own backup without a Backup, by the Instance's reported location",
			existing: []client.Object{instance([2]string{"storage-1", "prod/elsewhere/db"})},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "elsewhere/db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup without a Backup, by the Instance's assigned path",
			existing: []client.Object{instance()},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup without a Backup, flat layout",
			flat:     true,
			existing: []client.Object{instance()},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups_default_db_uid-1_storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "Instance reports a location on another storage",
			existing: []client.Object{instance([2]string{"storage-2", "prod/elsewhere/db"})},
			discovered: []*backupv1alpha1.Backup{
				externalBackup("import-other", "storage-1", "elsewhere/db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-other"},
		},
		{
			name:     "directory sharing a name prefix",
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1alpha1.BackupPathNested, "s"))},
			discovered: []*backupv1alpha1.Backup{
				externalBackup("import-other", "storage-1", "backups/default/db/uid-1/s2/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-other"},
		},
		{
			name:     "own backup, status.path recorded in the nested layout",
			flat:     true,
			existing: []client.Object{instanceBackup("storage-1", "prod/elsewhere/db")},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "elsewhere_db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "own backup without a Backup, location reported in the nested layout",
			flat:     true,
			existing: []client.Object{instance([2]string{"storage-1", "prod/elsewhere/db"})},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "elsewhere_db/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "storage without a prefix",
			noPrefix: true,
			existing: []client.Object{instance()},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "live Instance, Backup deleted with deletionPolicy Retain",
			existing: []client.Object{instance([2]string{"storage-1", instanceDir(backupv1alpha1.BackupPathNested, "storage-1")})},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-retained", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-19T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "deleted Instance, one Backup left",
			existing: []client.Object{instanceBackup("storage-1", instanceDir(backupv1alpha1.BackupPathNested, "storage-1"))},
			discovered: []*backupv1alpha1.Backup{
				v1Backup,
				externalBackup("import-retained", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-19T10:00:00Z"),
				externalBackup("import-own", "storage-1", "backups/default/db/uid-1/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name: "deleted Instance, no Backup left",
			discovered: []*backupv1alpha1.Backup{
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
				storage.Spec.Location = backupv1alpha1.BackupStorageLocation{
					ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: "bucket"},
				}
			}
			imp := backupImport(testImportNamespace, importName.Name, "class-1", storage.Name)
			objs := append([]client.Object{imp, providerManagedBackupClass("class-1"), storage}, tt.existing...)
			c := newImportFakeClient(objs...)

			result := controller.BackupImportExecutionStatus{State: backupv1alpha1.BackupImportStateSucceeded}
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

			bi := &backupv1alpha1.BackupImport{}
			require.NoError(t, c.Get(t.Context(), importName, bi))
			assert.Equal(t, backupv1alpha1.BackupImportStateSucceeded, bi.Status.State)
			assert.EqualValues(t, len(tt.discovered), bi.Status.DiscoveredCount)
			assert.EqualValues(t, len(tt.wantCreated), bi.Status.CreatedCount)

			list := &backupv1alpha1.BackupList{}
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

// An import must not pick up, as External Backups, the backups an Instance in
// another namespace writes to a BackupStorage that shares its bucket and
// prefix.
func TestBackupImportReconcile_OtherNamespaceInstanceBackups(t *testing.T) {
	t.Parallel()

	importName := types.NamespacedName{Namespace: testImportNamespace, Name: "import-1"}
	location := backupv1alpha1.BackupStorageLocation{
		ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: "bucket", Prefix: "prod"},
	}
	otherStorage := func(prefix string) *backupv1alpha1.BackupStorage {
		return &backupv1alpha1.BackupStorage{
			ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "storage-1"},
			Spec: backupv1alpha1.BackupStorageSpec{
				Location: backupv1alpha1.BackupStorageLocation{
					ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: "bucket", Prefix: prefix},
				},
			},
		}
	}
	otherInstance := func() *corev1alpha1.Instance {
		return &corev1alpha1.Instance{
			ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "db", UID: "uid-2"},
		}
	}

	tests := []struct {
		name        string
		flat        bool
		existing    []client.Object
		discovered  []*backupv1alpha1.Backup
		wantCreated []string
	}{
		{
			name:     "other namespace sharing bucket and prefix",
			existing: []client.Object{otherStorage("prod"), otherInstance()},
			discovered: []*backupv1alpha1.Backup{
				externalBackup("import-v1", "storage-1", "db/2026-12-01T10:00:00Z"),
				externalBackup("import-other", "storage-1", "backups/other/db/uid-2/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "other namespace sharing bucket and prefix, flat layout",
			flat:     true,
			existing: []client.Object{otherStorage("prod"), otherInstance()},
			discovered: []*backupv1alpha1.Backup{
				externalBackup("import-v1", "storage-1", "db/2026-12-01T10:00:00Z"),
				externalBackup("import-other", "storage-1", "backups_other_db_uid-2_storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name: "other namespace Instance deleted, Backup left",
			existing: []client.Object{
				otherStorage("prod"),
				&backupv1alpha1.Backup{
					ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "db-backup"},
					Spec: backupv1alpha1.BackupSpec{
						StorageRef: common.ObjectRef{Name: "storage-1"},
						Origin: backupv1alpha1.BackupOrigin{
							Type:        backupv1alpha1.BackupOriginTypeInstance,
							InstanceRef: &common.ObjectRef{Name: "db"},
						},
					},
					Status: backupv1alpha1.BackupStatus{Path: "prod/backups/other/db/uid-2/storage-1"},
				},
			},
			discovered: []*backupv1alpha1.Backup{
				externalBackup("import-v1", "storage-1", "db/2026-12-01T10:00:00Z"),
				externalBackup("import-other", "storage-1", "backups/other/db/uid-2/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-v1"},
		},
		{
			name:     "other namespace with a different prefix",
			existing: []client.Object{otherStorage("staging"), otherInstance()},
			discovered: []*backupv1alpha1.Backup{
				externalBackup("import-other", "storage-1", "backups/other/db/uid-2/storage-1/2026-12-20T10:00:00Z"),
			},
			wantCreated: []string{"import-other"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			storage := testStorage()
			storage.Spec.Location = location
			imp := backupImport(testImportNamespace, importName.Name, "class-1", storage.Name)
			objs := append([]client.Object{imp, providerManagedBackupClass("class-1"), storage}, tt.existing...)
			c := newImportFakeClient(objs...)

			result := controller.BackupImportExecutionStatus{State: backupv1alpha1.BackupImportStateSucceeded}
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

			bi := &backupv1alpha1.BackupImport{}
			require.NoError(t, c.Get(t.Context(), importName, bi))
			assert.Equal(t, backupv1alpha1.BackupImportStateSucceeded, bi.Status.State)
			assert.EqualValues(t, len(tt.discovered), bi.Status.DiscoveredCount)
			assert.EqualValues(t, len(tt.wantCreated), bi.Status.CreatedCount)

			list := &backupv1alpha1.BackupList{}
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

func TestBackupImportReconcile_Status(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		withStorage   bool
		initialStatus backupv1alpha1.BackupImportStatus
		wantErr       bool
		wantState     backupv1alpha1.BackupImportState
	}{
		{
			name:        "succeeded status short-circuits the reconcile",
			withStorage: true,
			initialStatus: backupv1alpha1.BackupImportStatus{
				State: backupv1alpha1.BackupImportStateSucceeded,
			},
			wantState: backupv1alpha1.BackupImportStateSucceeded,
		},
		{
			name:        "failed status short-circuits the reconcile",
			withStorage: true,
			initialStatus: backupv1alpha1.BackupImportStatus{
				State: backupv1alpha1.BackupImportStateFailed,
			},
			wantState: backupv1alpha1.BackupImportStateFailed,
		},
		{
			name:        "missing storage waits in Pending",
			withStorage: false,
			wantState:   backupv1alpha1.BackupImportStatePending,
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

			got := &backupv1alpha1.BackupImport{}
			err = c.Get(t.Context(), importName, got)
			require.NoError(t, err)
			assert.Equal(t, tt.wantState, got.Status.State)
		})
	}
}

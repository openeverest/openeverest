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

package rbac

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	pkgcommon "github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

func TestRBAC_BackupImport(t *testing.T) {
	t.Parallel()

	mockBackupImports := func() *handlers.MockHandler {
		h := &handlers.MockHandler{}
		h.On("ListBackupImports", mock.Anything, mock.Anything, mock.Anything).Return(
			&backupv1alpha1.BackupImportList{
				Items: []backupv1alpha1.BackupImport{
					newBackupImport("import-1", "storage-1"),
					newBackupImport("import-2", "storage-2"),
				},
			}, nil,
		)
		bi := newBackupImport("import-1", "storage-1")
		h.On("GetBackupImport", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(&bi, nil)
		h.On("CreateBackupImport", mock.Anything, mock.Anything, mock.Anything).Return(
			&backupv1alpha1.BackupImport{ObjectMeta: metav1.ObjectMeta{Name: "import-1", Namespace: "ns1"}},
			nil,
		)
		h.On("DeleteBackupImport", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
		return h
	}

	newHandler := func(policy string) *replayHandler {
		ctx := context.WithValue(context.Background(), pkgcommon.UserCtxKey, rbac.User{Subject: "bob"}) //nolint:staticcheck // test use only
		k8sMock := newConfigMapMock(policy)
		enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
		require.NoError(t, err)
		return replay(t, &rbacHandler{
			next:       mockBackupImports(),
			log:        zap.NewNop().Sugar(),
			authorizer: enf,
			userGetter: testUserGetter,
		})
	}

	ctx := context.WithValue(context.Background(), pkgcommon.UserCtxKey, rbac.User{Subject: "bob"}) //nolint:staticcheck // test use only

	t.Run("ListBackupImports", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			assert  func(list *backupv1alpha1.BackupImportList) bool
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
				assert: func(list *backupv1alpha1.BackupImportList) bool {
					return len(list.Items) == 2
				},
			},
			{
				desc:    "all backup imports and storages in namespace",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/*",
					"p, role:test, backup-storages, read, prod/ns1/*",
					"g, bob, role:test",
				),
				assert: func(list *backupv1alpha1.BackupImportList) bool {
					return len(list.Items) == 2
				},
			},
			{
				desc:    "specific backup import",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/import-1",
					"p, role:test, backup-storages, read, prod/ns1/*",
					"g, bob, role:test",
				),
				assert: func(list *backupv1alpha1.BackupImportList) bool {
					return len(list.Items) == 1 && list.Items[0].Name == "import-1"
				},
			},
			{
				desc:    "all backup imports but specific storage",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/*",
					"p, role:test, backup-storages, read, prod/ns1/storage-2",
					"g, bob, role:test",
				),
				assert: func(list *backupv1alpha1.BackupImportList) bool {
					return len(list.Items) == 1 && list.Items[0].Name == "import-2"
				},
			},
			{
				desc:    "backup imports without storage read",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/*",
					"g, bob, role:test",
				),
				assert: func(list *backupv1alpha1.BackupImportList) bool {
					return len(list.Items) == 0
				},
			},
			{
				desc:    "wrong cluster",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, staging/ns1/*",
					"p, role:test, backup-storages, read, staging/ns1/*",
					"g, bob, role:test",
				),
				assert: func(list *backupv1alpha1.BackupImportList) bool {
					return len(list.Items) == 0
				},
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				assert: func(list *backupv1alpha1.BackupImportList) bool {
					return len(list.Items) == 0
				},
			},
		}

		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				h := newHandler(tc.policy)

				list, err := h.ListBackupImports(ctx, tc.cluster, "ns1")
				require.NoError(t, err)
				assert.Condition(t, func() bool {
					return tc.assert(list)
				})
			})
		}
	})

	t.Run("GetBackupImport", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "exact match",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/import-1",
					"p, role:test, backup-storages, read, prod/ns1/storage-1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "namespace wildcard",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/*",
					"p, role:test, backup-storages, read, prod/ns1/*",
					"g, bob, role:test",
				),
			},
			{
				desc:    "backup import read without storage read",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/import-1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "read on different storage",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/import-1",
					"p, role:test, backup-storages, read, prod/ns1/storage-2",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "storage read without backup import read",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-storages, read, prod/ns1/storage-1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "wrong cluster",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, staging/ns1/import-1",
					"p, role:test, backup-storages, read, staging/ns1/storage-1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				h := newHandler(tc.policy)

				result, err := h.GetBackupImport(ctx, tc.cluster, "ns1", "import-1")
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, "import-1", result.Name)
				}
			})
		}
	})

	t.Run("CreateBackupImport", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "namespace-wide create and storage read",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, create, prod/ns1/*",
					"p, role:test, backup-storages, read, prod/ns1/storage-1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "create on specific name only",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, create, prod/ns1/import-1",
					"p, role:test, backup-storages, read, prod/ns1/storage-1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "create without storage read",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, create, prod/ns1/*",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "create with read on different storage",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, create, prod/ns1/*",
					"p, role:test, backup-storages, read, prod/ns1/storage-2",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "has read but not create",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/*",
					"p, role:test, backup-storages, read, prod/ns1/storage-1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				h := newHandler(tc.policy)

				backupImport := newBackupImport("import-1", "storage-1")
				result, err := h.CreateBackupImport(ctx, tc.cluster, &backupImport)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, "import-1", result.Name)
				}
			})
		}
	})

	t.Run("DeleteBackupImport", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "has delete permission",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, delete, prod/ns1/import-1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "has read but not delete",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, backup-imports, read, prod/ns1/import-1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				h := newHandler(tc.policy)

				err := h.DeleteBackupImport(ctx, tc.cluster, "ns1", "import-1")
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
				}
			})
		}
	})
}

func newBackupImport(name, storage string) backupv1alpha1.BackupImport {
	return backupv1alpha1.BackupImport{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns1"},
		Spec: backupv1alpha1.BackupImportSpec{
			ClassRef:   common.ObjectRef{Name: "s3-standard"},
			StorageRef: common.ObjectRef{Name: storage},
		},
	}
}

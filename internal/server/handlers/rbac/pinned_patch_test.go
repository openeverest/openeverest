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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// PatchInstance and PatchBackupStorage pin their write to the version their
// checks ran against. A patch without a version is documented as
// unconditional, so a conflict on that pin, caused by another writer such as
// a status update, must not reach the caller: the read, the checks and the
// write run again on the new version. A version the caller names is still
// theirs to be rejected on.
//
// These tests don't go through replay: its shadow handler answers every read
// with the first version, while the handler under test sees the object
// change between reads.

// pinnedTo matches a forwarded patch pinned to rv.
func pinnedTo(rv string) any {
	return mock.MatchedBy(func(patch []byte) bool {
		return patchResourceVersion(patch) == rv
	})
}

// conflictOn returns the conflict the API server answers a stale pin with.
func conflictOn(resource string) error {
	return apierrors.NewConflict(schema.GroupResource{Group: "openeverest.io", Resource: resource}, "x", errors.New("the object has been modified"))
}

// newPinTestHandler returns an RBAC handler for bob under policy, in front of next.
func newPinTestHandler(t *testing.T, next *handlers.MockHandler, policy string) *rbacHandler {
	t.Helper()
	enf, err := rbac.NewAuthorizer(testUserContext(rbac.User{Subject: "bob"}), newConfigMapMock(newPolicy(policy)), zap.NewNop().Sugar())
	require.NoError(t, err)
	return &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter}
}

func TestRBAC_PatchInstanceConflictRetry(t *testing.T) {
	t.Parallel()

	const policy = "p, role:test, instances, *, prod/ns1/db1\ng, bob, role:test"
	conflict := conflictOn("instances")

	// instanceAt returns the stored instance at resourceVersion rv, its
	// engine on storage class class, which bob cannot read.
	instanceAt := func(rv, class string) *oecorev1.Instance {
		return &oecorev1.Instance{
			ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1", ResourceVersion: rv},
			Spec: oecorev1.InstanceSpec{
				ProviderRef: apicommon.ObjectRef{Name: "mysql"},
				Version:     "8.0",
				Components: map[string]oecorev1.ComponentSpec{
					"engine": {Type: "mysql", Storage: &oecorev1.Storage{StorageClass: &class}},
				},
			},
		}
	}
	newHandler := func(t *testing.T, next *handlers.MockHandler) *rbacHandler {
		t.Helper()
		return newPinTestHandler(t, next, policy)
	}
	ctx := testUserContext(rbac.User{Subject: "bob"})

	t.Run("without a version a conflict is retried on the new version", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("42", "gp3"), nil).Once()
		next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("43", "gp3"), nil).Once()
		next.On("PatchInstance", mock.Anything, "prod", "ns1", "db1", pinnedTo("42")).Return(nil, conflict).Once()
		next.On("PatchInstance", mock.Anything, "prod", "ns1", "db1", pinnedTo("43")).Return(instanceAt("44", "gp3"), nil).Once()

		got, err := newHandler(t, next).PatchInstance(ctx, "prod", "ns1", "db1", []byte(`{"spec":{"version":"8.4"}}`))
		require.NoError(t, err)
		assert.Equal(t, "44", got.GetResourceVersion())
		next.AssertExpectations(t)
		next.AssertNumberOfCalls(t, "GetInstance", 2)
		next.AssertNumberOfCalls(t, "PatchInstance", 2)
	})

	// The checks of the retry run on the version it re-read: a patch that
	// was allowed against the first version, because the engine already
	// used the class it names, is denied once the class has changed.
	t.Run("the retry is denied when the new version makes the patch need a permission", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("42", "gp3"), nil).Once()
		next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("43", "io2"), nil).Once()
		next.On("PatchInstance", mock.Anything, "prod", "ns1", "db1", pinnedTo("42")).Return(nil, conflict).Once()

		_, err := newHandler(t, next).PatchInstance(ctx, "prod", "ns1", "db1",
			[]byte(`{"spec":{"components":{"engine":{"storage":{"storageClass":"gp3"}}}}}`))
		require.ErrorIs(t, err, ErrInsufficientPermissions)
		next.AssertNumberOfCalls(t, "GetInstance", 2)
		next.AssertNumberOfCalls(t, "PatchInstance", 1)
	})

	t.Run("a stale version the caller names fails with 409 and is not retried", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("42", "gp3"), nil)
		next.On("PatchInstance", mock.Anything, "prod", "ns1", "db1", pinnedTo("7")).Return(nil, conflict)

		_, err := newHandler(t, next).PatchInstance(ctx, "prod", "ns1", "db1",
			[]byte(`{"metadata":{"resourceVersion":"7"},"spec":{"version":"8.4"}}`))
		require.True(t, apierrors.IsConflict(err), "want a conflict, got %v", err)
		next.AssertNumberOfCalls(t, "GetInstance", 1)
		next.AssertNumberOfCalls(t, "PatchInstance", 1)
	})

	t.Run("retries are bounded", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("42", "gp3"), nil)
		next.On("PatchInstance", mock.Anything, "prod", "ns1", "db1", pinnedTo("42")).Return(nil, conflict)

		_, err := newHandler(t, next).PatchInstance(ctx, "prod", "ns1", "db1", []byte(`{"spec":{"version":"8.4"}}`))
		require.True(t, apierrors.IsConflict(err), "want a conflict, got %v", err)
		next.AssertNumberOfCalls(t, "GetInstance", retry.DefaultRetry.Steps)
		next.AssertNumberOfCalls(t, "PatchInstance", retry.DefaultRetry.Steps)
	})

	// Only a conflict is retried.
	t.Run("other write errors are not retried", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("42", "gp3"), nil)
		next.On("PatchInstance", mock.Anything, "prod", "ns1", "db1", pinnedTo("42")).Return(nil, errors.New("boom"))

		_, err := newHandler(t, next).PatchInstance(ctx, "prod", "ns1", "db1", []byte(`{"spec":{"version":"8.4"}}`))
		require.EqualError(t, err, "boom")
		next.AssertNumberOfCalls(t, "PatchInstance", 1)
	})

	// A version set to null or "" names none, so the pin is the stored
	// version rather than an empty one.
	t.Run("an empty or null version names none", func(t *testing.T) {
		t.Parallel()
		for _, patch := range []string{
			`{"metadata":{"resourceVersion":null},"spec":{"version":"8.4"}}`,
			`{"metadata":{"resourceVersion":""},"spec":{"version":"8.4"}}`,
		} {
			next := &handlers.MockHandler{}
			next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(instanceAt("42", "gp3"), nil)
			next.On("PatchInstance", mock.Anything, "prod", "ns1", "db1", pinnedTo("42")).Return(instanceAt("43", "gp3"), nil)

			_, err := newHandler(t, next).PatchInstance(ctx, "prod", "ns1", "db1", []byte(patch))
			require.NoError(t, err, patch)
			next.AssertExpectations(t)
		}
	})
}

func TestRBAC_PatchBackupStorageConflictRetry(t *testing.T) {
	t.Parallel()

	// bob may update the storage but not use its Secrets, so only a patch
	// that leaves spec as stored is allowed.
	const policy = "p, role:test, backup-storages, update, prod/ns1/s3-primary\ng, bob, role:test"
	conflict := conflictOn("backupstorages")

	// storageAt returns the stored storage at resourceVersion rv, sending to
	// endpoint.
	storageAt := func(rv, endpoint string) *backupv1.BackupStorage {
		bs := storedBackupStorage()
		bs.SetResourceVersion(rv)
		bs.Spec.Parameters = endpointParameters(endpoint)
		return bs
	}
	const (
		stored    = "https://s3.example.com"
		elsewhere = "https://elsewhere.example.com"
	)
	newHandler := func(t *testing.T, next *handlers.MockHandler) *rbacHandler {
		t.Helper()
		return newPinTestHandler(t, next, policy)
	}
	ctx := testUserContext(rbac.User{Subject: "bob"})
	const annotate = `{"metadata":{"annotations":{"note":"x"}}}`

	t.Run("without a version a conflict is retried on the new version", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("42", stored), nil).Once()
		next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("43", stored), nil).Once()
		next.On("PatchBackupStorage", mock.Anything, "prod", "ns1", "s3-primary", pinnedTo("42")).Return(nil, conflict).Once()
		next.On("PatchBackupStorage", mock.Anything, "prod", "ns1", "s3-primary", pinnedTo("43")).Return(storageAt("44", stored), nil).Once()

		got, err := newHandler(t, next).PatchBackupStorage(ctx, "prod", "ns1", "s3-primary", []byte(annotate))
		require.NoError(t, err)
		assert.Equal(t, "44", got.GetResourceVersion())
		next.AssertExpectations(t)
		next.AssertNumberOfCalls(t, "GetBackupStorage", 2)
		next.AssertNumberOfCalls(t, "PatchBackupStorage", 2)
	})

	// The check of the retry runs on the version it re-read: a patch that
	// left spec as stored in the first version, and so needed no use,
	// changes the endpoint of the second and needs use on its Secrets.
	t.Run("the retry is denied when the new version makes the patch need a permission", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("42", stored), nil).Once()
		next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("43", elsewhere), nil).Once()
		next.On("PatchBackupStorage", mock.Anything, "prod", "ns1", "s3-primary", pinnedTo("42")).Return(nil, conflict).Once()

		_, err := newHandler(t, next).PatchBackupStorage(ctx, "prod", "ns1", "s3-primary",
			[]byte(`{"spec":{"parameters":{"endpointURL":"`+stored+`"}}}`))
		require.ErrorIs(t, err, ErrInsufficientPermissions)
		next.AssertNumberOfCalls(t, "GetBackupStorage", 2)
		next.AssertNumberOfCalls(t, "PatchBackupStorage", 1)
	})

	t.Run("a stale version the caller names fails with 409 and is not retried", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("42", stored), nil)
		next.On("PatchBackupStorage", mock.Anything, "prod", "ns1", "s3-primary", pinnedTo("7")).Return(nil, conflict)

		_, err := newHandler(t, next).PatchBackupStorage(ctx, "prod", "ns1", "s3-primary",
			[]byte(`{"metadata":{"resourceVersion":"7","annotations":{"note":"x"}}}`))
		require.True(t, apierrors.IsConflict(err), "want a conflict, got %v", err)
		next.AssertNumberOfCalls(t, "GetBackupStorage", 1)
		next.AssertNumberOfCalls(t, "PatchBackupStorage", 1)
	})

	t.Run("retries are bounded", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("42", stored), nil)
		next.On("PatchBackupStorage", mock.Anything, "prod", "ns1", "s3-primary", pinnedTo("42")).Return(nil, conflict)

		_, err := newHandler(t, next).PatchBackupStorage(ctx, "prod", "ns1", "s3-primary", []byte(annotate))
		require.True(t, apierrors.IsConflict(err), "want a conflict, got %v", err)
		next.AssertNumberOfCalls(t, "GetBackupStorage", retry.DefaultRetry.Steps)
		next.AssertNumberOfCalls(t, "PatchBackupStorage", retry.DefaultRetry.Steps)
	})

	t.Run("other write errors are not retried", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("42", stored), nil)
		next.On("PatchBackupStorage", mock.Anything, "prod", "ns1", "s3-primary", pinnedTo("42")).Return(nil, errors.New("boom"))

		_, err := newHandler(t, next).PatchBackupStorage(ctx, "prod", "ns1", "s3-primary", []byte(annotate))
		require.EqualError(t, err, "boom")
		next.AssertNumberOfCalls(t, "PatchBackupStorage", 1)
	})

	t.Run("an empty or null version names none", func(t *testing.T) {
		t.Parallel()
		for _, patch := range []string{
			`{"metadata":{"resourceVersion":null,"annotations":{"note":"x"}}}`,
			`{"metadata":{"resourceVersion":"","annotations":{"note":"x"}}}`,
		} {
			next := &handlers.MockHandler{}
			next.On("GetBackupStorage", mock.Anything, "prod", "ns1", "s3-primary").Return(storageAt("42", stored), nil)
			next.On("PatchBackupStorage", mock.Anything, "prod", "ns1", "s3-primary", pinnedTo("42")).Return(storageAt("43", stored), nil)

			_, err := newHandler(t, next).PatchBackupStorage(ctx, "prod", "ns1", "s3-primary", []byte(patch))
			require.NoError(t, err, patch)
			next.AssertExpectations(t)
		}
	})
}

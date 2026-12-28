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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// newDenialHandler returns the RBAC handler for policy in front of next, and
// a context carrying user.
func newDenialHandler(t *testing.T, policy string, next handlers.Handler, user rbac.User) (*replayHandler, context.Context) {
	t.Helper()
	ctx := testUserContext(user)
	authorizer, err := rbac.NewAuthorizer(ctx, newConfigMapMock(policy), zap.NewNop().Sugar())
	require.NoError(t, err)
	return replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: authorizer, userGetter: testUserGetter}), ctx
}

// denialCauses returns the causes of the denial err.
func denialCauses(t *testing.T, err error) []handlers.Cause {
	t.Helper()
	require.ErrorIs(t, err, ErrInsufficientPermissions)
	_, causes := Denial(err)
	return causes
}

// requirement returns the grant of action on resource for object.
func requirement(resource, action, object string) []handlers.Requirement {
	return []handlers.Requirement{handlers.NewRequirement(resource, action, object)}
}

func backupNotFound(name string) error {
	return k8serrors.NewNotFound(schema.GroupResource{Group: "backup.openeverest.io", Resource: "backups"}, name)
}

// notFoundOrDeniedCause is the one cause of an object not found or denied.
func notFoundOrDeniedCause() []handlers.Cause {
	return []handlers.Cause{{Reason: handlers.ReasonNotFoundOrDenied, Message: "not found, or not permitted"}}
}

// referencingInstance is an instance in prod/ns1 that references one object
// of every kind an instance can reference.
func referencingInstance() *corev1alpha1.Instance {
	return &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"},
		Spec: corev1alpha1.InstanceSpec{
			ProviderRef:   apicommon.ObjectRef{Name: "psmdb"},
			UserSecretRef: &apicommon.SecretRef{Name: "db1-users"},
			Components: map[string]corev1alpha1.ComponentSpec{
				"engine": {Type: "mongod", Storage: &corev1alpha1.Storage{StorageClass: new("gp3")}},
			},
			Backup: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: apicommon.ObjectRef{Name: "pbm"},
				Storages: []corev1alpha1.InstanceBackupStorage{
					{
						StorageRef: apicommon.ObjectRef{Name: "s3-granted"},
						Schedules:  []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 0 * * *"}},
					},
					{StorageRef: apicommon.ObjectRef{Name: "s3-other"}},
				},
			},
			Monitoring: &corev1alpha1.InstanceMonitoringSpec{
				Destinations: []corev1alpha1.InstanceMonitoringDestination{
					{Name: "pmm", DestinationRef: apicommon.MonitoringDestinationRef{Name: "pmm-prod"}},
				},
			},
			DataSource: &backupv1alpha1.DataSource{
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: apicommon.ObjectRef{Name: "nightly"}},
			},
		},
	}
}

// A denied instance create lists every grant it lacks, with the field that
// needs it, in one answer (#3809).
func TestCreateInstance_NamesEveryMissingGrant(t *testing.T) {
	t.Parallel()

	next := &handlers.MockHandler{}
	next.On("GetBackup", mock.Anything, "prod", "ns1", "nightly").Return(nil, backupNotFound("nightly"))
	policy := newPolicy(
		"p, bob, instances, create, prod/ns1/*",
		"p, bob, backup-storages, read, prod/ns1/s3-granted",
	)
	h, ctx := newDenialHandler(t, policy, next, rbac.User{Subject: "bob"})

	_, err := h.CreateInstance(ctx, "prod", referencingInstance())

	want := []handlers.Cause{
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing monitoring-destinations:read:prod/ns1/pmm-prod",
			Field:    "spec.monitoring.destinations[0].destinationRef.name",
			Required: requirement(rbac.ResourceMonitoringDestinations, rbac.ActionRead, "prod/ns1/pmm-prod"),
		},
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing providers:read:prod/psmdb",
			Field:    "spec.providerRef.name",
			Required: requirement(rbac.ResourceProviders, rbac.ActionRead, "prod/psmdb"),
		},
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing storage-classes:read:prod/gp3",
			Field:    "spec.components[engine].storage.storageClass",
			Required: requirement(rbac.ResourceStorageClasses, rbac.ActionRead, "prod/gp3"),
		},
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing secrets:read:prod/ns1/db1-users",
			Field:    "spec.userSecretRef.name",
			Required: requirement(rbac.ResourceSecrets, rbac.ActionRead, "prod/ns1/db1-users"),
		},
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing backup-classes:read:prod/pbm",
			Field:    "spec.backup.classRef.name",
			Required: requirement(rbac.ResourceBackupClasses, rbac.ActionRead, "prod/pbm"),
		},
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing backup-storages:read:prod/ns1/s3-other",
			Field:    "spec.backup.storages[1].storageRef.name",
			Required: requirement(rbac.ResourceBackupStorages, rbac.ActionRead, "prod/ns1/s3-other"),
		},
		{
			Reason:   handlers.ReasonMissingPermission,
			Message:  "missing backups:create:prod/ns1/db1",
			Field:    "spec.backup.storages[0]",
			Required: requirement(rbac.ResourceBackups, rbac.ActionCreate, "prod/ns1/db1"),
		},
		{
			Reason:   handlers.ReasonMissingPermission,
			Message:  "missing restores:create:prod/ns1/db1",
			Field:    "spec.dataSource",
			Required: requirement(rbac.ResourceRestores, rbac.ActionCreate, "prod/ns1/db1"),
		},
		{
			Reason:  handlers.ReasonNotFoundOrDenied,
			Message: "not found, or not permitted",
			Field:   "spec.dataSource.backup.backupRef.name",
		},
	}
	assert.Equal(t, want, denialCauses(t, err))
	next.AssertNotCalled(t, "CreateInstance", mock.Anything, mock.Anything, mock.Anything)
}

// The check of the request's own object fails fast: nothing is fetched and
// nothing it implies is checked.
func TestCreateInstance_PrimaryCheckFailsFast(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc        string
		annotations map[string]string
		want        handlers.Cause
	}{
		{
			desc: "no preset",
			want: handlers.Cause{
				Reason:   handlers.ReasonMissingPermission,
				Message:  "missing instances:create:prod/ns1/db1",
				Required: requirement(rbac.ResourceInstances, rbac.ActionCreate, "prod/ns1/db1"),
			},
		},
		{
			desc:        "a preset",
			annotations: map[string]string{common.InstancePresetAnnotation: "small"},
			want: handlers.Cause{
				Reason:   handlers.ReasonMissingPermission,
				Message:  "missing instances:create-from-preset:prod/ns1/db1",
				Required: requirement(rbac.ResourceInstances, rbac.ActionCreateFromPreset, "prod/ns1/db1"),
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			next := &handlers.MockHandler{}
			h, ctx := newDenialHandler(t, newPolicy("p, bob, instances, read, prod/ns1/*"), next, rbac.User{Subject: "bob"})
			instance := referencingInstance()
			instance.SetAnnotations(tc.annotations)

			_, err := h.CreateInstance(ctx, "prod", instance)

			assert.Equal(t, []handlers.Cause{tc.want}, denialCauses(t, err))
			assert.Empty(t, next.Calls)
		})
	}
}

// An instance created from a preset is told how it differs from the preset
// together with every other grant it lacks, but only by a caller who may
// read the preset.
func TestCreateInstance_FromPresetNamesEveryMissingGrant(t *testing.T) {
	t.Parallel()

	presetField := "metadata.annotations[" + common.InstancePresetAnnotation + "]"
	userSecret := handlers.Cause{
		Reason:   handlers.ReasonReferenceNotPermitted,
		Message:  "missing secrets:read:prod/ns1/db1-users",
		Field:    "spec.userSecretRef.name",
		Required: requirement(rbac.ResourceSecrets, rbac.ActionRead, "prod/ns1/db1-users"),
	}
	testCases := []struct {
		desc   string
		policy string
		want   []handlers.Cause
	}{
		{
			desc: "preset readable",
			policy: newPolicy(
				"p, bob, instances, create-from-preset, prod/ns1/*",
				"p, bob, instance-presets, read, prod/ns1/small",
			),
			want: []handlers.Cause{
				userSecret,
				{Reason: handlers.ReasonPresetMismatch, Message: `differs from InstancePreset "small"`, Field: "spec.userSecretRef"},
			},
		},
		{
			desc:   "preset not readable: no diff",
			policy: newPolicy("p, bob, instances, create-from-preset, prod/ns1/*"),
			want: []handlers.Cause{
				userSecret,
				{
					Reason:   handlers.ReasonReferenceNotPermitted,
					Message:  "missing instance-presets:read:prod/ns1/small",
					Field:    presetField,
					Required: requirement(rbac.ResourceInstancePresets, rbac.ActionRead, "prod/ns1/small"),
				},
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			instance := &corev1alpha1.Instance{
				ObjectMeta: metav1.ObjectMeta{
					Name: "db1", Namespace: "ns1",
					Annotations: map[string]string{common.InstancePresetAnnotation: "small"},
				},
				Spec: corev1alpha1.InstanceSpec{
					ProviderRef:   apicommon.ObjectRef{Name: "psmdb"},
					UserSecretRef: &apicommon.SecretRef{Name: "db1-users"},
				},
			}
			preset := &corev1alpha1.InstancePreset{
				Spec: corev1alpha1.InstancePresetSpec{InstanceSpec: corev1alpha1.InstanceSpec{ProviderRef: apicommon.ObjectRef{Name: "psmdb"}}},
			}
			next := &handlers.MockHandler{}
			next.On("GetInstancePreset", mock.Anything, "prod", "ns1", "small").Return(preset, nil)
			h, ctx := newDenialHandler(t, tc.policy, next, rbac.User{Subject: "bob"})

			_, err := h.CreateInstance(ctx, "prod", instance)

			assert.Equal(t, tc.want, denialCauses(t, err))
			next.AssertNotCalled(t, "CreateInstance", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

// A denied delete of a backup and a delete of a backup that does not exist
// get the same answer, which names neither a grant nor the instance the
// backup belongs to (#3809).
func TestDeleteBackup_RevealsNothingAboutItsOwner(t *testing.T) {
	t.Parallel()

	owned := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "ns1"},
		Spec: backupv1alpha1.BackupSpec{
			Origin: backupv1alpha1.BackupOrigin{Type: backupv1alpha1.BackupOriginTypeInstance, InstanceRef: &apicommon.ObjectRef{Name: "secret-project"}},
		},
	}
	answer := func(t *testing.T, backup *backupv1alpha1.Backup, fetchErr error) error {
		t.Helper()
		next := &handlers.MockHandler{}
		next.On("GetBackup", mock.Anything, "prod", "ns1", "nightly").Return(backup, fetchErr)
		h, ctx := newDenialHandler(t, newPolicy("p, bob, backups, delete, prod/ns1/db1"), next, rbac.User{Subject: "bob"})
		err := h.DeleteBackup(ctx, "prod", "ns1", "nightly", nil)
		next.AssertNotCalled(t, "DeleteBackup", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		return err
	}

	denied := answer(t, owned, nil)
	notFound := answer(t, nil, backupNotFound("nightly"))

	assert.Equal(t, notFoundOrDeniedCause(), denialCauses(t, denied))
	assert.Equal(t, notFound.Error(), denied.Error())
	assert.Equal(t, denialCauses(t, notFound), denialCauses(t, denied))
	assert.NotContains(t, denied.Error(), "secret-project")
}

// Reads that must fetch an object to know which grant it needs answer a
// denial as not found, and never name a grant.
func TestFetchedObjectDenials_AreNotFoundOrDenied(t *testing.T) {
	t.Parallel()

	instanceRef := apicommon.ObjectRef{Name: "secret-project"}
	backup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "ns1"},
		Spec:       backupv1alpha1.BackupSpec{Origin: backupv1alpha1.BackupOrigin{Type: backupv1alpha1.BackupOriginTypeInstance, InstanceRef: &instanceRef}},
	}
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "r1", Namespace: "ns1"},
		Spec:       backupv1alpha1.RestoreSpec{InstanceRef: instanceRef},
	}
	backupImport := &backupv1alpha1.BackupImport{
		ObjectMeta: metav1.ObjectMeta{Name: "import1", Namespace: "ns1"},
		Spec:       backupv1alpha1.BackupImportSpec{StorageRef: apicommon.ObjectRef{Name: "secret-storage"}},
	}
	next := &handlers.MockHandler{}
	next.On("GetBackup", mock.Anything, "prod", "ns1", "nightly").Return(backup, nil)
	next.On("GetRestore", mock.Anything, "prod", "ns1", "r1").Return(restore, nil)
	next.On("GetBackupImport", mock.Anything, "prod", "ns1", "import1").Return(backupImport, nil)
	h, ctx := newDenialHandler(t, newPolicy("p, bob, backup-imports, read, prod/ns1/*"), next, rbac.User{Subject: "bob"})

	testCases := []struct {
		desc string
		call func() error
	}{
		{desc: "get backup", call: func() error { _, err := h.GetBackup(ctx, "prod", "ns1", "nightly"); return err }},
		{desc: "delete backup", call: func() error { return h.DeleteBackup(ctx, "prod", "ns1", "nightly", nil) }},
		{desc: "get restore", call: func() error { _, err := h.GetRestore(ctx, "prod", "ns1", "r1"); return err }},
		{desc: "delete restore", call: func() error { return h.DeleteRestore(ctx, "prod", "ns1", "r1") }},
		{desc: "get backup import's storage", call: func() error { _, err := h.GetBackupImport(ctx, "prod", "ns1", "import1"); return err }},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			err := tc.call()
			assert.Equal(t, notFoundOrDeniedCause(), denialCauses(t, err))
			assert.NotContains(t, err.Error(), "secret-")
		})
	}
}

// A plugin calling with a delegated token is told which grant it did not
// declare, whatever the user holds. Where the handler must fetch first, it
// is told before the fetch, so the answer doesn't depend on the object.
func TestPluginTokenDenied(t *testing.T) {
	t.Parallel()

	plugin := rbac.User{
		Subject:          "bob",
		Kind:             rbac.PrincipalDelegated,
		Actor:            "plugin:main/sql-explorer",
		ActorPermissions: []plugintoken.Permission{{Verb: rbac.ActionRead, Resource: rbac.ResourceInstances}},
	}
	testCases := []struct {
		desc string
		call func(ctx context.Context, h *replayHandler) error
		want handlers.Cause
	}{
		{
			desc: "enforced before fetch",
			call: func(ctx context.Context, h *replayHandler) error {
				return h.DeleteInstance(ctx, "prod", "ns1", "db1", nil)
			},
			want: handlers.Cause{
				Reason:   handlers.ReasonPluginTokenDenied,
				Message:  "plugin:main/sql-explorer does not declare instances:delete for the tokens it calls with",
				Required: requirement(rbac.ResourceInstances, rbac.ActionDelete, "prod/ns1/db1"),
			},
		},
		{
			desc: "fetched before enforcing",
			call: func(ctx context.Context, h *replayHandler) error {
				return h.DeleteBackup(ctx, "prod", "ns1", "nightly", nil)
			},
			want: handlers.Cause{
				Reason:   handlers.ReasonPluginTokenDenied,
				Message:  "plugin:main/sql-explorer does not declare backups:delete for the tokens it calls with",
				Required: []handlers.Requirement{{Resource: rbac.ResourceBackups, Action: rbac.ActionDelete, Cluster: "prod", Namespace: "ns1"}},
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			next := &handlers.MockHandler{}
			h, ctx := newDenialHandler(t, newPolicy("g, bob, role:admin"), next, plugin)

			err := tc.call(ctx, h)

			assert.Equal(t, []handlers.Cause{tc.want}, denialCauses(t, err))
			assert.Empty(t, next.Calls)
		})
	}

	t.Run("the user lacks what the plugin declared", func(t *testing.T) {
		t.Parallel()
		next := &handlers.MockHandler{}
		h, ctx := newDenialHandler(t, newPolicy("p, bob, instances, read, staging/*/*"), next, plugin)

		_, err := h.GetInstance(ctx, "prod", "ns1", "db1")

		want := []handlers.Cause{{
			Reason:   handlers.ReasonMissingPermission,
			Message:  "missing instances:read:prod/ns1/db1",
			Required: requirement(rbac.ResourceInstances, rbac.ActionRead, "prod/ns1/db1"),
		}}
		assert.Equal(t, want, denialCauses(t, err))
	})
}

// A grant on an object the request does not name itself, such as the
// instance a source backup was taken from, is named by its field only.
func TestCreateRestore_DoesNotNameTheBackupsSource(t *testing.T) {
	t.Parallel()

	backup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "ns1"},
		Spec: backupv1alpha1.BackupSpec{
			Origin: backupv1alpha1.BackupOrigin{Type: backupv1alpha1.BackupOriginTypeInstance, InstanceRef: &apicommon.ObjectRef{Name: "source-db"}},
		},
	}
	next := &handlers.MockHandler{}
	next.On("GetBackup", mock.Anything, "prod", "ns1", "nightly").Return(backup, nil)
	policy := newPolicy(
		"p, bob, restores, create, prod/ns1/db1",
		"p, bob, backups, read, prod/ns1/source-db",
	)
	h, ctx := newDenialHandler(t, policy, next, rbac.User{Subject: "bob"})
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "r1", Namespace: "ns1"},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: apicommon.ObjectRef{Name: "db1"},
			DataSource: backupv1alpha1.DataSource{
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: apicommon.ObjectRef{Name: "nightly"}},
				PointInTime: &backupv1alpha1.DataSourcePointInTime{
					Source: backupv1alpha1.StreamSource{StorageRef: apicommon.ObjectRef{Name: "s3"}},
				},
			},
		},
	}

	_, err := h.CreateRestore(ctx, "prod", restore)

	want := []handlers.Cause{
		{
			Reason:  handlers.ReasonReferenceNotPermitted,
			Message: "missing instances:read-connection on an object it refers to",
			Field:   "spec.dataSource.backup.backupRef.name",
		},
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing backup-storages:read:prod/ns1/s3",
			Field:    "spec.dataSource.pointInTime.source.storageRef.name",
			Required: requirement(rbac.ResourceBackupStorages, rbac.ActionRead, "prod/ns1/s3"),
		},
		{
			Reason:   handlers.ReasonMissingPermission,
			Message:  "missing backups:read:prod/ns1/db1",
			Field:    "spec.dataSource.pointInTime",
			Required: requirement(rbac.ResourceBackups, rbac.ActionRead, "prod/ns1/db1"),
		},
	}
	assert.Equal(t, want, denialCauses(t, err))
	assert.NotContains(t, err.Error(), "source-db")
}

// A Secret a patched storage keeps from the stored one is not named: the
// request did not name it.
func TestPatchBackupStorage_NamesOnlySecretsThePatchNames(t *testing.T) {
	t.Parallel()

	h, ctx := newDenialHandler(t, newPolicy("p, bob, backup-storages, update, prod/ns1/*"), mockStoredBackupStorage(), rbac.User{Subject: "bob"})
	patch, err := json.Marshal(map[string]any{
		"spec": map[string]any{"authentication": map[string]any{"credentialsSecretRef": map[string]any{"name": "new-keys"}}},
	})
	require.NoError(t, err)

	_, err = h.PatchBackupStorage(ctx, "prod", "ns1", "s3-primary", patch)

	want := []handlers.Cause{
		{
			Reason:   handlers.ReasonReferenceNotPermitted,
			Message:  "missing secrets:use:prod/ns1/new-keys",
			Field:    "spec.authentication.credentialsSecretRef.name",
			Required: requirement(rbac.ResourceSecrets, rbac.ActionUse, "prod/ns1/new-keys"),
		},
		{
			Reason:  handlers.ReasonReferenceNotPermitted,
			Message: "missing secrets:use on an object it refers to",
			Field:   "spec.tls.ca.secretKeyRef.name",
		},
	}
	assert.Equal(t, want, denialCauses(t, err))
	assert.NotContains(t, err.Error(), "s3-ca")
}

func TestDenials(t *testing.T) {
	t.Parallel()

	first := NewDeniedError(handlers.Cause{Reason: handlers.ReasonMissingPermission, Message: "missing a"})
	second := &PresetMismatchError{PresetKind: "InstancePreset", PresetName: "small", Fields: []string{"spec.version"}}

	testCases := []struct {
		desc string
		errs []error
		want []handlers.Cause
	}{
		{desc: "none"},
		{desc: "one", errs: []error{first}, want: first.Causes()},
		{desc: "several", errs: []error{first, second}, want: append(first.Causes(), second.Causes()...)},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			var d denials
			for _, err := range tc.errs {
				require.NoError(t, d.add(err))
			}
			err := d.err()
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			assert.Equal(t, tc.want, denialCauses(t, err))
			for _, collected := range tc.errs {
				assert.ErrorIs(t, err, collected)
			}
		})
	}

	t.Run("an error that is not a denial is returned", func(t *testing.T) {
		t.Parallel()
		var d denials
		failure := context.DeadlineExceeded
		require.ErrorIs(t, d.add(failure), failure)
		require.NoError(t, d.err())
	})
}

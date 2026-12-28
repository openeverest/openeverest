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

package crds_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
)

const addedOrRemoved = "storageRef, volumeSnapshot, scheduleName and parameters cannot be added or removed after creation"

// operationCase changes a stored operation and says what the API server
// must answer.
type operationCase struct {
	name string
	// spec, when set, replaces the spec the operation is created with.
	spec   func(spec map[string]any)
	change func(spec map[string]any)
	denied string
}

// TestBackupSpecIsImmutable checks that a Backup's spec cannot change once
// it is created, except its deletionPolicy, which DeleteBackup sets just
// before deleting it.
func TestBackupSpecIsImmutable(t *testing.T) {
	t.Parallel()

	withScheduleName := set("daily", "scheduleName")
	withParameters := set(map[string]any{"compression": "zstd"}, "parameters")
	tests := []operationCase{
		{name: "changing classRef", change: set("other", "classRef", "name"), denied: "spec.classRef: Invalid value: classRef is immutable"},
		{name: "changing storageRef", change: set("other", "storageRef", "name"), denied: "storageRef is immutable"},
		{name: "changing origin.instanceRef", change: set("other", "origin", "instanceRef", "name"), denied: "origin is immutable"},
		{name: "changing scheduleName", spec: withScheduleName, change: set("weekly", "scheduleName"), denied: "scheduleName is immutable"},
		{name: "adding scheduleName", change: withScheduleName, denied: addedOrRemoved},
		{name: "removing scheduleName", spec: withScheduleName, change: unset("scheduleName"), denied: addedOrRemoved},
		{name: "changing parameters", spec: withParameters, change: set("gzip", "parameters", "compression"), denied: "parameters is immutable"},
		{name: "adding parameters", change: withParameters, denied: addedOrRemoved},
		{name: "removing parameters", spec: withParameters, change: unset("parameters"), denied: addedOrRemoved},
		{
			name:   "moving from a storage to a volume snapshot",
			change: chain(unset("storageRef"), set(map[string]any{}, "volumeSnapshot")),
			denied: addedOrRemoved,
		},

		{name: "changing deletionPolicy", change: set("Retain", "deletionPolicy")},
		{name: "writing the spec back unchanged", change: func(map[string]any) {}},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := backupObject(namespace)
			if tt.spec != nil {
				tt.spec(specOf(t, obj))
			}
			require.NoError(t, c.Create(t.Context(), obj))
			tt.change(specOf(t, obj))

			assertDenied(t, c.Update(t.Context(), obj), tt.denied)
		})
	}
}

// TestBackupDeletionPolicyMergePatch sends the patch DeleteBackup's typed
// client amounts to, and one that also changes a frozen field.
func TestBackupDeletionPolicyMergePatch(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	for name, tt := range map[string]struct {
		patch  string
		denied string
	}{
		"deletionPolicy alone":       {patch: `{"spec":{"deletionPolicy":"Retain"}}`},
		"deletionPolicy and storage": {patch: `{"spec":{"deletionPolicy":"Retain","storageRef":{"name":"other"}}}`, denied: "storageRef is immutable"},
		"labels":                     {patch: `{"metadata":{"labels":{"team":"a"}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			obj := backupObject(namespace)
			require.NoError(t, c.Create(t.Context(), obj))

			assertDenied(t, c.Patch(t.Context(), obj, client.RawPatch(types.MergePatchType, []byte(tt.patch))), tt.denied)
		})
	}
}

// TestBackupSizeIsAQuantity checks that status.size takes a quantity of
// bytes and nothing else.
func TestBackupSizeIsAQuantity(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	for name, tt := range map[string]struct {
		size   any
		denied string
	}{
		"a binary quantity":  {size: "1536Mi"},
		"a decimal quantity": {size: "2G"},
		"bytes":              {size: 1048576},
		"free text":          {size: "1.5 GB", denied: `status.size: Invalid value: "1.5 GB": size in body should match`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			obj := backupObject(namespace)
			require.NoError(t, c.Create(t.Context(), obj))

			patch, err := json.Marshal(map[string]any{"status": map[string]any{"size": tt.size}})
			require.NoError(t, err)
			assertDenied(t, c.Status().Patch(t.Context(), obj, client.RawPatch(types.MergePatchType, patch)), tt.denied)
		})
	}
}

// TestBackupImportCountsAreNotNegative checks the import's counters.
func TestBackupImportCountsAreNotNegative(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	for name, tt := range map[string]struct {
		status map[string]any
		denied string
	}{
		"zero":             {status: map[string]any{"discoveredCount": 0, "createdCount": 0}},
		"counts":           {status: map[string]any{"discoveredCount": 12, "createdCount": 3}},
		"negative found":   {status: map[string]any{"discoveredCount": -1}, denied: "status.discoveredCount: Invalid value: -1"},
		"negative created": {status: map[string]any{"createdCount": -1}, denied: "status.createdCount: Invalid value: -1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
				"classRef":   map[string]any{"name": "percona-server-mongodb"},
				"storageRef": map[string]any{"name": "s3"},
			}}}
			obj.SetGroupVersionKind(backupv1alpha1.GroupVersion.WithKind("BackupImport"))
			obj.SetNamespace(namespace)
			obj.SetGenerateName("import-")
			require.NoError(t, c.Create(t.Context(), obj))

			patch, err := json.Marshal(map[string]any{"status": tt.status})
			require.NoError(t, err)
			assertDenied(t, c.Status().Patch(t.Context(), obj, client.RawPatch(types.MergePatchType, patch)), tt.denied)
		})
	}
}

// TestRestoreSpecIsImmutable checks that a Restore's spec cannot change once
// it is created. provider-runtime writes the spec of the Restore that seeds
// an Instance back unchanged on every reconcile, which must stay accepted.
func TestRestoreSpecIsImmutable(t *testing.T) {
	t.Parallel()

	const denied = "spec: Invalid value: spec is immutable"
	tests := []operationCase{
		{name: "changing instanceRef", change: set("other", "instanceRef", "name"), denied: denied},
		{name: "changing the backup", change: set("other", "dataSource", "backup", "backupRef", "name"), denied: denied},
		{
			name: "moving to a point in time",
			change: set(map[string]any{
				"type": "PointInTime",
				"pointInTime": map[string]any{
					"source":         map[string]any{"storageRef": map[string]any{"name": "s3"}},
					"recoveryTarget": "Latest",
				},
			}, "dataSource"),
			denied: denied,
		},
		{name: "adding parameters", change: set(map[string]any{"x": "y"}, "parameters"), denied: denied},

		{name: "writing the spec back unchanged", change: func(map[string]any) {}},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := restoreObject(namespace)
			require.NoError(t, c.Create(t.Context(), obj))
			tt.change(specOf(t, obj))

			assertDenied(t, c.Update(t.Context(), obj), tt.denied)
		})
	}

	t.Run("labels", func(t *testing.T) {
		t.Parallel()

		obj := restoreObject(namespace)
		require.NoError(t, c.Create(t.Context(), obj))
		obj.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "openeverest"})
		require.NoError(t, c.Update(t.Context(), obj))
	})
}

func backupObject(namespace string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"origin":     map[string]any{"type": "Instance", "instanceRef": map[string]any{"name": "db"}},
		"classRef":   map[string]any{"name": "percona-server-mongodb"},
		"storageRef": map[string]any{"name": "s3"},
	}}}
	obj.SetGroupVersionKind(backupv1alpha1.GroupVersion.WithKind("Backup"))
	obj.SetNamespace(namespace)
	obj.SetGenerateName("backup-")
	return obj
}

func restoreObject(namespace string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"instanceRef": map[string]any{"name": "db"},
		"dataSource": map[string]any{
			"type":   "Backup",
			"backup": map[string]any{"backupRef": map[string]any{"name": "nightly"}},
		},
	}}}
	obj.SetGroupVersionKind(backupv1alpha1.GroupVersion.WithKind("Restore"))
	obj.SetNamespace(namespace)
	obj.SetGenerateName("restore-")
	return obj
}

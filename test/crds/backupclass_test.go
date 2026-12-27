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
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
)

func backupClassSpec() map[string]any {
	return map[string]any{
		"executionMode":        "ProviderManaged",
		"providerManaged":      map[string]any{"providerRef": map[string]any{"name": "percona-server-mongodb"}},
		"backupStorageClasses": []any{map[string]any{"name": "s3", "authModes": []any{"AccessKey"}}},
	}
}

// TestBackupClassCapabilities checks the backupImport and pitr capability
// levels and the storage classes they need.
func TestBackupClassCapabilities(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		change func(map[string]any)
		denied string
	}{
		{name: "neither", change: func(map[string]any) {}},
		{name: "both supported", change: chain(set("Supported", "backupImport"), set("Supported", "providerManaged", "pitr"))},
		{name: "both none", change: chain(set("None", "backupImport"), set("None", "providerManaged", "pitr"))},
		{name: "an unknown import level", change: set("Partial", "backupImport"), denied: `spec.backupImport: Unsupported value: "Partial"`},
		{name: "an unknown pitr level", change: set(true, "providerManaged", "pitr"), denied: "spec.providerManaged.pitr: Invalid value"},
		{
			name:   "import without storage classes",
			change: chain(set("Supported", "backupImport"), unset("backupStorageClasses"), set(map[string]any{}, "volumeSnapshot")),
			denied: "spec.backupImport requires spec.backupStorageClasses",
		},
		{
			name:   "pitr without storage classes",
			change: chain(set("Supported", "providerManaged", "pitr"), unset("backupStorageClasses"), set(map[string]any{}, "volumeSnapshot")),
			denied: "spec.providerManaged.pitr requires spec.backupStorageClasses",
		},
		{
			name:   "no import without storage classes",
			change: chain(set("None", "backupImport"), set("None", "providerManaged", "pitr"), unset("backupStorageClasses"), set(map[string]any{}, "volumeSnapshot")),
		},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec := backupClassSpec()
			tt.change(spec)
			obj := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
			obj.SetGroupVersionKind(backupv1alpha1.GroupVersion.WithKind("BackupClass"))
			obj.SetGenerateName("backupclass-")
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

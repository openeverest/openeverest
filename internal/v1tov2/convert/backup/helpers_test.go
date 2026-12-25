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

package backup

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
)

// readYAML decodes the YAML file name of dir into out.
func readYAML(t *testing.T, dir, name string, out any) {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS(dir), name)
	require.NoError(t, err)
	require.NoError(t, yaml.UnmarshalStrict(b, out))
}

// storageFixture reads a v1 BackupStorage of testdata.
func storageFixture(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	readYAML(t, "testdata", name, &u.Object)
	return u
}

// clusterFixture reads a v1 DatabaseCluster of the v1 1.17.1 installation
// in internal/v1tov2/testdata.
func clusterFixture(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	readYAML(t, filepath.Join("..", "..", "testdata"), name, &u.Object)
	return u
}

// classFixture reads a BackupClass of testdata.
func classFixture(t *testing.T, name string) *backupv1alpha1.BackupClass {
	t.Helper()
	class := &backupv1alpha1.BackupClass{}
	readYAML(t, "testdata", name, class)
	return class
}

// set sets the field at path of u.
func set(t *testing.T, u *unstructured.Unstructured, value any, path ...string) {
	t.Helper()
	require.NoError(t, unstructured.SetNestedField(u.Object, value, path...))
}

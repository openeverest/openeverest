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

package monitoring

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// v1Testdata is the v1 1.17.1 installation the tests read.
//
//nolint:gochecknoglobals // a constant path
var v1Testdata = filepath.Join("..", "..", "testdata")

// readYAML decodes the YAML file name of dir into out.
func readYAML(t *testing.T, dir, name string, out any) {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS(dir), name)
	require.NoError(t, err)
	require.NoError(t, yaml.UnmarshalStrict(b, out))
}

// configFixture reads the v1 MonitoringConfig everest/mig-pmm, renamed name
// unless name is empty.
func configFixture(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	readYAML(t, v1Testdata, "monitoringconfig-pmm3.yaml", &u.Object)
	if name != "" {
		u.SetName(name)
	}
	return u
}

// dbFixture reads the v1 DatabaseCluster of engine (pxc, psmdb or pg),
// renamed name unless name is empty, and returns it as the inventory has
// it, monitored by config unless config is empty.
func dbFixture(t *testing.T, engine, name, config string) *inventory.Database {
	t.Helper()
	u := &unstructured.Unstructured{}
	readYAML(t, v1Testdata, "dc-"+engine+".yaml", &u.Object)
	if name != "" {
		u.SetName(name)
	}
	if config != "" {
		set(t, u, config, "spec", "monitoring", "monitoringConfigName")
	}
	return &inventory.Database{
		Namespace:            u.GetNamespace(),
		Name:                 u.GetName(),
		Engine:               inventory.Engine(engine),
		MonitoringConfigName: config,
		Object:               u,
	}
}

// classFixture reads the pmm MonitoringClass of testdata.
func classFixture(t *testing.T) *monitoringv1alpha1.MonitoringClass {
	t.Helper()
	class := &monitoringv1alpha1.MonitoringClass{}
	readYAML(t, "testdata", "monitoringclass-pmm.yaml", class)
	return class
}

// set sets the field at path of u.
func set(t *testing.T, u *unstructured.Unstructured, value any, path ...string) {
	t.Helper()
	require.NoError(t, unstructured.SetNestedField(u.Object, value, path...))
}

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

package plan

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// testNow is the time of the tests' plans.
var testNow = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // a constant time

// v1tov2Dir returns the directory internal/v1tov2.
func v1tov2Dir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Dir(filepath.Dir(file))
}

func readFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(v1tov2Dir(t), rel)) //nolint:gosec // a fixture
	require.NoError(t, err)
	return b
}

// fakeCharts serves in-memory charts, by reference and version.
type fakeCharts map[string]*chart.Chart

func (f fakeCharts) Chart(_ context.Context, ref, version, _ string) (*chart.Chart, error) {
	ch, ok := f[ref+":"+version]
	if !ok {
		return nil, fmt.Errorf("no chart %s %s", ref, version)
	}
	return ch, nil
}

// testChart returns a chart name at version whose templates are files, the
// paths of fixtures under internal/v1tov2.
func testChart(t *testing.T, name, version string, files ...string) *chart.Chart {
	t.Helper()
	ch := &chart.Chart{Metadata: &chart.Metadata{APIVersion: chart.APIVersionV2, Name: name, Version: version}}
	for _, f := range files {
		ch.Templates = append(ch.Templates, &chart.File{Name: "templates/" + path.Base(f), Data: readFile(t, f)})
	}
	return ch
}

// release is a chosen release of a chart of the fixtures.
type release struct {
	ext   providers.Extension
	chart *chart.Chart
}

const registry = "oci://ghcr.io/openeverest/charts/"

// testSelection returns a selection that chose releases, and the source
// of their charts.
func testSelection(releases ...release) (*providers.Result, fakeCharts) {
	res := &providers.Result{}
	charts := fakeCharts{}
	for _, r := range releases {
		ref := registry + r.chart.Name()
		res.Selections = append(res.Selections, providers.Selection{
			Extension: r.ext, Name: r.chart.Name(),
			Chosen: &providers.Release{
				Version: r.chart.Metadata.Version, Chart: ref, Digest: "sha256:" + r.chart.Name(), ContractVersion: "2.0.0-alpha.2",
			},
		})
		charts[ref+":"+r.chart.Metadata.Version] = r.chart
	}
	return res, charts
}

// percona returns the releases of the three Percona providers, and of
// monitoring-pmm with pmm.
func percona(t *testing.T, pmm bool) []release {
	t.Helper()
	out := []release{
		{providers.PXC, testChart(t, "provider-percona-xtradb-cluster", "0.6.0",
			"convert/instance/testdata/provider-pxc.yaml", "convert/backup/testdata/backupclass-pxc.yaml",
		)},
		{providers.PSMDB, testChart(t, "provider-percona-server-mongodb", "0.7.0",
			"convert/instance/testdata/provider-psmdb.yaml", "convert/backup/testdata/backupclass-psmdb.yaml",
		)},
		{providers.PostgreSQL, testChart(t, "provider-percona-postgresql", "0.8.0",
			"convert/instance/testdata/provider-pg.yaml", "convert/backup/testdata/backupclass-pg.yaml",
		)},
	}
	if pmm {
		out = append(out, release{providers.PMM, testChart(t, "monitoring-pmm", "0.1.2",
			"convert/monitoring/testdata/monitoringclass-pmm.yaml",
		)})
	}
	return out
}

// coreChartDir writes a chart openeverest at version to a directory, and
// returns it.
func coreChartDir(t *testing.T, version string) string {
	t.Helper()
	return coreChartDirApp(t, version, version)
}

// coreChartDirApp returns a core chart of version with appVersion
// appVersion, none when "".
func coreChartDirApp(t *testing.T, version, appVersion string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "openeverest")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "templates"), 0o750))
	meta := fmt.Sprintf("apiVersion: v2\nname: %s\nversion: %s\n", helmx.CoreChart, version)
	if appVersion != "" {
		meta += fmt.Sprintf("appVersion: %q\n", appVersion)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte(meta), 0o600))
	return dir
}

// installation returns the installation of the fixtures, with the PSMDB
// database at the 600m of CPU that provider-percona-server-mongodb 0.7.0
// admits at least, where the fixtures have 500m.
func installation(t *testing.T) []client.Object {
	t.Helper()
	objs := append(v1test.Installation(t), v1test.UsersSecrets()...)
	for _, o := range objs {
		u, ok := o.(*unstructured.Unstructured)
		if !ok || u.GetName() != "mig-psmdb" {
			continue
		}
		switch u.GetKind() {
		case "DatabaseCluster":
			require.NoError(t, unstructured.SetNestedField(u.Object, "600m", "spec", "engine", "resources", "cpu"))
		case "PerconaServerMongoDB":
			rs, _, err := unstructured.NestedSlice(u.Object, "spec", "replsets")
			require.NoError(t, err)
			for i := range rs {
				r, ok := rs[i].(map[string]any)
				require.True(t, ok)
				require.NoError(t, unstructured.SetNestedField(r, "600m", "resources", "limits", "cpu"))
			}
			require.NoError(t, unstructured.SetNestedSlice(u.Object, rs, "spec", "replsets"))
		}
	}
	return objs
}

// testInput returns the input of a plan of the cluster of c.
func testInput(t *testing.T, c client.Reader, pmm bool) Input {
	t.Helper()
	ctx := t.Context()
	inv, err := inventory.Discover(ctx, c, v1test.SystemNamespace, v1test.ReleaseName)
	require.NoError(t, err)
	rels, err := helmx.DiscoverV1Releases(ctx, c, v1test.SystemNamespace, v1test.ReleaseName, inv.DBNamespaces)
	require.NoError(t, err)
	sel, charts := testSelection(percona(t, pmm)...)
	return Input{
		Cluster: report.Cluster{UID: v1test.ClusterUID, Namespace: v1test.SystemNamespace, Release: v1test.ReleaseName},
		Tool:    version.Info{Version: "2.0.0-alpha.2"}, Now: testNow, Workdir: t.TempDir(),
		SystemNamespace: v1test.SystemNamespace, Inventory: inv, Releases: rels, Selection: sel, Charts: charts,
		Core: CoreChart{Path: coreChartDir(t, "2.0.0-alpha.2")},
	}
}

// instanceOf returns the Instance of the database d in p.
func instanceOf(t *testing.T, p *planfile.Plan, d planfile.DatabasePlan) *oecorev1.Instance {
	t.Helper()
	for _, u := range p.Instances {
		if u.GetNamespace() == d.Namespace && u.GetName() == d.Name {
			var inst oecorev1.Instance
			require.NoError(t, k8sruntime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &inst))
			return &inst
		}
	}
	require.Failf(t, "no Instance", "the plan has no Instance for %s", d.Key())
	return nil
}

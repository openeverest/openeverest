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

package instance

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// fixture is a conversion's input files: a DatabaseCluster and its custom
// resource, exported from v1 (../../testdata) or hand-written (testdata), the
// Provider fixture of the engine, and the policies the cluster uses.
type fixture struct {
	dc, cr   string
	provider string
	lbc, psp string
}

//nolint:gochecknoglobals // shared test fixtures
var (
	exportedPXC   = fixture{dc: "../../testdata/dc-pxc.yaml", cr: "../../testdata/cr-pxc.yaml", provider: "pxc"}
	exportedPSMDB = fixture{dc: "../../testdata/dc-psmdb.yaml", cr: "../../testdata/cr-psmdb.yaml", provider: "psmdb"}
	exportedPG    = fixture{dc: "../../testdata/dc-pg.yaml", cr: "../../testdata/cr-pg.yaml", provider: "pg"}
	proxySQLPXC   = fixture{
		dc: "testdata/dc-pxc-proxysql.yaml", cr: "testdata/cr-pxc-proxysql.yaml", provider: "pxc",
		lbc: "testdata/lbc-internal-lb.yaml", psp: "testdata/psp-zones-pxc.yaml",
	}
	shardedPSMDB = fixture{
		dc: "testdata/dc-psmdb-sharded.yaml", cr: "testdata/cr-psmdb-sharded.yaml", provider: "psmdb",
		lbc: "testdata/lbc-internal-lb.yaml", psp: "testdata/psp-zones-psmdb.yaml",
	}
	tunedPG = fixture{
		dc: "testdata/dc-pg-tuned.yaml", cr: "testdata/cr-pg-tuned.yaml", provider: "pg",
		lbc: "testdata/lbc-internal-lb.yaml", psp: "testdata/psp-dedicated-pg.yaml",
	}
)

// input reads the fixture into an Input. The exported PostgreSQL cluster runs
// a build the provider's catalog doesn't have yet
// (provider-percona-postgresql#135), so it is added.
func (f fixture) input(t *testing.T) Input {
	t.Helper()
	dc, cr := load(t, f.dc), load(t, f.cr)
	in := Input{Database: database(dc, cr), Provider: loadProvider(t, f.provider)}
	if f.lbc != "" {
		in.LoadBalancerConfig = load(t, f.lbc)
	}
	if f.psp != "" {
		in.PodSchedulingPolicy = load(t, f.psp)
	}
	if f == exportedPG {
		withEngineBuild(in.Provider, "17.11.1-3", "percona/percona-distribution-postgresql:17.11.1-3")
	}
	return in
}

func load(t *testing.T, path string) *unstructured.Unstructured {
	t.Helper()
	b, err := os.ReadFile(filepath.FromSlash(path))
	require.NoError(t, err)
	u := &unstructured.Unstructured{}
	require.NoError(t, yaml.Unmarshal(b, &u.Object))
	return u
}

func loadProvider(t *testing.T, engine string) *corev1alpha1.Provider {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "provider-"+engine+".yaml")) //nolint:gosec // the test's own fixtures
	require.NoError(t, err)
	p := &corev1alpha1.Provider{}
	require.NoError(t, yaml.Unmarshal(b, p))
	return p
}

// database is what the inventory reads from a DatabaseCluster and its custom
// resource, as far as the conversion uses it.
func database(dc, cr *unstructured.Unstructured) *inventory.Database {
	field := func(path ...string) string {
		v, _, _ := unstructured.NestedString(dc.Object, path...)
		return v
	}
	return &inventory.Database{
		Namespace:       dc.GetNamespace(),
		Name:            dc.GetName(),
		Engine:          inventory.Engine(field("spec", "engine", "type")),
		EngineVersion:   field("spec", "engine", "version"),
		UserSecretsName: field("spec", "engine", "userSecretsName"),
		Proxy: inventory.Proxy{
			Type:                   field("spec", "proxy", "type"),
			ExposeType:             field("spec", "proxy", "expose", "type"),
			LoadBalancerConfigName: field("spec", "proxy", "expose", "loadBalancerConfigName"),
		},
		PodSchedulingPolicyName: field("spec", "podSchedulingPolicyName"),
		Percona:                 &inventory.PerconaCluster{Kind: cr.GetKind(), Object: cr},
		Object:                  dc,
	}
}

// withEngineBuild adds an engine build to the provider's catalog, in a bundle
// of its own with the default bundle's other components.
func withEngineBuild(p *corev1alpha1.Provider, build, image string) {
	engineType := p.Spec.Components[componentEngine].Type
	ct := p.Spec.ComponentTypes[engineType]
	ct.Versions = append(ct.Versions, corev1alpha1.ComponentVersion{Version: build, Image: image})
	p.Spec.ComponentTypes[engineType] = ct

	bundle := corev1alpha1.VersionBundle{Name: build, Components: make(map[string]string)}
	for _, b := range p.Spec.Versions {
		if b.Name == p.Spec.DefaultVersion {
			maps.Copy(bundle.Components, b.Components)
		}
	}
	bundle.Components[componentEngine] = build
	p.Spec.Versions = append(p.Spec.Versions, bundle)
}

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

package assess

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// The Plugin Hub index and provider charts the providers package tests
// with: the index of 2026-12-19, in which provider-percona-xtradb-cluster 0.6.0,
// provider-percona-server-mongodb 0.7.0 and provider-percona-postgresql 0.8.0 are stamped for
// OpenEverest 2.0.0-alpha.2, and nothing else is.
const (
	indexFixture  = "../providers/testdata/index.json"
	chartsFixture = "../providers/testdata/charts"
)

// selection says how to choose the provider releases in a test.
type selection struct {
	// sameMinor chooses with the default floors, so that no PostgreSQL
	// release qualifies until one fixes provider-percona-postgresql#152,
	// and accepts only an operator on the minor v1 runs, for every engine,
	// so that no PSMDB release qualifies, as its operator is a minor ahead
	// of v1's. Otherwise the skew is the tool's default, by which the PSMDB
	// provider may be one operator minor ahead, and the PostgreSQL floor is
	// 0.8.0, as it will be at the release that fixes #152.
	sameMinor bool
	// floors replaces the default floors of the extensions it has.
	floors map[providers.Extension]providers.Floor
	pins   map[providers.Extension]string
	// stamp stamps every release of these entries for 2.0.0-alpha.2.
	stamp []string
}

// choose chooses the provider releases for inv, for OpenEverest
// 2.0.0-alpha.2.
func choose(t *testing.T, inv *inventory.Inventory, s selection) *providers.Result {
	t.Helper()
	idx, err := providers.LoadIndex(t.Context(), indexFixture, nil)
	require.NoError(t, err)
	for i := range idx.Extensions {
		e := &idx.Extensions[i]
		if e.Artifacts.Chart == nil || !slices.Contains(s.stamp, e.Name) {
			continue
		}
		for name, ch := range e.Artifacts.Chart.Channels {
			for j := range ch.Releases {
				ch.Releases[j].ContractVersion = "2.0.0-alpha.2"
			}
			e.Artifacts.Chart.Channels[name] = ch
		}
	}
	floors := providers.DefaultFloors()
	var skew map[providers.Extension]int
	if s.sameMinor {
		skew = make(map[providers.Extension]int)
	} else {
		floors[providers.PostgreSQL] = providers.Floor{Version: "0.8.0"}
	}
	maps.Copy(floors, s.floors)
	res, err := providers.Select(t.Context(), ProviderInstallation(inv), idx, providers.DirCharts{Dir: chartsFixture},
		providers.Options{
			Window:            &contract.Window{Min: "2.0.0-alpha.2", Current: "2.0.0-alpha.2"},
			Floors:            floors,
			Pins:              s.pins,
			OperatorMinorSkew: skew,
		},
	)
	require.NoError(t, err)
	require.NoError(t, res.Errors())
	return res
}

func assessWithProviders(t *testing.T, objs objects, s selection) *Assessment {
	t.Helper()
	inv := discover(t, objs)
	return Assess(&Input{Inventory: inv, ReleaseName: v1test.ReleaseName, Providers: choose(t, inv, s)})
}

// providerReady is the installation of the fixtures changed so that
// provider releases can take it over: its MongoDB database has the CPU the
// provider requires.
func providerReady(t *testing.T) objects {
	t.Helper()
	return installation(t).
		set(t, "DatabaseCluster", "mig-psmdb", "600m", "spec", "engine", "resources", "cpu")
}

func TestProviderInstallation(t *testing.T) {
	t.Parallel()

	failed := copyOf(t, "csv-pxc.yaml", "a-team", "percona-xtradb-cluster-operator.v1.20.0")
	require.NoError(t, unstructured.SetNestedField(failed.Object, "Failed", "status", "phase"))
	objs := installation(t).
		set(t, "DatabaseCluster", "mig-psmdb", "mig-pmm", "spec", "monitoring", "monitoringConfigName").
		with(pxcIn(t, "a-team", "1.19.0")...).
		with(failed).
		with(v1test.NewDBNamespace("b-team"), copyOf(t, "csv-psmdb.yaml", "b-team", "percona-server-mongodb-operator.v1.22.0"))

	got := ProviderInstallation(discover(t, objs))
	assert.Equal(t, providers.Installation{
		V1Version: "1.17.1",
		Engines: map[providers.Extension]providers.Engine{
			providers.PXC: {
				Operators: map[string]string{"a-team": "1.19.0", "everest": "1.20.0"},
				Clusters: []providers.Cluster{
					{Namespace: "a-team", Name: "mig-pxc", Build: "8.4.8-8.1", CRVersion: "1.20.0"},
					{Namespace: "everest", Name: "mig-pxc", Build: "8.4.8-8.1", CRVersion: "1.20.0"},
				},
			},
			providers.PSMDB: {
				Operators: map[string]string{"everest": "1.23.1"},
				Clusters:  []providers.Cluster{{Namespace: "everest", Name: "mig-psmdb", Build: "7.0.43-23", CRVersion: "1.23.1", Monitored: true}},
			},
			providers.PostgreSQL: {
				Operators: map[string]string{"everest": "3.1.0"},
				Clusters:  []providers.Cluster{{Namespace: "everest", Name: "mig-pg", Build: "17.11.1-3", CRVersion: "3.1.0"}},
			},
		},
	}, got, "the failed CSV in a-team and the operator of b-team, which has no databases, don't count",
	)

	assert.Empty(t, ProviderInstallation(discover(t, objs.without("Secret").without("DatabaseCluster"))).Engines)
}

func TestProviderChecks(t *testing.T) {
	t.Parallel()

	const (
		installationScope = "installation"
		pxcEngine         = "engine pxc"
		psmdbEngine       = "engine psmdb"
		pgEngine          = "engine postgresql"
		pxc               = "database everest/mig-pxc"
		psmdb             = "database everest/mig-psmdb"
		pg                = "database everest/mig-pg"
	)
	testCases := []struct {
		name      string
		objects   func(t *testing.T) objects
		selection selection
		want      []found
		// message and remedy, if set, are in the message and the remedy of
		// the first finding of code.
		code    Code
		message string
		remedy  string
	}{
		{
			name:    "a release for every engine",
			objects: providerReady,
		},
		{
			name: "namespaces behind the provider's operator",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).with(pxcIn(t, "a-team", "1.19.0")...)
			},
			want: []found{{pxcEngine, OperatorVersionsDiffer, Blocker}, {pxcEngine, NoProviderRelease, Blocker}},
			code: NoProviderRelease,
			message: "No release of provider-percona-xtradb-cluster can take over the pxc databases. 0.6.0: bundles the PXC operator " +
				"1.20.0, but v1 runs 1.19.0 in namespace a-team. 0.5.1 to 0.1.0 (8 releases): does not declare the " +
				"OpenEverest it was built for: it predates contract stamping " +
				"(https://github.com/openeverest/provider-percona-xtradb-cluster/pull/79); older than 0.6.0, the first release " +
				"adoption works with.",
			remedy: "In OpenEverest v1, upgrade the operators of namespace a-team (Upgrade Operators, in the namespace's settings) " +
				"until the PXC operator is at 1.20.0; provider-percona-xtradb-cluster 0.6.0 bundles 1.20.0. Then run assess again.",
		},
		{
			name: "an engine build without a bundle",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).set(t, "DatabaseCluster", "mig-pg", "17.5-1", "spec", "engine", "version")
			},
			want:    []found{{pgEngine, NoProviderRelease, Blocker}, {pg, EngineBuildNotBundled, Blocker}},
			code:    EngineBuildNotBundled,
			message: "provider-percona-postgresql 0.8.0 has no bundle for its engine build, 17.5-1.",
			remedy: "In OpenEverest v1, upgrade it to a build provider-percona-postgresql 0.8.0 has a bundle for (17.7-2, 17.9-1, 17.10-1, " +
				"17.11.1-1, 17.11.1-3, 17.12.1-2), or wait for a release of provider-percona-postgresql with a bundle for 17.5-1. " +
				"Then run assess again.",
		},
		{
			name: "a crVersion outside the window of the operator that takes over",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).set(t, "PerconaServerMongoDB", "mig-psmdb", "1.21.0", "spec", "crVersion")
			},
			want: []found{{psmdbEngine, NoProviderRelease, Blocker}, {psmdb, CRVersionOutsideWindow, Blocker}},
			code: CRVersionOutsideWindow,
			message: "Its crVersion, 1.21.0, is older than the crVersions the PSMDB operator 1.24.0 that provider-percona-server-mongodb " +
				"0.7.0 bundles manages: 1.22, 1.23, 1.24.",
			remedy: "In OpenEverest v1, upgrade its CRD version, in the settings of its namespace. Then run assess again.",
		},
		{
			name: "less CPU than the provider admits",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).set(t, "DatabaseCluster", "mig-psmdb", "500m", "spec", "engine", "resources", "cpu")
			},
			want: []found{{psmdb, ResourcesBelowProviderMinimum, Blocker}},
			code: ResourcesBelowProviderMinimum,
			message: "provider-percona-server-mongodb 0.7.0 admits an engine with a CPU limit of at least 600m, a memory limit of at least 512M " +
				"and a storage size of at least 1G; the database has a CPU limit of 500m.",
			remedy: "In v1, raise its CPU limit to at least 600m. Then run assess again.",
		},
		{
			// provider-percona-server-mongodb#188 admits what v1 accepted.
			name: "v1's minimums",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).
					set(t, "DatabaseCluster", "mig-psmdb", "512M", "spec", "engine", "resources", "memory").
					set(t, "DatabaseCluster", "mig-psmdb", "1G", "spec", "engine", "storage", "size")
			},
		},
		{
			name: "below v1's minimums",
			objects: func(t *testing.T) objects {
				t.Helper()
				return providerReady(t).
					set(t, "DatabaseCluster", "mig-psmdb", "256M", "spec", "engine", "resources", "memory").
					set(t, "DatabaseCluster", "mig-psmdb", "512M", "spec", "engine", "storage", "size")
			},
			want:    []found{{psmdb, ResourcesBelowProviderMinimum, Blocker}},
			code:    ResourcesBelowProviderMinimum,
			message: "the database has a memory limit of 256M and a storage size of 512M.",
			remedy: "In v1, raise its memory limit to at least 512M and its storage size to at least 1G. v1 can grow the " +
				"storage when its storage class allows volume expansion. Then run assess again.",
		},
		{
			name: "no CPU limit",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := providerReady(t)
				unstructured.RemoveNestedField(objs.find(t, "DatabaseCluster", "mig-psmdb").Object, "spec", "engine", "resources", "cpu")
				return objs
			},
			want:    []found{{psmdb, ResourcesBelowProviderMinimum, Blocker}},
			code:    ResourcesBelowProviderMinimum,
			message: "the database has no CPU limit.",
		},
		{
			name:    "a pin below the floor",
			objects: providerReady,
			selection: selection{
				stamp: []string{"percona-server-mongodb"},
				pins:  map[providers.Extension]string{providers.PSMDB: "0.6.1"},
			},
			want: []found{{psmdbEngine, ProviderPinBelowFloor, Warning}},
			code: ProviderPinBelowFloor,
			message: "provider-percona-server-mongodb 0.6.1, pinned with --provider psmdb=0.6.1, is below the adoption-ready floor: " +
				"0.6.2 is the oldest release adoption is known to work with.",
		},
		{
			name:    "a pinned release that doesn't qualify",
			objects: providerReady,
			selection: selection{
				sameMinor: true,
				floors:    map[providers.Extension]providers.Floor{providers.PostgreSQL: {Version: "0.8.0"}},
				pins:      map[providers.Extension]string{providers.PSMDB: "0.7.0"},
			},
			want: []found{{psmdbEngine, NoProviderRelease, Blocker}},
			code: NoProviderRelease,
			message: "provider-percona-server-mongodb 0.7.0, pinned with --provider psmdb=0.7.0, can't take over the psmdb databases. " +
				"0.7.0: bundles the PSMDB operator 1.24.0, but v1 runs 1.23.1 in namespace everest.",
		},
		{
			name:      "a pinned release the index doesn't list",
			objects:   providerReady,
			selection: selection{pins: map[providers.Extension]string{providers.PSMDB: "9.9.9"}},
			want:      []found{{psmdbEngine, NoProviderRelease, Blocker}},
			code:      NoProviderRelease,
			message:   "No release of provider-percona-server-mongodb can take over the psmdb databases. The pinned release 9.9.9 is not in the index.",
		},
		{
			name:      "an unused pin",
			objects:   providerReady,
			selection: selection{pins: map[providers.Extension]string{providers.PMM: "0.1.0"}},
			want:      []found{{installationScope, UnusedProviderPin, Warning}},
			code:      UnusedProviderPin,
			message:   "--provider pmm=0.1.0 is ignored: no database is monitored.",
		},
		{
			name: "a monitoring release",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, providerReady(t), "pxc", "percona/pmm-client:3", "pmmservertoken")
			},
			want: nil,
		},
		{
			name: "no monitoring release",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, providerReady(t), "pxc", "percona/pmm-client:3", "pmmservertoken")
			},
			selection: selection{
				floors: map[providers.Extension]providers.Floor{providers.PMM: {Needs: []providers.Fix{{Issue: "https://example.com/1", Summary: "a fix"}}}},
			},
			want: []found{{pxc, NoMonitoringRelease, Blocker}},
			code: NoMonitoringRelease,
			message: "The database is monitored with MonitoringConfig mig-pmm, and no release of monitoring-pmm can take its " +
				"monitoring over. 0.1.2: no release has the fixes adoption needs yet: a fix (https://example.com/1). 0.1.0: " +
				"does not declare the OpenEverest it was built for: it predates contract stamping " +
				"(https://github.com/openeverest/monitoring-pmm/pull/22); no release has the fixes adoption needs yet: " +
				"a fix (https://example.com/1).",
			remedy: "No release of monitoring-pmm has the fixes adoption needs yet: a fix (https://example.com/1). " +
				"Wait for one, and for a version of this tool that accepts it. To migrate anyway with a release that isn't " +
				"adoption-ready, pin it: monitoring-pmm 0.1.2 is the newest that runs on OpenEverest 2.0.0-alpha.2 " +
				"(--provider pmm=0.1.2). Adoption may fail or change the clusters. Or turn monitoring off for the database in v1, " +
				"or pass --ignore-blocker=NoMonitoringRelease to plan and the phases after it to migrate the database without " +
				"its monitoring. Then run assess again.",
		},
		{
			name: "no monitoring release for PMM 2 monitoring",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, providerReady(t), "pxc", "percona/pmm-client:2", "apiKey")
			},
			want:    []found{{pxc, PMM2Monitoring, Blocker}},
			code:    PMM2Monitoring,
			message: "v2 supports PMM 3 only",
		},
		{
			name: "a monitoring pin below the floor",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, providerReady(t), "pxc", "percona/pmm-client:3", "pmmservertoken")
			},
			selection: selection{
				stamp: []string{"monitoring-pmm"},
				pins:  map[providers.Extension]string{providers.PMM: "0.1.0"},
			},
			want: []found{{installationScope, ProviderPinBelowFloor, Warning}},
			code: ProviderPinBelowFloor,
			message: "monitoring-pmm 0.1.0, pinned with --provider pmm=0.1.0, is below the adoption-ready floor: 0.1.2 is " +
				"the oldest release adoption is known to work with.",
		},
		{
			name: "a monitoring pin below a floor that waits for a fix",
			objects: func(t *testing.T) objects {
				t.Helper()
				return monitored(t, providerReady(t), "pxc", "percona/pmm-client:3", "pmmservertoken")
			},
			selection: selection{
				stamp:  []string{"monitoring-pmm"},
				floors: map[providers.Extension]providers.Floor{providers.PMM: {Needs: []providers.Fix{{Issue: "https://example.com/1", Summary: "a fix"}}}},
				pins:   map[providers.Extension]string{providers.PMM: "0.1.0"},
			},
			want: []found{{installationScope, ProviderPinBelowFloor, Warning}},
			code: ProviderPinBelowFloor,
			message: "monitoring-pmm 0.1.0, pinned with --provider pmm=0.1.0, is below the adoption-ready floor: no release has " +
				"the fixes adoption needs yet: a fix (https://example.com/1).",
		},
		{
			name:      "operator on v1's minor only",
			objects:   installation,
			selection: selection{sameMinor: true},
			want: []found{
				{"engine postgresql", NoProviderRelease, Blocker},
				{psmdbEngine, NoProviderRelease, Blocker},
				{psmdb, ResourcesBelowProviderMinimum, Blocker},
			},
			code: NoProviderRelease,
			message: "No release of provider-percona-postgresql can take over the postgresql databases. 0.8.0: no release has the " +
				"fixes adoption needs yet: adoption must not create a postgres schema that shadows public for the postgres user " +
				"(https://github.com/openeverest/provider-percona-postgresql/issues/152).",
			remedy: "No release of provider-percona-postgresql has the fixes adoption needs yet: adoption must not create a postgres " +
				"schema that shadows public for the postgres user (https://github.com/openeverest/provider-percona-postgresql/issues/152). " +
				"Wait for one, and for a version of this tool that accepts it. To migrate anyway with a release that isn't " +
				"adoption-ready, pin it: provider-percona-postgresql 0.8.0 is the newest that runs on OpenEverest 2.0.0-alpha.2 " +
				"(--provider postgresql=0.8.0).",
		},
		{
			name:    "operator on v1's minor only, pinning provider-percona-postgresql 0.8.0",
			objects: installation,
			selection: selection{
				sameMinor: true,
				pins:      map[providers.Extension]string{providers.PostgreSQL: "0.8.0"},
			},
			want: []found{
				{"engine postgresql", ProviderPinBelowFloor, Warning},
				{psmdbEngine, NoProviderRelease, Blocker},
				{psmdb, ResourcesBelowProviderMinimum, Blocker},
			},
			code: ProviderPinBelowFloor,
			message: "provider-percona-postgresql 0.8.0, pinned with --provider postgresql=0.8.0, is below the adoption-ready " +
				"floor: no release has the fixes adoption needs yet: adoption must not create a postgres schema that shadows " +
				"public for the postgres user (https://github.com/openeverest/provider-percona-postgresql/issues/152).",
			remedy: "drop the pin. Adoption with it may fail or change the databases. With 0.8.0, adoption creates a schema named " +
				"postgres in each database",
		},
		{
			name:    "operator on v1's minor only, but for provider-percona-postgresql#152",
			objects: installation,
			selection: selection{
				sameMinor: true,
				floors:    map[providers.Extension]providers.Floor{providers.PostgreSQL: {Version: "0.8.0"}},
			},
			want: []found{
				{psmdbEngine, NoProviderRelease, Blocker},
				{psmdb, ResourcesBelowProviderMinimum, Blocker},
			},
			code: NoProviderRelease,
			message: "No release of provider-percona-server-mongodb can take over the psmdb databases. 0.7.0: bundles the PSMDB operator " +
				"1.24.0, but v1 runs 1.23.1 in namespace everest. 0.6.2: does not declare the OpenEverest it was built for: it " +
				"predates contract stamping (https://github.com/openeverest/provider-percona-server-mongodb/pull/181). 0.6.1 to " +
				"0.2.0 (7 releases): does not declare the OpenEverest it was built for: it predates contract stamping " +
				"(https://github.com/openeverest/provider-percona-server-mongodb/pull/181); older than 0.6.2, the first release " +
				"adoption works with.",
			remedy: "https://github.com/openeverest/openeverest/issues/3924 tracks it. Then run assess again.",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := assessWithProviders(t, tc.objects(t), tc.selection)
			assert.Equal(t, tc.want, findings(a))
			for _, f := range allFindings(a) {
				assert.NotContains(t, strings.ToLower(f.Remedy), "delet", "%s: no remedy may delete data", f.Code)
			}
			assert.Equal(t, slices.ContainsFunc(tc.want, func(f found) bool { return f.severity == Blocker }), a.Blocked)
			if tc.code == "" {
				return
			}
			i := slices.IndexFunc(allFindings(a), func(f Finding) bool { return f.Code == tc.code })
			require.GreaterOrEqual(t, i, 0)
			f := allFindings(a)[i]
			assert.Contains(t, f.Message, tc.message)
			assert.NotEmpty(t, f.Remedy)
			if tc.remedy != "" {
				assert.Contains(t, f.Remedy, tc.remedy)
			}
		})
	}
}

func TestProvidersOfResults(t *testing.T) {
	t.Parallel()

	a := assessWithProviders(t, providerReady(t), selection{})
	assert.False(t, a.Blocked)
	require.NotNil(t, a.Providers)
	want := map[inventory.Engine]*ProviderRelease{
		inventory.EnginePostgreSQL: {Name: "provider-percona-postgresql", Version: "0.8.0"},
		inventory.EnginePSMDB:      {Name: "provider-percona-server-mongodb", Version: "0.7.0"},
		inventory.EnginePXC:        {Name: "provider-percona-xtradb-cluster", Version: "0.6.0"},
	}
	for _, e := range a.Engines {
		assert.Equal(t, want[e.Engine], e.Provider, e.Engine)
	}
	for _, d := range a.Databases {
		assert.Equal(t, want[d.Engine], d.Provider, d.Key())
	}

	a = assessObjects(t, providerReady(t))
	assert.Nil(t, a.Providers, "no choice, no provider checks")
	assert.Nil(t, a.Engines[0].Provider)
}

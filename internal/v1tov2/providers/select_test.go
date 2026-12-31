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

package providers_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// The fixtures:
//
//   - testdata/index.json is the Plugin Hub index of 2026-12-19 trimmed to
//     the entries the tool reads, plus one it doesn't. The newest release of
//     each Percona provider is stamped for OpenEverest 2.0.0-alpha.2:
//     provider-percona-xtradb-cluster 0.6.0 (PXC operator 1.20.0),
//     provider-percona-server-mongodb 0.7.0 (PSMDB operator 1.24.0) and
//     provider-percona-postgresql 0.8.0 (PostgreSQL operator 3.1.1). The others, and
//     monitoring-pmm 0.1.0, predate the stamps. monitoring-pmm 0.1.2, stamped
//     for 2.0.0-alpha.2, is added from the index of 2026-12-24. Tests that
//     need other stamps set them on the index they load.
//   - testdata/charts holds the charts of the releases tests read, trimmed to
//     what selection reads: Chart.yaml, the bundled operator chart's
//     Chart.yaml and image values, and the version catalog.
const (
	indexFixture  = "testdata/index.json"
	chartsFixture = "testdata/charts"

	pxcRef   = "oci://ghcr.io/openeverest/charts/provider-percona-xtradb-cluster"
	psmdbRef = "oci://ghcr.io/openeverest/charts/provider-percona-server-mongodb"
	pgRef    = "oci://ghcr.io/openeverest/charts/provider-percona-postgresql"

	// psmdbTracking is the issue the PSMDB advice points to while no
	// release can take over v1's operator.
	psmdbTracking = "https://github.com/openeverest/openeverest/issues/3924"
)

func loadIndex(t *testing.T) *providers.Index {
	t.Helper()
	idx, err := providers.LoadIndex(t.Context(), indexFixture, nil)
	require.NoError(t, err)
	return idx
}

func window(minimum, current string) *contract.Window {
	return &contract.Window{Min: minimum, Current: current}
}

// alpha2 is the window of core 2.0.0-alpha.2, which the newest releases are
// stamped for; alpha1 that of the core before, which they don't run on.
//
//nolint:gochecknoglobals
var (
	alpha1 = window("2.0.0-alpha.1", "2.0.0-alpha.1")
	alpha2 = window("2.0.0-alpha.2", "2.0.0-alpha.2")
)

// plusOne lets the PSMDB provider be one operator minor ahead of v1.
func plusOne() map[providers.Extension]int {
	return map[providers.Extension]int{providers.PSMDB: 1}
}

// v117 is the installation the proof of concept migrated: OpenEverest v1
// 1.17.1 with a cluster of each engine.
func v117() providers.Installation {
	return providers.Installation{
		V1Version: "1.17.1",
		Engines: map[providers.Extension]providers.Engine{
			providers.PXC: {
				Operators: map[string]string{"everest": "1.20.0"},
				Clusters:  []providers.Cluster{{Namespace: "everest", Name: "mig-pxc", Build: "8.4.8-8.1", CRVersion: "1.20.0"}},
			},
			providers.PSMDB: {
				Operators: map[string]string{"everest": "1.23.1"},
				Clusters:  []providers.Cluster{{Namespace: "everest", Name: "mig-psmdb", Build: "7.0.43-23", CRVersion: "1.23.1"}},
			},
			providers.PostgreSQL: {
				Operators: map[string]string{"everest": "3.1.0"},
				Clusters:  []providers.Cluster{{Namespace: "everest", Name: "mig-pg", Build: "17.11.1-3", CRVersion: "3.1.0"}},
			},
		},
	}
}

// loadStamped loads the index with the releases of entry listed in versions
// stamped for contractVersion.
func loadStamped(t *testing.T, entry, contractVersion string, versions ...string) *providers.Index {
	t.Helper()
	idx := loadIndex(t)
	stampReleases(idx, entry, contractVersion, versions...)
	return idx
}

// stampReleases sets the contractVersion of the releases of entry listed in
// versions; "" removes it.
func stampReleases(idx *providers.Index, entry, contractVersion string, versions ...string) {
	for i := range idx.Extensions {
		e := &idx.Extensions[i]
		if e.Name != entry || e.Artifacts.Chart == nil {
			continue
		}
		for name, ch := range e.Artifacts.Chart.Channels {
			for j := range ch.Releases {
				for _, v := range versions {
					if ch.Releases[j].Version == v {
						ch.Releases[j].ContractVersion = contractVersion
					}
				}
			}
			e.Artifacts.Chart.Channels[name] = ch
		}
	}
}

// ruleFloors are the floors the tests of the rules choose with: the
// defaults, but the PostgreSQL floor at 0.8.0, below the default of 0.8.1
// (provider-percona-postgresql#152), so that the PostgreSQL fixtures, whose
// newest release is 0.8.0, still exercise rules 2 to 4. TestSelectV117 and
// TestSelectPostgreSQLSchema choose with the defaults.
func ruleFloors() map[providers.Extension]providers.Floor {
	floors := providers.DefaultFloors()
	floors[providers.PostgreSQL] = providers.Floor{Version: "0.8.0"}
	return floors
}

// atSkewZero returns opts, without an operator minor skew of its own, with
// none: the tests of the rules pin the skew, so that a default raised
// doesn't move them. TestDefaultOperatorMinorSkew checks the default.
func atSkewZero(opts providers.Options) providers.Options {
	if opts.OperatorMinorSkew == nil {
		opts.OperatorMinorSkew = make(map[providers.Extension]int)
	}
	return opts
}

func selectFixture(t *testing.T, inst providers.Installation, opts providers.Options) *providers.Result {
	t.Helper()
	return selectIndex(t, loadIndex(t), inst, opts)
}

// selectIndex chooses from idx, with ruleFloors unless opts sets floors.
func selectIndex(t *testing.T, idx *providers.Index, inst providers.Installation, opts providers.Options) *providers.Result {
	t.Helper()
	if opts.Floors == nil {
		opts.Floors = ruleFloors()
	}
	opts = atSkewZero(opts)
	res, err := providers.Select(t.Context(), inst, idx, providers.DirCharts{Dir: chartsFixture}, opts)
	require.NoError(t, err)
	return res
}

func selection(t *testing.T, res *providers.Result, e providers.Extension) providers.Selection {
	t.Helper()
	for _, s := range res.Selections {
		if s.Extension == e {
			return s
		}
	}
	require.Failf(t, "no selection", "for %s", e)
	return providers.Selection{}
}

func rejections(c providers.Candidate) map[providers.Rule]string {
	out := make(map[providers.Rule]string, len(c.Rejections))
	for _, r := range c.Rejections {
		out[r.Rule] = r.Reason
	}
	return out
}

// TestSelectV117 chooses for the v1 1.17.1 of the proof of concept from the
// index as published, with the tool's defaults but the operator minor
// skew, pinned at 0.
func TestSelectV117(t *testing.T) {
	t.Parallel()

	res := selectFixture(t, v117(), providers.Options{Window: alpha2, Floors: providers.DefaultFloors()})

	assert.Equal(t, providers.ContractWindow{Min: "2.0.0-alpha.2", Current: "2.0.0-alpha.2"}, res.Contract)
	assert.Equal(t, providers.IndexInfo{Source: indexFixture, GeneratedAt: "2026-12-19T05:44:50Z"}, res.Index)
	require.Len(t, res.Selections, 3, "no cluster is monitored, so there is no PMM selection")
	assert.True(t, res.Blocked())

	pxc := selection(t, res, providers.PXC)
	assert.Equal(t, &providers.Release{
		Version:         "0.6.0",
		Chart:           pxcRef,
		Digest:          "sha256:e422be33310a219a6d0f7e268089a358adaba65f494f7a7979dcb9139edfc709",
		ContractVersion: "2.0.0-alpha.2",
		OperatorVersion: "1.20.0",
	}, pxc.Chosen,
	)
	assert.Equal(t, "the newest release, and it meets every rule", pxc.Reason)
	assert.Equal(t, "provider-percona-xtradb-cluster 0.6.0: the newest release, and it meets every rule", pxc.Summary())
	assert.Equal(t, "provider-percona-xtradb-cluster", pxc.Name)
	assert.Equal(t, providers.Floor{
		Version: "0.6.0",
		Note:    "the first release that keeps an existing cluster's crVersion, proxy resources and ProxySQL storage",
	}, pxc.Floor,
	)
	assert.Len(t, pxc.Candidates, 1)
	assert.Empty(t, pxc.Advice)

	// 0.8.0, the fixtures' newest PostgreSQL release, is below the floor
	// of 0.8.1 (provider-percona-postgresql#152):
	// TestSelectPostgreSQLSchema.
	pg := selection(t, res, providers.PostgreSQL)
	assert.Nil(t, pg.Chosen)
	assert.Equal(t, "provider-percona-postgresql", pg.Name)

	// 0.7.0 bundles the PSMDB operator 1.24.0, a minor ahead of v1's, and
	// 0.6.2, the last release before it, isn't stamped.
	psmdb := selection(t, res, providers.PSMDB)
	assert.Nil(t, psmdb.Chosen)
	assert.Equal(t, "no release meets every rule", psmdb.Reason)
	assert.Zero(t, psmdb.OperatorMinorSkew)
	require.Len(t, psmdb.Candidates, 9)
	assert.Equal(t, "1.24.0", psmdb.Candidates[0].OperatorVersion)
	assert.Equal(t, map[providers.Rule]string{
		providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.23.1 in namespace everest",
	}, rejections(psmdb.Candidates[0]),
	)
	assert.Equal(t, map[providers.Rule]string{
		providers.RuleContract: "does not declare the OpenEverest it was built for: it predates contract stamping " +
			"(https://github.com/openeverest/provider-percona-server-mongodb/pull/181)",
	}, rejections(psmdb.Candidates[1]),
	)
	assert.Equal(t, "older than 0.6.2, the first release adoption works with", rejections(psmdb.Candidates[2])[providers.RuleFloor])
	assert.Equal(t, "0.7.0", psmdb.Basis)
	assert.Empty(t, psmdb.Clusters)
	assert.Equal(t, []string{
		"No release of provider-percona-server-mongodb can take over namespace everest yet: provider-percona-server-mongodb 0.7.0 bundles " +
			"the PSMDB operator 1.24.0, namespace everest runs 1.23.1, no OpenEverest v1 release offers an operator " +
			"provider-percona-server-mongodb 0.7.0 takes over from, and this version of the tool accepts only a provider whose " +
			"operator is on the minor v1 runs. Wait for a version of this tool that accepts provider-percona-server-mongodb 0.7.0: " +
			psmdbTracking + " tracks it.",
	}, psmdb.Advice,
	)
}

// TestSelectOperatorMinorSkew chooses a release one operator minor ahead of
// v1 once the engine allows it, and computes the crVersion window from that
// operator.
func TestSelectOperatorMinorSkew(t *testing.T) {
	t.Parallel()

	res := selectFixture(t, v117(), providers.Options{Window: alpha2, OperatorMinorSkew: plusOne()})
	assert.False(t, res.Blocked())

	psmdb := selection(t, res, providers.PSMDB)
	require.NotNil(t, psmdb.Chosen)
	assert.Equal(t, "0.7.0", psmdb.Chosen.Version)
	assert.Equal(t, "1.24.0", psmdb.Chosen.OperatorVersion)
	assert.Equal(t, 1, psmdb.OperatorMinorSkew)
	assert.Equal(t, "the newest release, and it meets every rule", psmdb.Reason)

	pxc := selection(t, res, providers.PXC)
	assert.Zero(t, pxc.OperatorMinorSkew, "the skew is per engine")

	t.Run("not across a major", func(t *testing.T) {
		t.Parallel()

		inst := v117()
		setOperator(&inst, providers.PostgreSQL, "everest", "2.9.0")
		setCRVersion(&inst, providers.PostgreSQL, "2.9.0")
		res := selectFixture(t, inst, providers.Options{
			Window:            alpha2,
			OperatorMinorSkew: map[providers.Extension]int{providers.PostgreSQL: 1},
		})
		pg := selection(t, res, providers.PostgreSQL)
		assert.Nil(t, pg.Chosen)
		assert.Equal(t, "bundles the PostgreSQL operator 3.1.1, but v1 runs 2.9.0 in namespace everest",
			rejections(firstChecked(pg.Candidates))[providers.RuleOperator],
		)
	})

	t.Run("invalid", func(t *testing.T) {
		t.Parallel()

		for _, skew := range []map[providers.Extension]int{
			{providers.PSMDB: -1},
			{providers.PMM: 1},
		} {
			_, err := providers.Select(t.Context(), v117(), loadIndex(t), providers.DirCharts{Dir: chartsFixture},
				providers.Options{OperatorMinorSkew: skew},
			)
			require.ErrorContains(t, err, "operator minor skew", "%v", skew)
		}
	})
}

func TestSelectTheNewestReleaseThatQualifies(t *testing.T) {
	t.Parallel()

	// A stamped PSMDB release on v1's operator, as a maintenance release
	// would be.
	idx := loadStamped(t, "percona-server-mongodb", "2.0.0-alpha.2", "0.6.1")
	floors := providers.DefaultFloors()
	floors[providers.PSMDB] = providers.Floor{Version: "0.6.1"}
	res := selectIndex(t, idx, v117(), providers.Options{Window: alpha2, Floors: floors})

	psmdb := selection(t, res, providers.PSMDB)
	require.NotNil(t, psmdb.Chosen)
	assert.Equal(t, "0.6.1", psmdb.Chosen.Version)
	assert.Equal(t, "1.23.1", psmdb.Chosen.OperatorVersion)
	assert.Equal(t, "the newest release that meets every rule; 2 newer releases don't", psmdb.Reason)
	require.Len(t, psmdb.Candidates, 3)
	assert.Contains(t, rejections(psmdb.Candidates[0]), providers.RuleOperator)
	assert.Contains(t, rejections(psmdb.Candidates[1]), providers.RuleContract)
	assert.Empty(t, psmdb.Candidates[2].Rejections)

	t.Run("every release is considered when none qualifies", func(t *testing.T) {
		t.Parallel()

		inst := v117()
		setBuild(&inst, providers.PostgreSQL, "13.20-1")
		res := selectFixture(t, inst, providers.Options{Window: alpha2})
		pg := selection(t, res, providers.PostgreSQL)
		assert.Nil(t, pg.Chosen)
		require.Len(t, pg.Candidates, 13)
		assert.Equal(t, map[providers.Rule]string{providers.RuleBuilds: "no bundle for 13.20-1 (everest/mig-pg)"},
			rejections(pg.Candidates[0]),
		)
		assert.Contains(t, rejections(pg.Candidates[1]), providers.RuleFloor)
		assert.Equal(t, []string{"Wait for a release of provider-percona-postgresql with a bundle for 13.20-1, which everest/mig-pg runs."},
			pg.Advice,
		)
	})
}

func TestSelectRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		e      providers.Extension
		modify func(*providers.Installation)
		window *contract.Window
		// stamp stamps these releases of the engine's entry for
		// 2.0.0-alpha.2.
		stamp      []string
		pins       map[providers.Extension]string
		skew       map[providers.Extension]int
		v1Releases []providers.V1Release
		chosen     string
		rules      map[providers.Rule]string
		advice     []string
	}{
		{
			name:   "an operator one patch behind the provider's",
			e:      providers.PostgreSQL,
			chosen: "0.8.0",
		},
		{
			name: "an operator one patch ahead of the provider's",
			e:    providers.PostgreSQL,
			modify: func(i *providers.Installation) {
				i.V1Version = "1.18.0"
				setOperator(i, providers.PostgreSQL, "everest", "3.1.1")
				setBuild(i, providers.PostgreSQL, "17.11.1-1")
			},
			stamp: []string{"0.7.2"},
			pins:  map[providers.Extension]string{providers.PostgreSQL: "0.7.2"},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PostgreSQL operator 3.1.0, but v1 runs the later patch 3.1.1 in namespace everest",
			},
			advice: []string{
				"Wait for a release of provider-percona-postgresql that bundles the PostgreSQL operator 3.1 at 3.1.1 or later: namespace " +
					"everest runs 3.1.1, newer than the 3.1.0 that provider-percona-postgresql 0.7.2 bundles, and an operator can't be downgraded.",
				"Or pin another release of provider-percona-postgresql, or drop --provider postgresql to let the tool choose.",
			},
		},
		{
			name: "a namespace behind on an operator the installed v1 offers",
			e:    providers.PXC,
			modify: func(i *providers.Installation) {
				setOperator(i, providers.PXC, "team-b", "1.19.0")
				addCluster(i, providers.PXC, providers.Cluster{Namespace: "team-b", Name: "db", Build: "8.4.8-8.1", CRVersion: "1.19.0"})
			},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PXC operator 1.20.0, but v1 runs 1.19.0 in namespace team-b",
			},
			advice: []string{
				"In OpenEverest v1, upgrade the operators of namespace team-b (Upgrade Operators, in the namespace's settings) " +
					"until the PXC operator is at 1.20.0; provider-percona-xtradb-cluster 0.6.0 bundles 1.20.0.",
			},
		},
		{
			name: "a namespace two minors behind, with a skew of 1",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				setOperator(i, providers.PSMDB, "team-b", "1.22.0")
				addCluster(i, providers.PSMDB, providers.Cluster{Namespace: "team-b", Name: "db", Build: "7.0.43-23", CRVersion: "1.22.0"})
			},
			skew: plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.22.0 in namespace team-b",
			},
			advice: []string{
				"In OpenEverest v1, upgrade the operators of namespace team-b (Upgrade Operators, in the namespace's settings) " +
					"until the PSMDB operator is at 1.23.1; provider-percona-server-mongodb 0.7.0 bundles 1.24.0.",
			},
		},
		{
			name:   "a namespace with an operator but no clusters of the engine",
			e:      providers.PXC,
			modify: func(i *providers.Installation) { setOperator(i, providers.PXC, "team-c", "1.19.0") },
			chosen: "0.6.0",
		},
		{
			name: "never a v1 release below the minimum",
			e:    providers.PXC,
			modify: func(i *providers.Installation) {
				i.V1Version = "1.16.2"
				setOperator(i, providers.PXC, "everest", "1.19.0")
				setCRVersion(i, providers.PXC, "1.19.0")
			},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PXC operator 1.20.0, but v1 runs 1.19.0 in namespace everest",
			},
			advice: []string{
				"Upgrade OpenEverest v1 to 1.17, the first release that offers the PXC operator 1.20.0, then upgrade the " +
					"operators of namespace everest (Upgrade Operators, in the namespace's settings) until it is at 1.20.0; " +
					"provider-percona-xtradb-cluster 0.6.0 bundles 1.20.0.",
			},
		},
		{
			name: "namespaces behind on an operator only a later v1 offers",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				i.V1Version = "1.16.2"
				setOperator(i, providers.PSMDB, "everest", "1.22.0")
				setOperator(i, providers.PSMDB, "team-b", "1.22.0")
				addCluster(i, providers.PSMDB, providers.Cluster{Namespace: "team-b", Name: "db", Build: "7.0.43-23"})
				setCRVersion(i, providers.PSMDB, "1.22.0")
			},
			skew: plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.22.0 in namespaces everest, team-b",
			},
			advice: []string{
				"Upgrade OpenEverest v1 to 1.17, the first release that offers the PSMDB operator 1.23.1, then upgrade the " +
					"operators of namespaces everest, team-b (Upgrade Operators, in the namespace's settings) until it is at " +
					"1.23.1; provider-percona-server-mongodb 0.7.0 bundles 1.24.0.",
			},
		},
		{
			name: "an operator no v1 release offers",
			e:    providers.PSMDB,
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.23.1 in namespace everest",
			},
			advice: []string{
				"No release of provider-percona-server-mongodb can take over namespace everest yet: provider-percona-server-mongodb 0.7.0 " +
					"bundles the PSMDB operator 1.24.0, namespace everest runs 1.23.1, no OpenEverest v1 release offers an " +
					"operator provider-percona-server-mongodb 0.7.0 takes over from, and this version of the tool accepts only a " +
					"provider whose operator is on the minor v1 runs. Wait for a version of this tool that accepts " +
					"provider-percona-server-mongodb 0.7.0: " + psmdbTracking + " tracks it.",
			},
		},
		{
			name: "an operator too far ahead for the skew",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				setOperator(i, providers.PSMDB, "everest", "1.22.0")
				setCRVersion(i, providers.PSMDB, "1.22.0")
			},
			skew: plusOne(),
			v1Releases: []providers.V1Release{
				{Line: "1.17", Operators: map[providers.Extension][]string{providers.PSMDB: {"1.21.2", "1.22.0"}}},
			},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.22.0 in namespace everest",
			},
			advice: []string{
				"No release of provider-percona-server-mongodb can take over namespace everest yet: provider-percona-server-mongodb 0.7.0 " +
					"bundles the PSMDB operator 1.24.0, namespace everest runs 1.22.0, no OpenEverest v1 release offers an " +
					"operator provider-percona-server-mongodb 0.7.0 takes over from, and this version of the tool accepts a provider " +
					"whose operator is at most one minor ahead of v1's. Wait for a version of this tool that accepts " +
					"provider-percona-server-mongodb 0.7.0: " + psmdbTracking + " tracks it.",
			},
		},
		{
			name:   "a pin that needs a newer core",
			e:      providers.PSMDB,
			window: alpha1,
			pins:   map[providers.Extension]string{providers.PSMDB: "0.7.0"},
			rules: map[providers.Rule]string{
				providers.RuleContract: "needs OpenEverest 2.0.0-alpha.2 or later",
			},
			advice: []string{
				"Use the openeverest-v1-to-v2 of OpenEverest 2.0.0-alpha.2 or later, which provider-percona-server-mongodb 0.7.0 needs, " +
					"or wait for a release of provider-percona-server-mongodb built for OpenEverest 2.0.0-alpha.1.",
				"Or pin another release of provider-percona-server-mongodb, or drop --provider psmdb to let the tool choose.",
			},
		},
		{
			name:   "an unknown operator version",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { delete(i.Engines[providers.PSMDB].Operators, "everest") },
			skew:   plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but the version v1 runs in namespace everest is unknown",
			},
			advice: []string{"Find out which version of the PSMDB operator runs in namespace everest."},
		},
		{
			// 1.21 is in the window of v1's operator, 1.23.1, but not in
			// that of the operator that takes over.
			name:   "a crVersion older than the window of the operator that takes over",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PSMDB, "1.21.0") },
			skew:   plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleCRVersion: "the PSMDB operator 1.24.0 manages crVersion 1.22, 1.23, 1.24, but everest/mig-psmdb is at 1.21.0",
			},
			advice: []string{
				"In OpenEverest v1, upgrade the CRD version of everest/mig-psmdb from 1.21.0, in the namespace's settings; the " +
					"PSMDB operator 1.24.0 that provider-percona-server-mongodb 0.7.0 bundles manages crVersion 1.22, 1.23, 1.24.",
			},
		},
		{
			name:   "a crVersion newer than the operator",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PSMDB, "1.25.0") },
			skew:   plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleCRVersion: "the PSMDB operator 1.24.0 manages crVersion 1.22, 1.23, 1.24, but everest/mig-psmdb is at 1.25.0",
			},
			advice: []string{
				"Wait for a release of provider-percona-server-mongodb whose PSMDB operator manages crVersion 1.25: everest/mig-psmdb is " +
					"at 1.25.0, newer than the operator 1.24.0 that provider-percona-server-mongodb 0.7.0 bundles.",
			},
		},
		{
			name:   "no crVersion yet",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PSMDB, "") },
			skew:   plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleCRVersion: "the PSMDB operator 1.24.0 manages crVersion 1.22, 1.23, 1.24, but everest/mig-psmdb has none",
			},
			advice: []string{"Wait until the PSMDB operator has set the crVersion of everest/mig-psmdb."},
		},
		{
			name:   "a crVersion of the previous operator major",
			e:      providers.PostgreSQL,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PostgreSQL, "2.9.0") },
			chosen: "0.8.0",
		},
		{
			name:   "a crVersion too old for the previous operator major",
			e:      providers.PostgreSQL,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PostgreSQL, "2.8.0") },
			rules: map[providers.Rule]string{
				providers.RuleCRVersion: "the PostgreSQL operator 3.1.1 manages crVersion 2.9, 3.0, 3.1, but everest/mig-pg is at 2.8.0",
			},
		},
		{
			name: "several rules at once",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				setOperator(i, providers.PSMDB, "everest", "1.22.0")
				setBuild(i, providers.PSMDB, "")
			},
			skew: plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.22.0 in namespace everest",
				providers.RuleBuilds:   "no bundle for an unknown build (everest/mig-psmdb)",
			},
			advice: []string{
				"In OpenEverest v1, upgrade the operators of namespace everest (Upgrade Operators, in the namespace's settings) " +
					"until the PSMDB operator is at 1.23.1; provider-percona-server-mongodb 0.7.0 bundles 1.24.0.",
				"Find out which engine build everest/mig-psmdb runs.",
			},
		},
		{
			name: "builds missing in several clusters",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				setBuild(i, providers.PSMDB, "7.0.15-9")
				addCluster(i, providers.PSMDB, providers.Cluster{Namespace: "everest", Name: "b", Build: "7.0.15-9", CRVersion: "1.23.1"})
				addCluster(i, providers.PSMDB, providers.Cluster{Namespace: "everest", Name: "c", Build: "8.0.35-16", CRVersion: "1.23.1"})
			},
			skew: plusOne(),
			rules: map[providers.Rule]string{
				providers.RuleBuilds: "no bundle for 7.0.15-9 (everest/b, everest/mig-psmdb), 8.0.35-16 (everest/c)",
			},
			advice: []string{
				"In OpenEverest v1, upgrade everest/b, everest/mig-psmdb from 7.0.15-9 to a build provider-percona-server-mongodb 0.7.0 " +
					"has a bundle for (7.0.18-11, 7.0.24-13, 7.0.28-15, 7.0.30-16, 7.0.37-20, 7.0.43-23), or wait for a release " +
					"of provider-percona-server-mongodb with a bundle for 7.0.15-9.",
				"Wait for a release of provider-percona-server-mongodb with a bundle for 8.0.35-16, which everest/c runs.",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := v117()
			if tt.modify != nil {
				tt.modify(&inst)
			}
			w := alpha2
			if tt.window != nil {
				w = tt.window
			}
			info := loadIndex(t)
			if len(tt.stamp) > 0 {
				entry := map[providers.Extension]string{providers.PostgreSQL: "percona-postgresql"}[tt.e]
				stampReleases(info, entry, "2.0.0-alpha.2", tt.stamp...)
			}
			res := selectIndex(t, info, inst, providers.Options{
				Window: w, Pins: tt.pins, OperatorMinorSkew: tt.skew, V1Releases: tt.v1Releases,
			})
			sel := selection(t, res, tt.e)

			if tt.chosen != "" {
				require.NotNil(t, sel.Chosen, "candidates: %+v", sel.Candidates)
				assert.Equal(t, tt.chosen, sel.Chosen.Version)
				assert.Empty(t, sel.Advice)
				return
			}
			assert.Nil(t, sel.Chosen)
			require.NotEmpty(t, sel.Candidates)
			best := sel.Candidates[len(sel.Candidates)-1]
			if tt.pins == nil {
				best = firstChecked(sel.Candidates)
			}
			assert.Equal(t, tt.rules, rejections(best))
			if tt.advice != nil {
				assert.Equal(t, tt.advice, sel.Advice)
			}
		})
	}
}

// firstChecked returns the newest candidate whose chart was read.
func firstChecked(cs []providers.Candidate) providers.Candidate {
	for _, c := range cs {
		if c.OperatorVersion != "" {
			return c
		}
	}
	return providers.Candidate{}
}

func setOperator(i *providers.Installation, e providers.Extension, ns, version string) {
	i.Engines[e].Operators[ns] = version
}

func setBuild(i *providers.Installation, e providers.Extension, build string) {
	i.Engines[e].Clusters[0].Build = build
}

func setCRVersion(i *providers.Installation, e providers.Extension, v string) {
	for j := range i.Engines[e].Clusters {
		i.Engines[e].Clusters[j].CRVersion = v
	}
}

func addCluster(i *providers.Installation, e providers.Extension, c providers.Cluster) {
	eng := i.Engines[e]
	eng.Clusters = append(eng.Clusters, c)
	i.Engines[e] = eng
}

func TestSelectPins(t *testing.T) {
	t.Parallel()

	t.Run("below the floor", func(t *testing.T) {
		t.Parallel()

		idx := loadStamped(t, "percona-server-mongodb", "2.0.0-alpha.2", "0.6.1")
		stampReleases(idx, "percona-xtradb-cluster", "2.0.0-alpha.2", "0.5.1")
		res := selectIndex(t, idx, v117(), providers.Options{
			Window: alpha2,
			Pins:   map[providers.Extension]string{providers.PSMDB: "0.6.1", providers.PXC: "0.5.1"},
		})

		psmdb := selection(t, res, providers.PSMDB)
		require.NotNil(t, psmdb.Chosen)
		assert.Equal(t, "0.6.1", psmdb.Chosen.Version)
		assert.Equal(t, "0.6.1", psmdb.Pin)
		assert.True(t, psmdb.BelowFloor)
		assert.Equal(t, "pinned with --provider psmdb=0.6.1", psmdb.Reason)
		assert.Equal(t, []string{
			"provider-percona-server-mongodb 0.6.1 is pinned below the adoption-ready floor: older than 0.6.2, the first release " +
				"adoption works with; adoption may fail or change the clusters",
		}, psmdb.Warnings,
		)

		pxc := selection(t, res, providers.PXC)
		require.NotNil(t, pxc.Chosen)
		assert.Equal(t, "0.5.1", pxc.Chosen.Version)
		assert.Equal(t, []string{
			"provider-percona-xtradb-cluster 0.5.1 is pinned below the adoption-ready floor: older than 0.6.0, the first release " +
				"adoption works with; adoption may fail or change the clusters",
		}, pxc.Warnings,
		)
	})

	t.Run("the other rules still apply", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, v117(), providers.Options{
			Window: alpha2,
			Pins:   map[providers.Extension]string{providers.PSMDB: "0.7.0"},
		})
		psmdb := selection(t, res, providers.PSMDB)
		assert.Nil(t, psmdb.Chosen)
		assert.Equal(t, "the pinned release does not meet every rule", psmdb.Reason)
		require.Len(t, psmdb.Candidates, 1)
		assert.Contains(t, rejections(psmdb.Candidates[0]), providers.RuleOperator)
	})

	t.Run("a release of another channel", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		for i := range idx.Extensions {
			if c := idx.Extensions[i].Artifacts.Chart; c != nil && idx.Extensions[i].Name == "percona-server-mongodb" {
				c.Channels["edge"] = providers.IndexChannel{
					Ref:      psmdbRef,
					Version:  "0.8.0-rc.1",
					Releases: []providers.IndexRelease{{Version: "0.8.0-rc.1", ContractVersion: "2.1.0"}},
				}
			}
		}
		res := selectIndex(t, idx, v117(), providers.Options{
			Window: alpha2,
			Pins:   map[providers.Extension]string{providers.PSMDB: "0.8.0-rc.1"},
		})
		psmdb := selection(t, res, providers.PSMDB)
		require.Len(t, psmdb.Candidates, 1)
		assert.Equal(t, map[providers.Rule]string{providers.RuleContract: "needs OpenEverest 2.1.0 or later"},
			rejections(psmdb.Candidates[0]),
		)
	})

	t.Run("a release the index doesn't list", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, v117(), providers.Options{
			Window: alpha2,
			Pins:   map[providers.Extension]string{providers.PSMDB: "9.9.9"},
		})
		psmdb := selection(t, res, providers.PSMDB)
		assert.Nil(t, psmdb.Chosen)
		assert.Empty(t, psmdb.Candidates)
		assert.Equal(t, "the pinned release 9.9.9 is not in the index", psmdb.Reason)
		assert.Equal(t, []string{
			"Pin a release the index lists: 0.7.0, 0.6.2, 0.6.1, 0.6.0, 0.5.0, 0.4.1, 0.4.0, 0.3.0, 0.2.0.",
		}, psmdb.Advice,
		)
	})

	t.Run("an engine nothing uses", func(t *testing.T) {
		t.Parallel()

		inst := v117()
		delete(inst.Engines, providers.PostgreSQL)
		res := selectFixture(t, inst, providers.Options{
			Window: alpha2,
			Pins:   map[providers.Extension]string{providers.PostgreSQL: "0.8.0"},
		})
		assert.Len(t, res.Selections, 2)
		assert.Equal(t, map[providers.Extension]string{providers.PostgreSQL: "0.8.0"}, res.UnusedPins)
		assert.Nil(t, res.Selection(providers.PostgreSQL))
	})
}

// noCharts fails every read.
type noCharts struct{}

func (noCharts) Chart(context.Context, string, string, string) (*chart.Chart, error) {
	return nil, errors.New("registry unreachable")
}

func TestSelectMonitoring(t *testing.T) {
	t.Parallel()

	monitored := v117()
	monitored.Engines[providers.PXC].Clusters[0].Monitored = true

	t.Run("0.1.2", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, monitored, providers.Options{Window: alpha2, Floors: providers.DefaultFloors()})
		pmm := selection(t, res, providers.PMM)
		assert.Equal(t, "monitoring-pmm", pmm.Name)
		assert.Equal(t, &providers.Release{
			Version:         "0.1.2",
			Chart:           "oci://ghcr.io/openeverest/charts/monitoring-pmm",
			Digest:          "sha256:8bae92e3561b21d44b3fac2faedd4e5f6c642dd3f5b2ebe325e698c5264afc1a",
			ContractVersion: "2.0.0-alpha.2",
		}, pmm.Chosen,
		)
		assert.Empty(t, pmm.Advice)

		// 0.1.0, pinned, declares no contract, which no pin overrides.
		res = selectFixture(t, monitored, providers.Options{
			Window: alpha2, Floors: providers.DefaultFloors(), Pins: map[providers.Extension]string{providers.PMM: "0.1.0"},
		})
		pmm = selection(t, res, providers.PMM)
		assert.Nil(t, pmm.Chosen)
		require.Len(t, pmm.Candidates, 1)
		assert.Equal(t, map[providers.Rule]string{
			providers.RuleContract: "does not declare the OpenEverest it was built for: it predates contract stamping " +
				"(https://github.com/openeverest/monitoring-pmm/pull/22)",
		}, rejections(pmm.Candidates[0]),
		)
	})

	t.Run("no release yet", func(t *testing.T) {
		t.Parallel()

		idx := loadStamped(t, "monitoring-pmm", "", "0.1.2")
		res := selectIndex(t, idx, monitored, providers.Options{Window: alpha2, Floors: providers.DefaultFloors()})
		pmm := selection(t, res, providers.PMM)
		assert.Nil(t, pmm.Chosen)
		assert.Equal(t, []string{
			"Wait for a release of monitoring-pmm built for OpenEverest 2.0.0-alpha.2: its releases predate contract " +
				"stamping, which https://github.com/openeverest/monitoring-pmm/pull/22 adds, so none declares the " +
				"OpenEverest it runs on.",
		}, pmm.Advice,
		)
	})

	t.Run("rules 1 and 5 only", func(t *testing.T) {
		t.Parallel()

		inst := providers.Installation{V1Version: "1.17.1", Engines: map[providers.Extension]providers.Engine{
			providers.PXC: monitored.Engines[providers.PXC],
		}}
		res, err := providers.Select(t.Context(), inst, loadIndex(t), noCharts{}, providers.Options{
			Window: alpha2, Floors: providers.DefaultFloors(),
		})
		require.NoError(t, err)
		pxc := selection(t, res, providers.PXC)
		assert.Equal(t, "registry unreachable", pxc.Error, "a provider's chart is read")
		pmm := selection(t, res, providers.PMM)
		require.NotNil(t, pmm.Chosen, "monitoring-pmm's chart is not read")
		assert.Equal(t, "0.1.2", pmm.Chosen.Version)
		assert.Equal(t, "oci://ghcr.io/openeverest/charts/monitoring-pmm", pmm.Chosen.Chart)
	})
}

func TestSelectChartError(t *testing.T) {
	t.Parallel()

	res, err := providers.Select(t.Context(), v117(), loadIndex(t), noCharts{}, providers.Options{Window: alpha2, Floors: ruleFloors()})
	require.NoError(t, err)
	require.EqualError(t, res.Errors(), "choose a release of provider-percona-xtradb-cluster: registry unreachable\n"+
		"choose a release of provider-percona-server-mongodb: registry unreachable\n"+
		"choose a release of provider-percona-postgresql: registry unreachable",
	)

	psmdb := selection(t, res, providers.PSMDB)
	assert.Nil(t, psmdb.Chosen)
	assert.Equal(t, "provider-percona-server-mongodb 0.7.0 could not be checked", psmdb.Reason)
	assert.Equal(t, "registry unreachable", psmdb.Error)
	assert.Empty(t, psmdb.Candidates, "the release that failed is not a candidate")
}

// stamp sets the contractVersion of every release of an entry, or of every
// entry when entry is ""; "" removes it.
func stamp(idx *providers.Index, entry, contractVersion string) {
	for i := range idx.Extensions {
		e := &idx.Extensions[i]
		if e.Name != entry && entry != "" {
			continue
		}
		if e.Artifacts.Chart == nil {
			continue
		}
		for name, ch := range e.Artifacts.Chart.Channels {
			for j := range ch.Releases {
				ch.Releases[j].ContractVersion = contractVersion
			}
			e.Artifacts.Chart.Channels[name] = ch
		}
	}
}

func TestSelectBeforeContractStamping(t *testing.T) {
	t.Parallel()

	idx := loadIndex(t)
	stamp(idx, "", "")
	res, err := providers.Select(t.Context(), v117(), idx, noCharts{}, providers.Options{Window: alpha2, Floors: ruleFloors()})
	require.NoError(t, err)

	stamping := map[providers.Extension]string{
		providers.PXC:        "https://github.com/openeverest/provider-percona-xtradb-cluster/pull/79",
		providers.PSMDB:      "https://github.com/openeverest/provider-percona-server-mongodb/pull/181",
		providers.PostgreSQL: "https://github.com/openeverest/provider-percona-postgresql/pull/118",
	}
	require.Len(t, res.Selections, 3)
	for _, s := range res.Selections {
		assert.Nil(t, s.Chosen, s.Entry)
		for _, c := range s.Candidates {
			assert.Equal(t,
				"does not declare the OpenEverest it was built for: it predates contract stamping ("+stamping[s.Extension]+")",
				rejections(c)[providers.RuleContract], "%s %s", s.Entry, c.Version,
			)
		}
		assert.Equal(t, []string{
			"Wait for a release of " + s.Name + " built for OpenEverest 2.0.0-alpha.2: its releases predate contract " +
				"stamping, which " + stamping[s.Extension] + " adds, so none declares the OpenEverest it runs on.",
		}, s.Advice,
		)
	}
}

func TestSelectDevelopmentCore(t *testing.T) {
	t.Parallel()

	idx := loadIndex(t)
	stamp(idx, "", "")
	res, err := providers.Select(t.Context(), v117(), idx, noCharts{}, providers.Options{
		Window: window("2.0.0-alpha.2", "2.0.0-alpha.2.next"),
	})
	require.NoError(t, err)
	assert.Contains(t, selection(t, res, providers.PSMDB).Advice,
		"Wait for a release of provider-percona-server-mongodb built for the OpenEverest this tool installs: its releases "+
			"predate contract stamping, which https://github.com/openeverest/provider-percona-server-mongodb/pull/181 "+
			"adds, so none declares the OpenEverest it runs on.")
}

func TestSelectMissingEntry(t *testing.T) {
	t.Parallel()

	idx := loadIndex(t)
	idx.Extensions = idx.Extensions[:1]
	res, err := providers.Select(t.Context(), v117(), idx, noCharts{}, providers.Options{Window: alpha1})
	require.NoError(t, err)

	pxc := selection(t, res, providers.PXC)
	assert.Equal(t, "the index has no provider named percona-xtradb-cluster", pxc.Reason)
	assert.Equal(t, []string{"Read an index that lists it with --index."}, pxc.Advice)
}

func TestSelectInvalidInput(t *testing.T) {
	t.Parallel()

	idx := loadIndex(t)
	charts := providers.DirCharts{Dir: chartsFixture}

	_, err := providers.Select(t.Context(), v117(), nil, charts, providers.Options{})
	require.ErrorContains(t, err, "no index")

	_, err = providers.Select(t.Context(), v117(), idx, nil, providers.Options{})
	require.ErrorContains(t, err, "no chart source")

	inst := v117()
	inst.Engines[providers.PMM] = providers.Engine{}
	_, err = providers.Select(t.Context(), inst, idx, charts, providers.Options{})
	require.ErrorContains(t, err, `"pmm" is not an engine`)

	_, err = providers.Select(t.Context(), v117(), idx, charts, providers.Options{
		Pins: map[providers.Extension]string{providers.PSMDB: "latest"},
	})
	require.ErrorContains(t, err, "pin psmdb=latest")
}

func TestSelectNothingInUse(t *testing.T) {
	t.Parallel()

	res := selectFixture(t, providers.Installation{V1Version: "1.17.1"}, providers.Options{})
	assert.Empty(t, res.Selections)
	assert.False(t, res.Blocked())
}

func TestSelectClusters(t *testing.T) {
	t.Parallel()

	inst := v117()
	setCRVersion(&inst, providers.PSMDB, "1.21.0")
	setBuild(&inst, providers.PSMDB, "7.0.15-9")
	addCluster(&inst, providers.PSMDB, providers.Cluster{Namespace: "everest", Name: "b", Build: "7.0.43-23", CRVersion: "1.25.0"})
	addCluster(&inst, providers.PSMDB, providers.Cluster{Namespace: "everest", Name: "c", Build: "8.0.35-16", CRVersion: "1.23.1"})
	res := selectFixture(t, inst, providers.Options{Window: alpha2, OperatorMinorSkew: plusOne()})

	psmdb := selection(t, res, providers.PSMDB)
	assert.Equal(t, "0.7.0", psmdb.Basis)
	assert.Equal(t, []providers.ClusterProblem{
		{
			Namespace: "everest", Name: "b", Rule: providers.RuleCRVersion,
			Reason: "Its crVersion, 1.25.0, is newer than the PSMDB operator 1.24.0 that provider-percona-server-mongodb 0.7.0 bundles.",
			Remedy: "Wait for a release of provider-percona-server-mongodb whose PSMDB operator manages crVersion 1.25.",
		},
		{
			Namespace: "everest", Name: "c", Rule: providers.RuleBuilds,
			Reason: "provider-percona-server-mongodb 0.7.0 has no bundle for its engine build, 8.0.35-16.",
			Remedy: "Wait for a release of provider-percona-server-mongodb with a bundle for 8.0.35-16.",
		},
		{
			Namespace: "everest", Name: "mig-psmdb", Rule: providers.RuleCRVersion,
			Reason: "Its crVersion, 1.21.0, is older than the crVersions the PSMDB operator 1.24.0 that " +
				"provider-percona-server-mongodb 0.7.0 bundles manages: 1.22, 1.23, 1.24.",
			Remedy: "In OpenEverest v1, upgrade its CRD version, in the settings of its namespace.",
		},
		{
			Namespace: "everest", Name: "mig-psmdb", Rule: providers.RuleBuilds,
			Reason: "provider-percona-server-mongodb 0.7.0 has no bundle for its engine build, 7.0.15-9.",
			Remedy: "In OpenEverest v1, upgrade it to a build provider-percona-server-mongodb 0.7.0 has a bundle for (7.0.18-11, " +
				"7.0.24-13, 7.0.28-15, 7.0.30-16, 7.0.37-20, 7.0.43-23), or wait for a release of provider-percona-server-mongodb " +
				"with a bundle for 7.0.15-9.",
		},
	}, psmdb.Clusters,
	)

	t.Run("none without a basis", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, inst, providers.Options{Window: alpha1})
		pxc := selection(t, res, providers.PXC)
		assert.Empty(t, pxc.Basis, "no PXC release runs on 2.0.0-alpha.1")
		assert.Empty(t, pxc.Clusters)
	})

	t.Run("none for a chosen release", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, v117(), providers.Options{Window: alpha2})
		pxc := selection(t, res, providers.PXC)
		require.NotNil(t, pxc.Chosen)
		assert.Empty(t, pxc.Basis)
		assert.Empty(t, pxc.Clusters)
	})
}

func TestResultIsJSON(t *testing.T) {
	t.Parallel()

	monitored := v117()
	monitored.Engines[providers.PSMDB].Clusters[0].Monitored = true
	res := selectFixture(t, monitored, providers.Options{Window: alpha2, OperatorMinorSkew: plusOne()})

	data, err := json.Marshal(res)
	require.NoError(t, err)
	var back providers.Result
	require.NoError(t, json.Unmarshal(data, &back))
	assert.Equal(t, *res, back)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(data, &doc))
	sels, ok := doc["selections"].([]any)
	require.True(t, ok)
	require.Len(t, sels, 4)
	psmdb, ok := sels[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "psmdb", psmdb["extension"])
	assert.InDelta(t, 1, psmdb["operatorMinorSkew"], 0)
	assert.Equal(t, map[string]any{
		"version":         "0.7.0",
		"chart":           psmdbRef,
		"digest":          "sha256:cbeeb2d7ecbff313f3d19cee0706e447fcdb0f84d06a7e8b53f7a8330e56bdb1",
		"contractVersion": "2.0.0-alpha.2",
		"operatorVersion": "1.24.0",
	}, psmdb["chosen"],
	)
}

func TestCoreWindow(t *testing.T) {
	t.Parallel()

	assert.Equal(t, contract.Window{Min: contract.MinVersion, Current: contract.Version}, providers.CoreWindow())

	res := selectFixture(t, providers.Installation{}, providers.Options{})
	assert.Equal(t, providers.ContractWindow{Min: contract.MinVersion, Current: contract.Version}, res.Contract)
}

// TestDefaultOperatorMinorSkew checks the default skew: PSMDB takes over
// from an operator a minor ahead, which the e2e lane
// op-minor-plus-one/psmdb proves restarts nothing and keeps crVersion; PXC
// and PostgreSQL don't, yet.
func TestDefaultOperatorMinorSkew(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[providers.Extension]int{providers.PXC: 0, providers.PSMDB: 1, providers.PostgreSQL: 0}, providers.DefaultOperatorMinorSkew())

	res, err := providers.Select(t.Context(), v117(), loadIndex(t), providers.DirCharts{Dir: chartsFixture}, providers.Options{Window: alpha2})
	require.NoError(t, err)
	s := selection(t, res, providers.PSMDB)
	require.NotNil(t, s.Chosen, s.Reason)
	assert.Equal(t, "1.24.0", s.Chosen.OperatorVersion, "v1 1.17.1 runs PSMDB operator 1.23.1")
	assert.Equal(t, 1, s.OperatorMinorSkew)
}

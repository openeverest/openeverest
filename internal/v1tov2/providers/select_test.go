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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"

	"github.com/openeverest/openeverest/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// The fixtures:
//
//   - testdata/index.json is the Plugin Hub index of 2026-12-13 trimmed to
//     the entries the tool reads, plus one it doesn't. The published releases
//     predate the chart compatibility stamps, so the newest ones carry
//     contractVersion 2.0.0-alpha.1 here, as their successors will.
//     percona-server-mongodb 0.7.0 (stable, PSMDB operator 1.24.0) and
//     0.8.0-rc.1 (edge) are hypothetical.
//   - testdata/charts holds the charts of those releases, trimmed to what
//     selection reads: Chart.yaml, the bundled operator chart's Chart.yaml
//     and image values, and the version catalog.
const (
	indexFixture  = "testdata/index.json"
	chartsFixture = "testdata/charts"

	psmdbRef = "oci://ghcr.io/openeverest/charts/provider-percona-server-mongodb"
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

// alpha1 is the window of core 2.0.0-alpha.1; alpha2 that of a core that
// still serves extensions built for it.
//
//nolint:gochecknoglobals
var (
	alpha1 = window("2.0.0-alpha.1", "2.0.0-alpha.1")
	alpha2 = window("2.0.0-alpha.1", "2.0.0-alpha.2")
)

// readyFloors pretends the fixes adoption needs have shipped.
func readyFloors() map[providers.Extension]providers.Floor {
	return map[providers.Extension]providers.Floor{
		providers.PXC:        {Version: "0.5.0"},
		providers.PSMDB:      {Version: "0.6.1"},
		providers.PostgreSQL: {Version: "0.7.2"},
		providers.PMM:        {Version: "0.1.0"},
	}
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

func selectFixture(t *testing.T, inst providers.Installation, opts providers.Options) *providers.Result {
	t.Helper()
	res, err := providers.Select(t.Context(), inst, loadIndex(t), providers.DirCharts{Dir: chartsFixture}, opts)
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

func TestSelectV117WithDefaultFloors(t *testing.T) {
	t.Parallel()

	res := selectFixture(t, v117(), providers.Options{Window: alpha1})

	assert.Equal(t, providers.ContractWindow{Min: "2.0.0-alpha.1", Current: "2.0.0-alpha.1"}, res.Contract)
	assert.Equal(t, providers.IndexInfo{Source: indexFixture, GeneratedAt: "2026-12-13T05:45:06Z"}, res.Index)
	require.Len(t, res.Selections, 3, "no cluster is monitored, so there is no PMM selection")
	assert.True(t, res.Blocked())

	pxc := selection(t, res, providers.PXC)
	assert.Nil(t, pxc.Chosen)
	assert.Equal(t, "no release meets every rule", pxc.Reason)
	assert.Equal(t, "percona-xtradb-cluster: no release meets every rule", pxc.Summary())
	assert.Equal(t, "percona-xtradb-cluster", pxc.ProviderName)
	require.Len(t, pxc.Candidates, 8)
	assert.Equal(t, map[providers.Rule]string{providers.RuleFloor: "no release is adoption-ready yet"},
		rejections(pxc.Candidates[0]),
	)
	assert.Equal(t, map[providers.Rule]string{
		providers.RuleContract: "does not declare the OpenEverest it was built for: it predates contract stamping " +
			"(https://github.com/openeverest/provider-percona-xtradb-cluster/pull/79)",
		providers.RuleFloor: "no release is adoption-ready yet",
	}, rejections(pxc.Candidates[2]),
	)
	assert.Equal(t, []string{
		"No release of percona-xtradb-cluster has the fixes adoption needs yet: keep an existing cluster's crVersion " +
			"(https://github.com/openeverest/provider-percona-xtradb-cluster/issues/84) and proxy resources and ProxySQL " +
			"storage (https://github.com/openeverest/provider-percona-xtradb-cluster/issues/83). Wait for one, and for a " +
			"version of this tool that accepts it.",
		"To migrate with a release that isn't adoption-ready anyway, pin it with --provider pxc=<version>; adoption may " +
			"fail or change the clusters.",
	}, pxc.Advice, "0.5.1 runs on this OpenEverest, so only the floor holds PXC back",
	)

	psmdb := selection(t, res, providers.PSMDB)
	assert.Equal(t, &providers.Release{
		Version:         "0.6.1",
		Chart:           psmdbRef,
		Digest:          "sha256:633e6333b4a78b603461642f913075ca858474eea5abb9270f8869fcddb488eb",
		ContractVersion: "2.0.0-alpha.1",
		OperatorVersion: "1.23.1",
	}, psmdb.Chosen,
	)
	assert.Equal(t, "the newest release that meets every rule; 1 newer release doesn't", psmdb.Reason)
	assert.Equal(t, "percona-server-mongodb 0.6.1: the newest release that meets every rule; 1 newer release doesn't",
		psmdb.Summary(),
	)
	require.Len(t, psmdb.Candidates, 2)
	assert.Equal(t, map[providers.Rule]string{providers.RuleContract: "needs OpenEverest 2.0.0-alpha.2 or later"},
		rejections(psmdb.Candidates[0]),
	)
	assert.Empty(t, psmdb.Candidates[1].Rejections)
	assert.Empty(t, psmdb.Advice)
	assert.Empty(t, psmdb.Warnings)

	pg := selection(t, res, providers.PostgreSQL)
	assert.Nil(t, pg.Chosen)
	assert.Equal(t, "provider-percona-postgresql", pg.ProviderName)
	assert.Contains(t, strings.Join(pg.Advice, " "), "https://github.com/openeverest/provider-percona-postgresql/issues/136")
}

func TestSelectTheNewestReleaseThatQualifies(t *testing.T) {
	t.Parallel()

	res := selectFixture(t, v117(), providers.Options{Window: alpha2, Floors: readyFloors()})

	psmdb := selection(t, res, providers.PSMDB)
	require.NotNil(t, psmdb.Chosen)
	assert.Equal(t, "0.6.1", psmdb.Chosen.Version)
	require.Len(t, psmdb.Candidates, 2)
	assert.Equal(t, "1.24.0", psmdb.Candidates[0].OperatorVersion)
	assert.Equal(t, map[providers.Rule]string{
		providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.23.1 in namespace everest",
	}, rejections(psmdb.Candidates[0]),
	)

	pxc := selection(t, res, providers.PXC)
	require.NotNil(t, pxc.Chosen)
	assert.Equal(t, "0.5.1", pxc.Chosen.Version)
	assert.Equal(t, "1.20.0", pxc.Chosen.OperatorVersion)
	assert.Equal(t, "the newest release, and it meets every rule", pxc.Reason)

	// v1 runs 17.11.1-3, which neither PostgreSQL release has a bundle for
	// (openeverest/provider-percona-postgresql#135).
	pg := selection(t, res, providers.PostgreSQL)
	assert.Nil(t, pg.Chosen)
	require.Len(t, pg.Candidates, 12, "every release is considered when none qualifies")
	assert.Equal(t, map[providers.Rule]string{providers.RuleBuilds: "no bundle for 17.11.1-3 (everest/mig-pg)"},
		rejections(pg.Candidates[0]),
	)
	assert.Equal(t, "3.1.1", pg.Candidates[0].OperatorVersion)
	assert.Equal(t, "3.1.0", pg.Candidates[1].OperatorVersion)
	assert.Contains(t, rejections(pg.Candidates[2]), providers.RuleFloor)
	assert.Equal(t, []string{
		"In OpenEverest v1, upgrade everest/mig-pg from 17.11.1-3 to a build percona-postgresql 0.7.3 has a bundle for " +
			"(17.12.1-2), or wait for a release of percona-postgresql with a bundle for 17.11.1-3.",
	}, pg.Advice,
	)
}

func TestSelectRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		e      providers.Extension
		modify func(*providers.Installation)
		window *contract.Window
		pins   map[providers.Extension]string
		chosen string
		rules  map[providers.Rule]string
		advice []string
	}{
		{
			name:   "an operator one patch behind the provider's",
			e:      providers.PostgreSQL,
			modify: func(i *providers.Installation) { setBuild(i, providers.PostgreSQL, "17.11.1-1") },
			chosen: "0.7.3",
		},
		{
			name: "an operator one patch ahead of the provider's",
			e:    providers.PostgreSQL,
			modify: func(i *providers.Installation) {
				i.V1Version = "1.18.0"
				setOperator(i, providers.PostgreSQL, "everest", "3.1.1")
				setBuild(i, providers.PostgreSQL, "17.11.1-1")
			},
			pins: map[providers.Extension]string{providers.PostgreSQL: "0.7.2"},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PostgreSQL operator 3.1.0, but v1 runs the later patch 3.1.1 in namespace everest",
			},
			advice: []string{
				"Wait for a release of percona-postgresql that bundles the PostgreSQL operator 3.1 at 3.1.1 or later: namespace " +
					"everest runs 3.1.1, newer than the 3.1.0 that percona-postgresql 0.7.2 bundles, and an operator can't be downgraded.",
				"Or pin another release of percona-postgresql, or drop --provider postgresql to let the tool choose.",
			},
		},
		{
			name: "a namespace behind on an operator the installed v1 offers",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				setOperator(i, providers.PSMDB, "team-b", "1.22.0")
				addPSMDBCluster(i, providers.Cluster{Namespace: "team-b", Name: "db", Build: "7.0.43-23", CRVersion: "1.22.0"})
			},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.23.1, but v1 runs 1.22.0 in namespace team-b",
			},
			advice: []string{
				"In OpenEverest v1, upgrade the operators of namespace team-b (Upgrade Operators, in the namespace's settings) " +
					"until the PSMDB operator is at 1.23.1; percona-server-mongodb 0.6.1 bundles 1.23.1.",
			},
		},
		{
			name:   "a namespace with an operator but no clusters of the engine",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { setOperator(i, providers.PSMDB, "team-c", "1.22.0") },
			chosen: "0.6.1",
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
					"percona-xtradb-cluster 0.5.1 bundles 1.20.0.",
			},
		},
		{
			name: "namespaces behind on an operator only a later v1 offers",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				i.V1Version = "1.16.2"
				setOperator(i, providers.PSMDB, "everest", "1.22.0")
				setOperator(i, providers.PSMDB, "team-b", "1.22.0")
				addPSMDBCluster(i, providers.Cluster{Namespace: "team-b", Name: "db", Build: "7.0.43-23"})
				setCRVersion(i, providers.PSMDB, "1.22.0")
			},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.23.1, but v1 runs 1.22.0 in namespaces everest, team-b",
			},
			advice: []string{
				"Upgrade OpenEverest v1 to 1.17, the first release that offers the PSMDB operator 1.23.1, then upgrade the " +
					"operators of namespaces everest, team-b (Upgrade Operators, in the namespace's settings) until it is at " +
					"1.23.1; percona-server-mongodb 0.6.1 bundles 1.23.1.",
			},
		},
		{
			name:   "an operator no v1 release offers",
			e:      providers.PSMDB,
			window: alpha2,
			pins:   map[providers.Extension]string{providers.PSMDB: "0.7.0"},
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.24.0, but v1 runs 1.23.1 in namespace everest",
			},
			advice: []string{
				"Wait for a release of percona-server-mongodb that bundles the PSMDB operator 1.23 at 1.23.1 or later, which " +
					"namespace everest runs: no OpenEverest v1 release this tool knows offers the PSMDB operator 1.24.0 that " +
					"percona-server-mongodb 0.7.0 bundles.",
				"Or pin another release of percona-server-mongodb, or drop --provider psmdb to let the tool choose.",
			},
		},
		{
			name: "a pin that needs a newer core",
			e:    providers.PSMDB,
			pins: map[providers.Extension]string{providers.PSMDB: "0.7.0"},
			rules: map[providers.Rule]string{
				providers.RuleContract: "needs OpenEverest 2.0.0-alpha.2 or later",
			},
			advice: []string{
				"Use the everest-v1-to-v2 of OpenEverest 2.0.0-alpha.2 or later, which percona-server-mongodb 0.7.0 needs, " +
					"or wait for a release of percona-server-mongodb built for OpenEverest 2.0.0-alpha.1.",
				"Or pin another release of percona-server-mongodb, or drop --provider psmdb to let the tool choose.",
			},
		},
		{
			name:   "an unknown operator version",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { delete(i.Engines[providers.PSMDB].Operators, "everest") },
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.23.1, but the version v1 runs in namespace everest is unknown",
			},
			advice: []string{"Find out which version of the PSMDB operator runs in namespace everest."},
		},
		{
			name:   "a crVersion older than the operator's window",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PSMDB, "1.20.0") },
			rules: map[providers.Rule]string{
				providers.RuleCRVersion: "the PSMDB operator 1.23.1 manages crVersion 1.21, 1.22, 1.23, but everest/mig-psmdb is at 1.20.0",
			},
			advice: []string{
				"In OpenEverest v1, upgrade the CRD version of everest/mig-psmdb from 1.20.0, in the namespace's settings; the " +
					"PSMDB operator 1.23.1 that percona-server-mongodb 0.6.1 bundles manages crVersion 1.21, 1.22, 1.23.",
			},
		},
		{
			name:   "a crVersion newer than the operator",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PSMDB, "1.24.0") },
			rules: map[providers.Rule]string{
				providers.RuleCRVersion: "the PSMDB operator 1.23.1 manages crVersion 1.21, 1.22, 1.23, but everest/mig-psmdb is at 1.24.0",
			},
			advice: []string{
				"Wait for a release of percona-server-mongodb whose PSMDB operator manages crVersion 1.24: everest/mig-psmdb is " +
					"at 1.24.0, newer than the operator 1.23.1 that percona-server-mongodb 0.6.1 bundles.",
			},
		},
		{
			name:   "no crVersion yet",
			e:      providers.PSMDB,
			modify: func(i *providers.Installation) { setCRVersion(i, providers.PSMDB, "") },
			rules: map[providers.Rule]string{
				providers.RuleCRVersion: "the PSMDB operator 1.23.1 manages crVersion 1.21, 1.22, 1.23, but everest/mig-psmdb has none",
			},
			advice: []string{"Wait until the PSMDB operator has set the crVersion of everest/mig-psmdb."},
		},
		{
			name: "a crVersion of the previous operator major",
			e:    providers.PostgreSQL,
			modify: func(i *providers.Installation) {
				setBuild(i, providers.PostgreSQL, "17.11.1-1")
				setCRVersion(i, providers.PostgreSQL, "2.9.0")
			},
			chosen: "0.7.3",
		},
		{
			name: "a crVersion too old for the previous operator major",
			e:    providers.PostgreSQL,
			modify: func(i *providers.Installation) {
				setBuild(i, providers.PostgreSQL, "17.11.1-1")
				setCRVersion(i, providers.PostgreSQL, "2.8.0")
			},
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
			rules: map[providers.Rule]string{
				providers.RuleOperator: "bundles the PSMDB operator 1.23.1, but v1 runs 1.22.0 in namespace everest",
				providers.RuleBuilds:   "no bundle for an unknown build (everest/mig-psmdb)",
			},
			advice: []string{
				"In OpenEverest v1, upgrade the operators of namespace everest (Upgrade Operators, in the namespace's settings) " +
					"until the PSMDB operator is at 1.23.1; percona-server-mongodb 0.6.1 bundles 1.23.1.",
				"Find out which engine build everest/mig-psmdb runs.",
			},
		},
		{
			name: "builds missing in several clusters",
			e:    providers.PSMDB,
			modify: func(i *providers.Installation) {
				setBuild(i, providers.PSMDB, "7.0.37-20")
				addPSMDBCluster(i, providers.Cluster{Namespace: "everest", Name: "b", Build: "7.0.37-20", CRVersion: "1.23.1"})
				addPSMDBCluster(i, providers.Cluster{Namespace: "everest", Name: "c", Build: "8.0.35-16", CRVersion: "1.23.1"})
			},
			rules: map[providers.Rule]string{
				providers.RuleBuilds: "no bundle for 7.0.37-20 (everest/b, everest/mig-psmdb), 8.0.35-16 (everest/c)",
			},
			advice: []string{
				"In OpenEverest v1, upgrade everest/b, everest/mig-psmdb from 7.0.37-20 to a build percona-server-mongodb 0.6.1 " +
					"has a bundle for (7.0.43-23), or wait for a release of percona-server-mongodb with a bundle for 7.0.37-20.",
				"Wait for a release of percona-server-mongodb with a bundle for 8.0.35-16, which everest/c runs.",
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
			w := alpha1
			if tt.window != nil {
				w = tt.window
			}
			res := selectFixture(t, inst, providers.Options{Window: w, Floors: readyFloors(), Pins: tt.pins})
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

func addPSMDBCluster(i *providers.Installation, c providers.Cluster) {
	eng := i.Engines[providers.PSMDB]
	eng.Clusters = append(eng.Clusters, c)
	i.Engines[providers.PSMDB] = eng
}

func TestSelectPins(t *testing.T) {
	t.Parallel()

	t.Run("below the floor", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, v117(), providers.Options{
			Window: alpha1,
			Pins:   map[providers.Extension]string{providers.PSMDB: "0.6.0", providers.PXC: "0.5.1"},
		})

		psmdb := selection(t, res, providers.PSMDB)
		require.NotNil(t, psmdb.Chosen)
		assert.Equal(t, "0.6.0", psmdb.Chosen.Version)
		assert.Equal(t, "0.6.0", psmdb.Pin)
		assert.True(t, psmdb.BelowFloor)
		assert.Equal(t, "pinned with --provider psmdb=0.6.0", psmdb.Reason)
		assert.Equal(t, []string{
			"percona-server-mongodb 0.6.0 is pinned below the adoption-ready floor: older than 0.6.1, the first release " +
				"adoption works with; adoption may fail or change the clusters",
		}, psmdb.Warnings,
		)

		pxc := selection(t, res, providers.PXC)
		require.NotNil(t, pxc.Chosen)
		assert.Equal(t, "0.5.1", pxc.Chosen.Version)
		assert.Equal(t, []string{
			"percona-xtradb-cluster 0.5.1 is pinned below the adoption-ready floor: no release is adoption-ready yet; " +
				"adoption may fail or change the clusters",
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

		res := selectFixture(t, v117(), providers.Options{
			Window: alpha1,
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
			Window: alpha1,
			Pins:   map[providers.Extension]string{providers.PSMDB: "9.9.9"},
		})
		psmdb := selection(t, res, providers.PSMDB)
		assert.Nil(t, psmdb.Chosen)
		assert.Empty(t, psmdb.Candidates)
		assert.Equal(t, "the pinned release 9.9.9 is not in the index", psmdb.Reason)
		assert.Equal(t, []string{
			"Pin a release the index lists: 0.8.0-rc.1, 0.7.0, 0.6.1, 0.6.0, 0.5.0, 0.4.1, 0.4.0, 0.3.0, 0.2.0.",
		}, psmdb.Advice,
		)
	})

	t.Run("an engine nothing uses", func(t *testing.T) {
		t.Parallel()

		inst := v117()
		delete(inst.Engines, providers.PostgreSQL)
		res := selectFixture(t, inst, providers.Options{
			Window: alpha1,
			Pins:   map[providers.Extension]string{providers.PostgreSQL: "0.7.3"},
		})
		assert.Len(t, res.Selections, 2)
		assert.Equal(t, map[providers.Extension]string{providers.PostgreSQL: "0.7.3"}, res.UnusedPins)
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

	t.Run("no adoption-ready release yet", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, monitored, providers.Options{Window: alpha1})
		pmm := selection(t, res, providers.PMM)
		assert.Nil(t, pmm.Chosen)
		assert.Empty(t, pmm.ProviderName)
		assert.Equal(t, map[providers.Rule]string{
			providers.RuleContract: "does not declare the OpenEverest it was built for: it predates contract stamping",
			providers.RuleFloor:    "no release is adoption-ready yet",
		}, rejections(pmm.Candidates[0]),
		)
		assert.Equal(t, "Wait for a release of monitoring-pmm built for OpenEverest 2.0.0-alpha.1: its releases predate "+
			"contract stamping, so none declares the OpenEverest it runs on.", pmm.Advice[0],
		)
		assert.Contains(t, strings.Join(pmm.Advice, " "), "https://github.com/openeverest/openeverest/issues/3915")
	})

	t.Run("rules 1 and 5 only", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		stamp(idx, "monitoring-pmm", "2.0.0-alpha.1")
		inst := providers.Installation{V1Version: "1.17.1", Engines: map[providers.Extension]providers.Engine{
			providers.PXC: monitored.Engines[providers.PXC],
		}}
		res, err := providers.Select(t.Context(), inst, idx, noCharts{}, providers.Options{
			Window: alpha1,
			Floors: readyFloors(),
			Pins:   map[providers.Extension]string{providers.PXC: "0.5.1"},
		})
		require.NoError(t, err)
		pxc := selection(t, res, providers.PXC)
		assert.Equal(t, "registry unreachable", pxc.Error, "a provider's chart is read")
		pmm := selection(t, res, providers.PMM)
		require.NotNil(t, pmm.Chosen, "monitoring-pmm's chart is not read")
		assert.Equal(t, "0.1.0", pmm.Chosen.Version)
		assert.Equal(t, "oci://ghcr.io/openeverest/charts/monitoring-pmm", pmm.Chosen.Chart)
	})
}

func TestSelectChartError(t *testing.T) {
	t.Parallel()

	res, err := providers.Select(t.Context(), v117(), loadIndex(t), noCharts{}, providers.Options{Window: alpha1})
	require.NoError(t, err)
	require.EqualError(t, res.Errors(), "choose a release of percona-server-mongodb: registry unreachable")

	psmdb := selection(t, res, providers.PSMDB)
	assert.Nil(t, psmdb.Chosen)
	assert.Equal(t, "percona-server-mongodb 0.6.1 could not be checked", psmdb.Reason)
	assert.Equal(t, "registry unreachable", psmdb.Error)
	assert.Len(t, psmdb.Candidates, 1, "the release that failed is not a candidate")
}

// stamp sets the contractVersion of every release of an entry; "" removes it.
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

func TestSelectWithTodaysIndex(t *testing.T) {
	t.Parallel()

	idx := loadIndex(t)
	stamp(idx, "", "")
	res, err := providers.Select(t.Context(), v117(), idx, noCharts{}, providers.Options{Window: alpha1, Floors: readyFloors()})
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
			"Wait for a release of " + s.Entry + " built for OpenEverest 2.0.0-alpha.1: its releases predate contract " +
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
		Window: window("2.0.0-alpha.1", "2.0.0-alpha.1.next"),
	})
	require.NoError(t, err)
	assert.Contains(t, selection(t, res, providers.PSMDB).Advice,
		"Wait for a release of percona-server-mongodb built for the OpenEverest this tool installs: its releases "+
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
	setCRVersion(&inst, providers.PSMDB, "1.20.0")
	setBuild(&inst, providers.PSMDB, "7.0.37-20")
	addPSMDBCluster(&inst, providers.Cluster{Namespace: "everest", Name: "b", Build: "7.0.43-23", CRVersion: "1.24.0"})
	addPSMDBCluster(&inst, providers.Cluster{Namespace: "everest", Name: "c", Build: "8.0.35-16", CRVersion: "1.23.1"})
	res := selectFixture(t, inst, providers.Options{Window: alpha1, Floors: readyFloors()})

	psmdb := selection(t, res, providers.PSMDB)
	assert.Equal(t, "0.6.1", psmdb.Basis)
	assert.Equal(t, []providers.ClusterProblem{
		{
			Namespace: "everest", Name: "b", Rule: providers.RuleCRVersion,
			Reason: "Its crVersion, 1.24.0, is newer than the PSMDB operator 1.23.1 that percona-server-mongodb 0.6.1 bundles.",
			Remedy: "Wait for a release of percona-server-mongodb whose PSMDB operator manages crVersion 1.24.",
		},
		{
			Namespace: "everest", Name: "c", Rule: providers.RuleBuilds,
			Reason: "percona-server-mongodb 0.6.1 has no bundle for its engine build, 8.0.35-16.",
			Remedy: "Wait for a release of percona-server-mongodb with a bundle for 8.0.35-16.",
		},
		{
			Namespace: "everest", Name: "mig-psmdb", Rule: providers.RuleCRVersion,
			Reason: "Its crVersion, 1.20.0, is older than the crVersions the PSMDB operator 1.23.1 that " +
				"percona-server-mongodb 0.6.1 bundles manages: 1.21, 1.22, 1.23.",
			Remedy: "In OpenEverest v1, upgrade its CRD version, in the settings of its namespace.",
		},
		{
			Namespace: "everest", Name: "mig-psmdb", Rule: providers.RuleBuilds,
			Reason: "percona-server-mongodb 0.6.1 has no bundle for its engine build, 7.0.37-20.",
			Remedy: "In OpenEverest v1, upgrade it to a build percona-server-mongodb 0.6.1 has a bundle for (7.0.43-23), " +
				"or wait for a release of percona-server-mongodb with a bundle for 7.0.37-20.",
		},
	}, psmdb.Clusters,
	)

	t.Run("none without a basis", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, inst, providers.Options{Window: alpha1})
		pxc := selection(t, res, providers.PXC)
		assert.Empty(t, pxc.Basis, "every PXC release is below the floor")
		assert.Empty(t, pxc.Clusters)
	})

	t.Run("none for a chosen release", func(t *testing.T) {
		t.Parallel()

		res := selectFixture(t, v117(), providers.Options{Window: alpha1})
		psmdb := selection(t, res, providers.PSMDB)
		require.NotNil(t, psmdb.Chosen)
		assert.Empty(t, psmdb.Basis)
		assert.Empty(t, psmdb.Clusters)
	})
}

func TestResultIsJSON(t *testing.T) {
	t.Parallel()

	monitored := v117()
	monitored.Engines[providers.PSMDB].Clusters[0].Monitored = true
	res := selectFixture(t, monitored, providers.Options{Window: alpha1})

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
	assert.Equal(t, map[string]any{
		"version":         "0.6.1",
		"chart":           psmdbRef,
		"digest":          "sha256:633e6333b4a78b603461642f913075ca858474eea5abb9270f8869fcddb488eb",
		"contractVersion": "2.0.0-alpha.1",
		"operatorVersion": "1.23.1",
	}, psmdb["chosen"],
	)
}

func TestCoreWindow(t *testing.T) {
	t.Parallel()

	assert.Equal(t, contract.Window{Min: contract.MinVersion, Current: contract.Version}, providers.CoreWindow())

	res := selectFixture(t, providers.Installation{}, providers.Options{})
	assert.Equal(t, providers.ContractWindow{Min: contract.MinVersion, Current: contract.Version}, res.Contract)
}

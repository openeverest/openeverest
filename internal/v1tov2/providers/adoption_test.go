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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

const brokenIssue = "https://github.com/openeverest/provider-percona-server-mongodb/issues/999"

// setAdoption sets the adoption field of the release version of entry.
func setAdoption(idx *providers.Index, entry, version string, a *providers.Adoption) {
	for i := range idx.Extensions {
		e := &idx.Extensions[i]
		if e.Name != entry || e.Artifacts.Chart == nil {
			continue
		}
		for name, ch := range e.Artifacts.Chart.Channels {
			for j := range ch.Releases {
				if ch.Releases[j].Version == version {
					ch.Releases[j].Adoption = a
				}
			}
			e.Artifacts.Chart.Channels[name] = ch
		}
	}
}

// addRelease adds r to the stable channel of entry, as its newest release.
func addRelease(idx *providers.Index, entry string, r providers.IndexRelease) {
	for i := range idx.Extensions {
		e := &idx.Extensions[i]
		if e.Name != entry || e.Artifacts.Chart == nil {
			continue
		}
		ch := e.Artifacts.Chart.Channels["stable"]
		ch.Version = r.Version
		ch.Releases = append([]providers.IndexRelease{r}, ch.Releases...)
		e.Artifacts.Chart.Channels["stable"] = ch
	}
}

// renamedCharts serves the chart of release to as release from, so that a
// test can add a release the fixtures have no chart of.
type renamedCharts struct {
	providers.ChartSource

	from, to string
}

func (c renamedCharts) Chart(ctx context.Context, ref, version, digest string) (*chart.Chart, error) {
	if version != c.from {
		return c.ChartSource.Chart(ctx, ref, version, digest)
	}
	ch, err := c.ChartSource.Chart(ctx, ref, c.to, digest)
	if err != nil {
		return nil, err
	}
	ch.Metadata.Version = c.from
	return ch, nil
}

func broken(reason, issue string) *providers.Adoption {
	return &providers.Adoption{Status: providers.AdoptionStatusBroken, Reason: reason, Issue: issue}
}

// TestSelectPostgreSQLSchema holds back provider-percona-postgresql 0.8.0,
// whose adoption creates a postgres schema that shadows public
// (provider-percona-postgresql#152), lets a pin of it through with a
// warning, and takes 0.8.1, the first release with the fix, over.
func TestSelectPostgreSQLSchema(t *testing.T) {
	t.Parallel()

	defaults := providers.Options{Window: alpha2, Floors: providers.DefaultFloors()}
	res := selectFixture(t, v117(), defaults)
	pg := selection(t, res, providers.PostgreSQL)
	require.Nil(t, pg.Chosen)
	assert.Equal(t, "no release meets every rule", pg.Reason)
	assert.Equal(t, "0.8.1", pg.Floor.Version)
	assert.Empty(t, pg.Floor.Needs)
	assert.Equal(t, map[providers.Rule]string{
		providers.RuleFloor: "older than 0.8.1, the first release adoption works with",
	}, rejections(pg.Candidates[0]),
	)
	assert.Equal(t, []string{
		"Wait for a release of provider-percona-postgresql at 0.8.1 or later, the first release adoption works with.",
		"To migrate anyway with a release that isn't adoption-ready, pin it: provider-percona-postgresql 0.8.0 is the newest " +
			"that runs on OpenEverest 2.0.0-alpha.2 (--provider postgresql=0.8.0). Adoption may fail or change the clusters.",
	}, pg.Advice,
	)

	t.Run("0.8.1 takes it over", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		addRelease(idx, "percona-postgresql", providers.IndexRelease{Version: "0.8.1", ContractVersion: "2.0.0-alpha.2"})
		charts := renamedCharts{ChartSource: providers.DirCharts{Dir: chartsFixture}, from: "0.8.1", to: "0.8.0"}
		res, err := providers.Select(t.Context(), v117(), idx, charts, atSkewZero(defaults))
		require.NoError(t, err)
		pg := selection(t, res, providers.PostgreSQL)
		require.NotNil(t, pg.Chosen, pg.Reason)
		assert.Equal(t, "0.8.1", pg.Chosen.Version)
		assert.False(t, pg.BelowFloor)
		assert.Empty(t, pg.Warnings)
	})

	t.Run("a pin bypasses it", func(t *testing.T) {
		t.Parallel()

		opts := defaults
		opts.Pins = map[providers.Extension]string{providers.PostgreSQL: "0.8.0"}
		pg := selection(t, selectFixture(t, v117(), opts), providers.PostgreSQL)
		require.NotNil(t, pg.Chosen)
		assert.Equal(t, "0.8.0", pg.Chosen.Version)
		assert.True(t, pg.BelowFloor)
		require.Len(t, pg.Warnings, 1)
		assert.Contains(t, pg.Warnings[0], "provider-percona-postgresql 0.8.0 is pinned below the adoption-ready floor")
		assert.Contains(t, pg.Warnings[0], "older than 0.8.1")
		assert.Contains(t, pg.Floor.PinRisk, "DROP SCHEMA postgres", "says how to undo what 0.8.0 does")
	})

	t.Run("no pin is advised for a release the index marks broken", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		setAdoption(idx, "percona-postgresql", "0.8.0", broken("", ""))
		pg := selection(t, selectIndex(t, idx, v117(), defaults), providers.PostgreSQL)
		require.Nil(t, pg.Chosen)
		for _, a := range pg.Advice {
			assert.NotContains(t, a, "--provider postgresql=", "0.8.0, the only release on the core, can't be pinned")
		}
	})
}

// TestSelectAdoptionStatus never chooses a release the index marks broken
// for adoption, pinned or not, and says why.
func TestSelectAdoptionStatus(t *testing.T) {
	t.Parallel()

	t.Run("the only release that qualifies", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		setAdoption(idx, "percona-xtradb-cluster", "0.6.0", broken("Rolls every pxc pod on adoption", brokenIssue))
		pxc := selection(t, selectIndex(t, idx, v117(), providers.Options{Window: alpha2}), providers.PXC)
		require.Nil(t, pxc.Chosen)
		reason := "the Plugin Hub index marks it broken for adoption: Rolls every pxc pod on adoption (" + brokenIssue + ")"
		assert.Equal(t, map[providers.Rule]string{providers.RuleAdoptionStatus: reason}, rejections(pxc.Candidates[0]))
		assert.Empty(t, pxc.Candidates[0].OperatorVersion, "no chart is read for a broken release")
		assert.Empty(t, pxc.Basis)
		assert.Equal(t, []string{
			"provider-percona-xtradb-cluster 0.6.0 can't be used: " + reason + ". Wait for a release of " +
				"provider-percona-xtradb-cluster that fixes it; no flag overrides this.",
		}, pxc.Advice, "no advice to pin a release below the floor: every other release is older and unstamped",
		)
	})

	t.Run("a pin doesn't bypass it", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		setAdoption(idx, "percona-xtradb-cluster", "0.6.0", broken("", ""))
		opts := providers.Options{Window: alpha2, Pins: map[providers.Extension]string{providers.PXC: "0.6.0"}}
		pxc := selection(t, selectIndex(t, idx, v117(), opts), providers.PXC)
		require.Nil(t, pxc.Chosen)
		assert.Equal(t, "the pinned release does not meet every rule", pxc.Reason)
		assert.Equal(t, map[providers.Rule]string{
			providers.RuleAdoptionStatus: "the Plugin Hub index marks it broken for adoption",
		}, rejections(pxc.Candidates[0]),
		)
		assert.Contains(t, pxc.Advice, "Or pin another release of provider-percona-xtradb-cluster, or drop --provider pxc to let the tool choose.")
	})

	t.Run("an older release qualifies", func(t *testing.T) {
		t.Parallel()

		idx := loadStamped(t, "percona-server-mongodb", "2.0.0-alpha.2", "0.6.1")
		setAdoption(idx, "percona-server-mongodb", "0.7.0", broken("Rolls every mongod pod on adoption", brokenIssue))
		floors := ruleFloors()
		floors[providers.PSMDB] = providers.Floor{Version: "0.6.1"}
		opts := providers.Options{Window: alpha2, Floors: floors, OperatorMinorSkew: plusOne()}
		psmdb := selection(t, selectIndex(t, idx, v117(), opts), providers.PSMDB)
		require.NotNil(t, psmdb.Chosen)
		assert.Equal(t, "0.6.1", psmdb.Chosen.Version, "0.7.0 would qualify with one operator minor of skew")
		assert.Equal(t, "the newest release that meets every rule; 2 newer releases don't; provider-percona-server-mongodb 0.7.0 "+
			"can't be used: the Plugin Hub index marks it broken for adoption: Rolls every mongod pod on adoption ("+brokenIssue+")",
			psmdb.Reason,
		)
	})

	t.Run("an older release qualifies, a newer one has a status the tool doesn't know", func(t *testing.T) {
		t.Parallel()

		idx := loadStamped(t, "percona-server-mongodb", "2.0.0-alpha.2", "0.6.1")
		setAdoption(idx, "percona-server-mongodb", "0.7.0", &providers.Adoption{Status: "risky", Reason: "slow"})
		floors := ruleFloors()
		floors[providers.PSMDB] = providers.Floor{Version: "0.6.1"}
		opts := providers.Options{Window: alpha2, Floors: floors, OperatorMinorSkew: plusOne()}
		psmdb := selection(t, selectIndex(t, idx, v117(), opts), providers.PSMDB)
		require.NotNil(t, psmdb.Chosen)
		assert.Equal(t, "0.6.1", psmdb.Chosen.Version)
		assert.Equal(t, "the newest release that meets every rule; 2 newer releases don't; provider-percona-server-mongodb 0.7.0 "+
			`isn't chosen: the Plugin Hub index gives it the adoption status "risky", which this version of the tool `+
			"doesn't know, so the tool uses it only when pinned: slow",
			psmdb.Reason, "a pin may use it",
		)
	})

	t.Run("a status the tool doesn't know", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		setAdoption(idx, "percona-xtradb-cluster", "0.6.0", &providers.Adoption{Status: "risky", Reason: "slow"})
		pxc := selection(t, selectIndex(t, idx, v117(), providers.Options{Window: alpha2}), providers.PXC)
		require.Nil(t, pxc.Chosen, "never chosen by the tool itself")
		reason := `the Plugin Hub index gives it the adoption status "risky", which this version of the tool doesn't know, ` +
			"so the tool uses it only when pinned: slow"
		assert.Equal(t, map[providers.Rule]string{providers.RuleAdoptionStatus: reason}, rejections(pxc.Candidates[0]))
		assert.Contains(t, pxc.Advice, "provider-percona-xtradb-cluster 0.6.0 isn't chosen: "+reason+". To use it anyway, pin it "+
			"with --provider pxc=0.6.0; or wait for a version of this tool that knows the status.",
		)

		opts := providers.Options{Window: alpha2, Pins: map[providers.Extension]string{providers.PXC: "0.6.0"}}
		pinned := selection(t, selectIndex(t, idx, v117(), opts), providers.PXC)
		require.NotNil(t, pinned.Chosen, "a pin uses it")
		assert.Equal(t, "0.6.0", pinned.Chosen.Version)
		assert.Equal(t, "risky", pinned.AdoptionStatus)
		assert.False(t, pinned.BelowFloor)
		assert.Equal(t, []string{
			`provider-percona-xtradb-cluster 0.6.0 is pinned although the Plugin Hub index gives it the adoption status "risky", ` +
				"which this version of the tool doesn't know; adoption may fail or change the clusters",
		}, pinned.Warnings,
		)
	})

	t.Run("ok", func(t *testing.T) {
		t.Parallel()

		idx := loadIndex(t)
		setAdoption(idx, "percona-xtradb-cluster", "0.6.0", &providers.Adoption{Status: providers.AdoptionStatusOK})
		pxc := selection(t, selectIndex(t, idx, v117(), providers.Options{Window: alpha2}), providers.PXC)
		require.NotNil(t, pxc.Chosen)
		assert.Equal(t, "0.6.0", pxc.Chosen.Version)
		assert.Empty(t, pxc.Warnings)
	})
}

func TestParseIndexAdoption(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		field   string
		want    *providers.Adoption
		broken  bool
		unknown bool
	}{
		{name: "absent"},
		{name: "null", field: `, "adoption": null`},
		{
			name:   "broken",
			field:  `, "adoption": {"status": "broken", "reason": "Rolls every pod", "issue": "` + brokenIssue + `"}`,
			want:   broken("Rolls every pod", brokenIssue),
			broken: true,
		},
		{
			name:   "with fields the tool doesn't know",
			field:  `, "adoption": {"status": "broken", "since": "2026-12-21", "affects": ["rs"], "reason": "x"}`,
			want:   broken("x", ""),
			broken: true,
		},
		{
			name:   "broken, in another case and with spaces",
			field:  `, "adoption": {"status": " Broken\t"}`,
			want:   broken("", ""),
			broken: true,
		},
		{name: "ok", field: `, "adoption": {"status": "OK "}`, want: &providers.Adoption{Status: providers.AdoptionStatusOK}},
		{
			name:    "a status the tool doesn't know",
			field:   `, "adoption": {"status": "Degraded"}`,
			want:    &providers.Adoption{Status: "degraded"},
			unknown: true,
		},
		{
			name:    "a misspelt status",
			field:   `, "adoption": {"status": "brokn"}`,
			want:    &providers.Adoption{Status: "brokn"},
			unknown: true,
		},
		{name: "true", field: `, "adoption": true`, want: &providers.Adoption{}},
		{
			name:   "false",
			field:  `, "adoption": false`,
			want:   &providers.Adoption{Status: providers.AdoptionStatusBroken, Malformed: true},
			broken: true,
		},
		{
			name:   "no status",
			field:  `, "adoption": {"reason": "x"}`,
			want:   &providers.Adoption{Status: providers.AdoptionStatusBroken, Reason: "x", Malformed: true},
			broken: true,
		},
		{
			name:   "a status that isn't a string",
			field:  `, "adoption": {"status": 1}`,
			want:   &providers.Adoption{Status: providers.AdoptionStatusBroken, Malformed: true},
			broken: true,
		},
		{
			name:   "a string",
			field:  `, "adoption": "broken"`,
			want:   &providers.Adoption{Status: providers.AdoptionStatusBroken, Malformed: true},
			broken: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			idx, err := providers.ParseIndex([]byte(`{
				"apiVersion": "hub.openeverest.io/v1",
				"kind": "ExtensionIndex",
				"extensions": [{"name": "x", "type": "provider", "artifacts": {"chart": {"defaultChannel": "stable",
					"channels": {"stable": {"releases": [{"version": "0.1.0", "unknownField": {"a": 1}`+tt.field+`}]}}}}}]
			}`), "inline",
			)
			require.NoError(t, err)
			r := idx.Extensions[0].Artifacts.Chart.Channels["stable"].Releases[0]
			assert.Equal(t, tt.want, r.Adoption)
			assert.Equal(t, tt.broken, r.Adoption.Broken())
			assert.Equal(t, tt.unknown, r.Adoption.Unknown())
		})
	}

	assert.Equal(t,
		"the Plugin Hub index marks it for adoption in a form this tool can't read, so the tool doesn't use it",
		(&providers.Adoption{Status: providers.AdoptionStatusBroken, Malformed: true}).String(),
	)
}

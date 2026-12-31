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

package providers

import (
	"slices"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestCRVersionWindow(t *testing.T) {
	t.Parallel()

	pg, _ := PostgreSQL.info()
	pxc, _ := PXC.info()
	tests := []struct {
		op         string
		lastMinors map[uint64]uint64
		want       string
	}{
		{op: "1.20.0", lastMinors: pxc.lastMinors, want: "1.18, 1.19, 1.20"},
		{op: "1.23.1", want: "1.21, 1.22, 1.23"},
		{op: "1.1.0", want: "1.0, 1.1"},
		{op: "3.1.1", lastMinors: pg.lastMinors, want: "2.9, 3.0, 3.1"},
		{op: "3.0.0", lastMinors: pg.lastMinors, want: "2.8, 2.9, 3.0"},
		{op: "3.2.0", lastMinors: pg.lastMinors, want: "3.0, 3.1, 3.2"},
		{op: "4.0.0", lastMinors: pg.lastMinors, want: "4.0"},
		{op: "0.0.1", want: "0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.op, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, windowString(crVersionWindow(semver.MustParse(tt.op), tt.lastMinors)))
		})
	}
}

func TestOffering(t *testing.T) {
	t.Parallel()

	releases := DefaultV1Releases()
	tests := []struct {
		name      string
		e         Extension
		installed string
		target    string
		skew      int
		want      v1Offer
		wantOK    bool
	}{
		{name: "on the installed line", e: PSMDB, installed: "1.17.1", target: "1.23.1", want: v1Offer{"1.17", "1.23.1"}, wantOK: true},
		{name: "on a later line", e: PSMDB, installed: "1.16.2", target: "1.23.2", want: v1Offer{"1.17", "1.23.1"}, wantOK: true},
		{name: "the newest patch not above the target", e: PostgreSQL, installed: "1.17.0", target: "3.1.1", want: v1Offer{"1.17", "3.1.0"}, wantOK: true},
		{name: "no earlier line", e: PXC, installed: "1.18.0", target: "1.19.0", want: v1Offer{"1.18", "1.19.0"}, wantOK: true},
		{name: "only below the target", e: PostgreSQL, installed: "1.17.1", target: "3.0.0", want: v1Offer{"1.17", "3.0.0"}, wantOK: true},
		{name: "a line before the installed one", e: PostgreSQL, installed: "1.18.0", target: "3.0.0"},
		{name: "not offered at all", e: PSMDB, installed: "1.17.1", target: "1.24.0"},
		{name: "an unknown installed version", e: PSMDB, installed: "", target: "1.22.0", want: v1Offer{"1.17", "1.22.0"}, wantOK: true},
		{name: "never below the minimum", e: PXC, installed: "1.16.2", target: "1.20.0", want: v1Offer{"1.17", "1.20.0"}, wantOK: true},
		{name: "only below the minimum", e: PSMDB, installed: "1.16.2", target: "1.21.2"},
		{name: "a minor behind, with a skew of 1", e: PSMDB, installed: "1.17.1", target: "1.24.0", skew: 1, want: v1Offer{"1.17", "1.23.1"}, wantOK: true},
		{name: "two minors behind, with a skew of 1", e: PSMDB, installed: "1.17.1", target: "1.25.0", skew: 1},
		{name: "the target's minor first, with a skew of 1", e: PXC, installed: "1.17.1", target: "1.20.0", skew: 1, want: v1Offer{"1.17", "1.20.0"}, wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := offering(releases, tt.e, tt.installed, semver.MustParse(tt.target), tt.skew)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestOperatorTakesOver(t *testing.T) {
	t.Parallel()

	tests := []struct {
		op, v string
		skew  int
		want  bool
	}{
		{op: "1.23.1", v: "1.23.1", want: true},
		{op: "1.23.1", v: "1.23.0", want: true},
		{op: "1.23.0", v: "1.23.1"},
		{op: "1.24.0", v: "1.23.1"},
		{op: "1.24.0", v: "1.23.1", skew: 1, want: true},
		{op: "1.24.0", v: "1.23.2", skew: 1, want: true},
		{op: "1.25.0", v: "1.23.1", skew: 1},
		{op: "1.25.0", v: "1.23.1", skew: 2, want: true},
		{op: "1.22.0", v: "1.23.1", skew: 1},
		{op: "3.0.0", v: "2.9.0", skew: 1},
		{op: "1.24.0", v: "1.23.1", skew: -1},
	}
	for _, tt := range tests {
		got := operatorTakesOver(semver.MustParse(tt.op), semver.MustParse(tt.v), tt.skew)
		assert.Equal(t, tt.want, got, "%s over %s with a skew of %d", tt.op, tt.v, tt.skew)
	}
}

func TestSkewPolicy(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "this version of the tool accepts only a provider whose operator is on the minor v1 runs", skewPolicy(0))
	assert.Equal(t, "this version of the tool accepts a provider whose operator is at most one minor ahead of v1's", skewPolicy(1))
	assert.Equal(t, "this version of the tool accepts a provider whose operator is at most 2 minors ahead of v1's", skewPolicy(2))

	skews := DefaultOperatorMinorSkew()
	for _, e := range Extensions() {
		if e.isEngine() {
			assert.Contains(t, skews, e)
		}
	}
}

func TestDefaultV1Releases(t *testing.T) {
	t.Parallel()

	releases := DefaultV1Releases()
	require.True(t, slices.IsSortedFunc(releases, func(a, b V1Release) int {
		return semver.MustParse(a.Line + ".0").Compare(semver.MustParse(b.Line + ".0"))
	}))
	for _, r := range releases {
		for _, e := range []Extension{PXC, PSMDB, PostgreSQL} {
			versions := r.Operators[e]
			require.NotEmpty(t, versions, "%s %s", r.Line, e)
			for _, v := range versions {
				_, err := semver.Parse(v)
				require.NoError(t, err)
			}
			assert.True(t, slices.IsSortedFunc(versions, compareVersions), "%s %s", r.Line, e)
		}
	}
	assert.Equal(t, "1.17", lineOf("1.17.1"))
	assert.Equal(t, "1.17", lineOf(MinimumV1Version))
	assert.True(t, slices.ContainsFunc(releases, func(r V1Release) bool { return r.Line == lineOf(MinimumV1Version) }),
		"the tool knows what its minimum v1 release offers",
	)
	assert.Equal(t, "dev", lineOf("dev"))
}

func TestDefaultFloors(t *testing.T) {
	t.Parallel()

	floors := DefaultFloors()
	for _, e := range Extensions() {
		f, ok := floors[e]
		require.True(t, ok, e)
		if f.Version == "" {
			assert.NotEmpty(t, f.Needs, "%s: a floor without a release names the fixes it waits for", e)
			continue
		}
		assert.NotEmpty(t, f.Note, "%s: a floor says why it is where it is", e)
		_, err := semver.Parse(f.Version)
		require.NoError(t, err, e)
		assert.Empty(t, f.Needs, e)
	}

	assert.Empty(t, Floor{Version: "0.6.1"}.check(semver.MustParse("0.6.1")))
	assert.Equal(t, "older than 0.6.1, the first release adoption works with", Floor{Version: "0.6.1"}.check(semver.MustParse("0.6.0")))
	assert.Equal(t, "no release is adoption-ready yet", Floor{}.check(semver.MustParse("9.0.0")))
	assert.Equal(t, `the adoption-ready floor "next" is not a SemVer version`, Floor{Version: "next"}.check(semver.MustParse("9.0.0")))

	f := Floor{Needs: []Fix{
		{Issue: "https://example.com/1", Summary: "a fix"},
		{Issue: "https://example.com/2", Summary: "convert it", Tool: true},
		{Issue: "https://example.com/3", Summary: "another fix"},
	}}
	assert.Equal(t, "a fix (https://example.com/1) and another fix (https://example.com/3)", f.needs(false))
	assert.Equal(t, "convert it (https://example.com/2)", f.needs(true))
	assert.Empty(t, Floor{}.needs(true))
	assert.Equal(t, "0.1.2", floors[PMM].Version,
		"monitoring-pmm 0.1.2 is the first release built for OpenEverest v2 (openeverest/monitoring-pmm#27)",
	)
}

func TestOperatorVersion(t *testing.T) {
	t.Parallel()

	operator := func(values map[string]any, appVersion string) *chart.Chart {
		return &chart.Chart{
			Metadata: &chart.Metadata{Name: "psmdb-operator", Version: "1.23.2", AppVersion: appVersion},
			Values:   values,
		}
	}
	provider := func(values map[string]any, alias string, subs ...*chart.Chart) *chart.Chart {
		ch := &chart.Chart{
			Metadata: &chart.Metadata{
				Name:         "provider",
				Dependencies: []*chart.Dependency{{Name: "psmdb-operator", Version: "1.23.2", Alias: alias}},
			},
			Values: values,
		}
		ch.SetDependencies(subs...)
		return ch
	}
	tests := []struct {
		name    string
		chart   *chart.Chart
		want    string
		wantErr string
	}{
		{
			name:  "appVersion, not the chart version",
			chart: provider(nil, "", operator(nil, "1.23.1")),
			want:  "1.23.1",
		},
		{
			name:  "the operator chart's image tag",
			chart: provider(nil, "", operator(map[string]any{"image": map[string]any{"tag": "1.23.0"}}, "1.23.1")),
			want:  "1.23.0",
		},
		{
			name:  "an empty image in the operator chart",
			chart: provider(nil, "", operator(map[string]any{"image": ""}, "1.20.0")),
			want:  "1.20.0",
		},
		{
			name: "the provider's image, under the alias",
			chart: provider(map[string]any{"operator": map[string]any{"image": "percona/psmdb-operator:1.23.3"}}, "operator",
				operator(map[string]any{"image": map[string]any{"tag": "1.23.1"}}, "1.23.1"),
			),
			want: "1.23.3",
		},
		{
			name: "the provider's image tag, under the chart name",
			chart: provider(map[string]any{"psmdb-operator": map[string]any{"image": map[string]any{"tag": "1.23.4"}}}, "",
				operator(nil, "1.23.1"),
			),
			want: "1.23.4",
		},
		{
			name:    "declared but not bundled",
			chart:   provider(nil, ""),
			wantErr: "the chart declares the psmdb-operator chart but does not bundle it",
		},
		{
			name:    "not bundled",
			chart:   &chart.Chart{Metadata: &chart.Metadata{Name: "provider"}},
			wantErr: "the chart bundles no psmdb-operator chart",
		},
		{
			name:    "no appVersion",
			chart:   provider(nil, "", operator(nil, "")),
			wantErr: "the psmdb-operator chart has no appVersion",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := operatorVersion(tt.chart, "psmdb-operator")
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestImageTag(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		in   any
		want string
	}{
		"reference":                  {in: "percona/percona-xtradb-cluster-operator:1.20.0", want: "1.20.0"},
		"reference with a digest":    {in: "percona/op:1.20.0@sha256:abc", want: "1.20.0"},
		"registry port without tag":  {in: "registry:5000/percona/op", want: ""},
		"registry port and tag":      {in: "registry:5000/percona/op:1.2.3", want: "1.2.3"},
		"empty":                      {in: "", want: ""},
		"map":                        {in: map[string]any{"repository": "percona/op", "tag": "1.23.1"}, want: "1.23.1"},
		"map without a tag":          {in: map[string]any{"repository": "percona/op"}, want: ""},
		"something else":             {in: 3, want: ""},
		"nothing":                    {in: nil, want: ""},
		"map with a non-string tag":  {in: map[string]any{"tag": 1.23}, want: ""},
		"reference without anything": {in: "op", want: ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, imageTag(tt.in))
		})
	}
}

func TestEngineBuilds(t *testing.T) {
	t.Parallel()

	spec := func(data string) *chart.Chart {
		return &chart.Chart{Files: []*chart.File{{Name: providerSpecFile, Data: []byte(data)}}}
	}

	builds, err := engineBuilds(spec(`
spec:
  versions:
    - name: 14.24-1
      components: {engine: 14.24-1, proxy: 1.26.1-2}
    - name: 14.24-1
      components: {engine: 14.24-1, proxy: 1.26.1-2}
    - name: 14.24-1-old-proxy
      components: {engine: 14.24-1, proxy: 1.25.2-6}
    - name: no-engine
      components: {proxy: 1.26.1-2}
`), "engine",
	)
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"14.24-1": {"14.24-1", "14.24-1-old-proxy"}}, builds)

	_, err = engineBuilds(spec(`spec: {versions: []}`), "engine")
	require.EqualError(t, err, "the version catalog has no bundles")

	_, err = engineBuilds(spec(`spec: [`), "engine")
	require.ErrorContains(t, err, "parse generated/provider-spec.yaml")

	_, err = engineBuilds(&chart.Chart{}, "engine")
	require.EqualError(t, err, "the chart ships no version catalog (generated/provider-spec.yaml)")
}

func TestCompareVersions(t *testing.T) {
	t.Parallel()

	sorted := []string{"", "5.7.44-31.65", "8.0.42-33.1", "8.0.44-35.1", "14.20-2", "14.20.1-1", "14.22-1", "17.11.1-1", "17.11.1-3", "17.12.1-2"}
	shuffled := slices.Clone(sorted)
	slices.Reverse(shuffled)
	slices.SortFunc(shuffled, compareVersions)
	assert.Equal(t, sorted, shuffled)

	assert.Equal(t, "8.0", seriesOf("8.0.42-33.1", 2))
	assert.Equal(t, "17", seriesOf("17.11.1-3", 1))
	assert.Equal(t, "14", seriesOf("14", 2))
}

func TestReleasesNewestFirst(t *testing.T) {
	t.Parallel()

	e := IndexExtension{Artifacts: IndexArtifacts{Chart: &IndexChart{
		DefaultChannel: "stable",
		Channels: map[string]IndexChannel{
			"stable": {Ref: "oci://r/stable", Releases: []IndexRelease{
				{Version: "0.5.0"}, {Version: "0.10.0"}, {Version: "latest"}, {Version: "0.9.1"},
			}},
			"edge": {Ref: "oci://r/edge", Releases: []IndexRelease{{Version: "0.11.0-rc.1"}, {Version: "0.10.0"}}},
		},
	}}}

	names := func(rs []release) []string {
		out := make([]string, 0, len(rs))
		for _, r := range rs {
			out = append(out, r.channel+":"+r.Version)
		}
		return out
	}
	assert.Equal(t, []string{"stable:0.10.0", "stable:0.9.1", "stable:0.5.0"}, names(e.releases(false)))
	assert.Equal(t, []string{"edge:0.11.0-rc.1", "stable:0.10.0", "edge:0.10.0", "stable:0.9.1", "stable:0.5.0"},
		names(e.releases(true)),
	)
	assert.Empty(t, IndexExtension{}.releases(true))
}

func TestResourceMinimums(t *testing.T) {
	t.Parallel()

	m, ok := ResourceMinimums(PSMDB, "0.6.1")
	require.True(t, ok)
	assert.Equal(t, "600m", m.CPU.String())
	assert.Equal(t, "512Mi", m.Memory.String())
	assert.Equal(t, "1Gi", m.Storage.String())

	// provider-percona-server-mongodb#188 admits what v1 accepted, and #222
	// makes the limits optional.
	for v, optional := range map[string]bool{"0.6.2": false, "0.7.0": false, "0.7.3": false, "0.8.0": true, "0.8.1": true} {
		m, ok = ResourceMinimums(PSMDB, v)
		require.True(t, ok, v)
		assert.Equal(t, "600m", m.CPU.String(), v)
		assert.Equal(t, "512M", m.Memory.String(), v)
		assert.Equal(t, "1G", m.Storage.String(), v)
		assert.Equal(t, optional, m.LimitsOptional, v)
	}

	_, ok = ResourceMinimums(PXC, "0.5.1")
	assert.False(t, ok)
	_, ok = ResourceMinimums(PostgreSQL, "0.7.3")
	assert.False(t, ok)
	m, ok = ResourceMinimums(PSMDB, "latest")
	assert.True(t, ok, "a version that isn't SemVer gets the latest release's, as Admit does")
	assert.Equal(t, "600m", m.CPU.String())
	assert.True(t, m.LimitsOptional)
}

func TestMinimumRefusalsWithOptionalLimits(t *testing.T) {
	t.Parallel()

	q := func(s string) *resource.Quantity {
		v := resource.MustParse(s)
		return &v
	}
	required := Minimums{CPU: resource.MustParse("600m"), Memory: resource.MustParse("512M")}
	optional := required
	optional.LimitsOptional = true

	assert.Equal(t, []Refusal{{Rule: AdmitCPU, Want: "600m"}, {Rule: AdmitMemory, Want: "512M"}}, minimumRefusals(required, Shape{}))
	assert.Empty(t, minimumRefusals(optional, Shape{}), "no limits, which the release admits")
	assert.Empty(t, minimumRefusals(optional, Shape{CPU: q("0"), Memory: q("0")}), "a zero limit is no limit")
	assert.Equal(t, []Refusal{{Rule: AdmitMemory, Want: "512M"}}, minimumRefusals(optional, Shape{Memory: q("256M")}),
		"a limit that is set is still checked",
	)
}

func TestClusterProblemsOfUnknownValues(t *testing.T) {
	t.Parallel()

	info, _ := PSMDB.info()
	op := semver.MustParse("1.23.1")
	reason, remedy := crVersionProblem(info, Cluster{CRVersion: "next"}, op, "r 1")
	assert.Equal(t, `Its crVersion, "next", isn't a version.`, reason)
	assert.NotEmpty(t, remedy)
	reason, remedy = crVersionProblem(info, Cluster{}, op, "r 1")
	assert.Equal(t, "Its crVersion isn't set, so it can't be checked against the PSMDB operator 1.23.1 that r 1 bundles.", reason)
	assert.Equal(t, "Wait until the PSMDB operator has set it.", remedy)
	reason, remedy = buildProblem(info, Cluster{}, map[string][]string{"7.0.43-23": {"7.0.43"}}, "r 1")
	assert.Equal(t, "Its engine build isn't known.", reason)
	assert.NotEmpty(t, remedy)
}

func TestScheduling(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		extension  Extension
		before, ga string
		want       Scheduling
	}{
		{PSMDB, "0.7.3", "0.8.0", Scheduling{OwnDefault: true, FillsSelectors: true}},
		{PXC, "0.6.3", "0.7.0", Scheduling{OwnDefault: true}},
	} {
		e := tc.extension
		assert.Equal(t, Scheduling{}, SchedulingAt(e, tc.before), "%s %s: the operator's anti-affinity", e, tc.before)
		assert.Equal(t, tc.want, SchedulingAt(e, tc.ga), "%s %s", e, tc.ga)
		assert.Equal(t, tc.want, SchedulingAt(e, "v"+tc.ga), "%s v%s", e, tc.ga)
		assert.Equal(t, tc.want, SchedulingAt(e, "99.0.0"), "%s: a later release", e)
		assert.Equal(t, tc.want, SchedulingAt(e, ""), "%s: a version that isn't SemVer gets the latest release's", e)
	}
	for _, version := range []string{"0.9.0", "0.10.0", ""} {
		assert.Equal(t, Scheduling{}, SchedulingAt(PostgreSQL, version), "PostgreSQL %s leaves placement to the operator", version)
	}
	assert.Equal(t, Scheduling{}, SchedulingAt(PMM, "1.0.0"))
}

func TestResourceRules(t *testing.T) {
	t.Parallel()

	both := ResourceRules{MemoryLimit: true, RequestsWithinLimits: true}
	for _, tc := range []struct {
		extension  Extension
		before, ga string
	}{
		{PSMDB, "0.7.3", "0.8.0"},
		{PXC, "0.6.3", "0.7.0"},
		{PostgreSQL, "0.9.0", "0.10.0"},
	} {
		e := tc.extension
		assert.Equal(t, ResourceRules{}, ResourceRulesAt(e, tc.before), "%s %s", e, tc.before)
		assert.Equal(t, both, ResourceRulesAt(e, tc.ga), "%s %s", e, tc.ga)
		assert.Equal(t, both, ResourceRulesAt(e, "v"+tc.ga), "%s v%s", e, tc.ga)
		assert.Equal(t, both, ResourceRulesAt(e, ""), "%s: a version that isn't SemVer gets the latest release's", e)
	}
	assert.Equal(t, ResourceRules{}, ResourceRulesAt(PMM, "1.0.0"))

	list := func(cpu, memory string) corev1.ResourceList {
		out := corev1.ResourceList{}
		if cpu != "" {
			out[corev1.ResourceCPU] = resource.MustParse(cpu)
		}
		if memory != "" {
			out[corev1.ResourceMemory] = resource.MustParse(memory)
		}
		return out
	}
	components := []ComponentResources{
		{Name: "engine", DataBearing: true, Resources: &corev1.ResourceRequirements{Requests: list("1", "2G")}},
		{Name: "configServer", DataBearing: true, Resources: &corev1.ResourceRequirements{}},
		{Name: "proxy", Resources: &corev1.ResourceRequirements{Requests: list("", "1G")}},
		{Name: "backupAgent", Resources: &corev1.ResourceRequirements{Limits: list("300m", "1G"), Requests: list("500m", "2G")}},
		{Name: "hidden", DataBearing: true, Resources: &corev1.ResourceRequirements{Limits: list("1", "")}},
	}
	want := []ResourceRefusal{
		{Rule: AdmitMemoryLimit, Component: "engine"},
		{Rule: AdmitRequestWithinLimit, Component: "backupAgent", Resource: corev1.ResourceCPU},
		{Rule: AdmitRequestWithinLimit, Component: "backupAgent", Resource: corev1.ResourceMemory},
		{Rule: AdmitMemoryLimit, Component: "hidden"},
	}
	assert.Equal(t, want, ResourceRules{MemoryLimit: true, RequestsWithinLimits: true}.Refusals(components),
		"{} and a proxy without a memory limit are admitted",
	)
	assert.Empty(t, ResourceRules{}.Refusals(components))
}

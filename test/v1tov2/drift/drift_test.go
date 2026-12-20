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

//go:build drift

// Package drift checks, against the live v1 releases and Plugin Hub index,
// that the newest v1 release can still be upgraded: that the tool knows the
// newest v1 line, and that the operator each engine's newest provider
// release bundles is within the skew the tool allows of the operator that v1
// line installs. It runs the tool's own selection, so the rules aren't
// written twice.
//
// Run it with `make test-v1-to-v2-drift`. It needs the network: GitHub's
// API (GITHUB_TOKEN raises the rate limit), the Hub index and the provider
// charts.
package drift_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/blang/semver/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// allowedMinorSkew is how many operator minors a provider release may be
// ahead of v1, per engine: 0 means the same minor, at the same patch or
// later. It follows the tool's policy (D1 allows one for PSMDB once its e2e
// lane is green); keep the two in step.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var allowedMinorSkew = map[providers.Extension]uint64{}

// engines are the extensions with an operator to compare.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var engines = []providers.Extension{providers.PXC, providers.PSMDB, providers.PostgreSQL}

func TestToolKnowsNewestV1Line(t *testing.T) {
	t.Parallel()
	newest, err := newestV1Release(t.Context())
	require.NoError(t, err)
	line := fmt.Sprintf("%d.%d", newest.Major, newest.Minor)
	lines := make([]string, 0, len(providers.DefaultV1Releases()))
	for _, r := range providers.DefaultV1Releases() {
		lines = append(lines, r.Line)
	}
	assert.Contains(t, lines, line,
		"v%s is released, but the tool's table of v1 releases (providers.DefaultV1Releases) doesn't know the %s line, so it can't advise upgrading to it",
		newest, line,
	)
}

func TestNewestV1OperatorsMatchProviders(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	t.Cleanup(cancel)
	v1 := newestTableLine()
	t.Logf("v1 %s, from the tool's table; target core contract window %s..%s",
		v1.Line, providers.CoreWindow().Min, providers.CoreWindow().Current,
	)
	idx, err := providers.LoadIndex(ctx, os.Getenv("E2E_INDEX"), nil)
	require.NoError(t, err)
	charts, err := providers.NewOCICharts()
	require.NoError(t, err)

	inst := providers.Installation{V1Version: v1.Line + ".0", Engines: map[providers.Extension]providers.Engine{}}
	v1Ops := map[providers.Extension]semver.Version{}
	for _, e := range engines {
		op := newestVersion(v1.Operators[e])
		v1Ops[e] = op
		inst.Engines[e] = providers.Engine{
			Operators: map[string]string{"drift": op.String()},
			Clusters:  []providers.Cluster{{Namespace: "drift", Name: string(e), CRVersion: op.String()}},
		}
	}

	// First, the newest release of each engine that runs on the target
	// core; then that release, pinned past the adoption-ready floor, for
	// the operator it bundles.
	res, err := providers.Select(ctx, inst, idx, charts, providers.Options{})
	require.NoError(t, err)
	pins := map[providers.Extension]string{}
	for _, e := range engines {
		if v := newestOnCore(res.Selection(e)); v != "" {
			pins[e] = v
		}
	}
	pinned, err := providers.Select(ctx, inst, idx, charts, providers.Options{Pins: pins})
	require.NoError(t, err)

	for _, e := range engines {
		t.Run(string(e), func(t *testing.T) {
			t.Parallel()
			v, ok := pins[e]
			require.True(t, ok, "no release of %s runs on the target core: %s", e, res.Selection(e).Reason)
			c := candidate(pinned.Selection(e), v)
			require.NotNil(t, c, "%s %s wasn't evaluated", e, v)
			require.NotEmpty(t, c.OperatorVersion, "can't read the operator %s %s bundles: %v", e, v, c.Rejections)
			got, err := semver.Parse(c.OperatorVersion)
			require.NoError(t, err)
			want := v1Ops[e]
			t.Logf("v1 %s installs operator %s; %s %s bundles %s", v1.Line, want, e, v, got)
			assert.NoError(t, checkSkew(e, want, got))
		})
	}
}

// checkSkew reports whether the provider's operator is too far from v1's.
func checkSkew(e providers.Extension, v1, provider semver.Version) error {
	allowed := allowedMinorSkew[e]
	switch {
	case provider.Major != v1.Major:
		return fmt.Errorf("the provider bundles operator %s, another major than v1's %s", provider, v1)
	case provider.Minor < v1.Minor || (provider.Minor == v1.Minor && provider.Patch < v1.Patch):
		return fmt.Errorf("the provider bundles operator %s, older than v1's %s", provider, v1)
	case provider.Minor-v1.Minor > allowed:
		return fmt.Errorf("the provider bundles operator %s, %d minors ahead of v1's %s; the tool allows %d. "+
			"Release v1 with the newer operator, or allow the skew once its e2e lane is green",
			provider, provider.Minor-v1.Minor, v1, allowed,
		)
	}
	return nil
}

// newestOnCore returns the newest release of s that runs on the target
// core, "" when none does.
func newestOnCore(s *providers.Selection) string {
	if s == nil {
		return ""
	}
	if s.Chosen != nil {
		return s.Chosen.Version
	}
	var out []string
	for _, c := range s.Candidates {
		if !slices.ContainsFunc(c.Rejections, func(r providers.Rejection) bool { return r.Rule == providers.RuleContract }) {
			out = append(out, c.Version)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return semver.MustParse(b).Compare(semver.MustParse(a)) })
	if len(out) == 0 {
		return ""
	}
	return out[0]
}

func candidate(s *providers.Selection, version string) *providers.Candidate {
	if s == nil {
		return nil
	}
	for i := range s.Candidates {
		if s.Candidates[i].Version == version {
			return &s.Candidates[i]
		}
	}
	if s.Chosen != nil && s.Chosen.Version == version {
		return &providers.Candidate{Version: version, OperatorVersion: s.Chosen.OperatorVersion}
	}
	return nil
}

func newestTableLine() providers.V1Release {
	rs := providers.DefaultV1Releases()
	return slices.MaxFunc(rs, func(a, b providers.V1Release) int {
		return semver.MustParse(a.Line + ".0").Compare(semver.MustParse(b.Line + ".0"))
	})
}

func newestVersion(vs []string) semver.Version {
	out := make([]semver.Version, 0, len(vs))
	for _, v := range vs {
		out = append(out, semver.MustParse(v))
	}
	return slices.MaxFunc(out, func(a, b semver.Version) int { return a.Compare(b) })
}

// newestV1Release returns the newest v1 release published on GitHub,
// leaving out pre-releases.
func newestV1Release(ctx context.Context) (semver.Version, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/repos/openeverest/openeverest/releases?per_page=100", nil,
	)
	if err != nil {
		return semver.Version{}, fmt.Errorf("list releases: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return semver.Version{}, fmt.Errorf("list releases: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body.
	if resp.StatusCode != http.StatusOK {
		return semver.Version{}, fmt.Errorf("list releases: %s", resp.Status)
	}
	//nolint:tagliatelle // GitHub's names.
	var releases []struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Draft      bool   `json:"draft"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return semver.Version{}, fmt.Errorf("decode releases: %w", err)
	}
	var newest semver.Version
	for _, r := range releases {
		v, err := semver.ParseTolerant(r.TagName)
		if err != nil || r.Prerelease || r.Draft || v.Major != 1 || len(v.Pre) > 0 {
			continue
		}
		newest = maxVersion(newest, v)
	}
	if newest.Major == 0 {
		return newest, fmt.Errorf("no v1 release among %d releases", len(releases))
	}
	return newest, nil
}

func maxVersion(a, b semver.Version) semver.Version {
	if a.LT(b) {
		return b
	}
	return a
}

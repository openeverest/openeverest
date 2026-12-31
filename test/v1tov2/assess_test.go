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

//go:build e2e

package v1tov2_test

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blang/semver/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// wantProviders are the providers that take over each engine.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var wantProviders = map[inventory.Engine]string{
	inventory.EnginePXC:        "provider-percona-xtradb-cluster",
	inventory.EnginePSMDB:      "provider-percona-server-mongodb",
	inventory.EnginePostgreSQL: "provider-percona-postgresql",
}

// wantChosen holds, per engine, the oldest provider release assess may
// choose from the live Plugin Hub index: the first adoption-ready one
// built for OpenEverest 2.0.0-rc.1, the oldest contract the core serves.
// Newer releases may come. An engine missing has no release to choose.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var wantChosen = map[inventory.Engine]string{
	inventory.EnginePXC: "0.7.0",
	// 0.8.0 bundles operator 1.24, a minor ahead of v1's 1.23: switch
	// takes PSMDB over with one operator minor of skew (D1).
	inventory.EnginePSMDB: "0.8.0",
	// Its adoption leaves the postgres user's tables in public, as every
	// release since 0.8.1 does (provider-percona-postgresql#152).
	inventory.EnginePostgreSQL: "0.10.0",
}

// wantPinned holds, per engine, the release planPins pins with --provider
// in the lanes that plan, as providerPins does in those that run the
// whole migration: PostgreSQL's pgProviderVersion.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var wantPinned = map[inventory.Engine]string{
	inventory.EnginePostgreSQL: pgProviderVersion(),
}

// wantBelowFloor holds, per engine, a release a user may pin with
// --provider although it is below the adoption floor, taking the risk the
// ProviderPinBelowFloor warning gives: PostgreSQL 0.8.0, whose adoption
// creates a postgres schema that shadows public. It is held back by the
// tool's floor, not by a mark in the Plugin Hub index, which no pin
// overrides: on pull requests the index is pinned, so this holds; at night
// the live index is read, and the test skips a release it marks.
//
// Every release below a floor was built for an OpenEverest older than
// 2.0.0-rc.1, so the core refuses it whatever the pin, and the test skips
// it too. It runs again once a floor rises above a release the core
// takes: pin that release here.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var wantBelowFloor = map[inventory.Engine]string{
	inventory.EnginePostgreSQL: "0.8.0",
}

// belowFloor reports whether version of the provider of engine e is below
// the tool's adoption floor, so that a pin of it warns
// ProviderPinBelowFloor.
func belowFloor(t *testing.T, e inventory.Engine, version string) bool {
	t.Helper()
	floor, ok := providers.DefaultFloors()[providers.Extension(e)]
	require.True(t, ok, "no adoption floor for %s", e)
	if floor.Version == "" {
		return true
	}
	v, err := semver.ParseTolerant(version)
	require.NoError(t, err, "%s: version %q", e, version)
	return v.LT(semver.MustParse(floor.Version))
}

// wantBlockers returns the blockers assess must report, by scope (as
// allFindings names them), and no others, when it chooses the releases of
// chosen.
func wantBlockers(chosen map[inventory.Engine]string) map[string][]assess.Code {
	want := make(map[string][]assess.Code)
	for _, d := range installation.Databases {
		if _, ok := chosen[inventory.Engine(d.Engine)]; !ok {
			want["engine "+string(d.Engine)] = []assess.Code{assess.NoProviderRelease}
		}
	}
	return want
}

// TestAssess assesses the whole installation, with the Plugin Hub index of
// the lane (E2E_INDEX: pinned on pull requests, live at night). It expects
// every database in the inventory and ready, the provider releases of
// wantChosen chosen, exactly the blockers of wantBlockers, the PMM server
// asked its version and answering 3.x, and that assess changed nothing: no
// object of the cluster, no database, no acknowledged write. It then pins
// the releases of wantBelowFloor, and expects them chosen with a warning.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestAssess(t *testing.T) {
	framework.Lane(t, cfg, framework.LaneDefault)
	ctx := context.Background()
	tool := newTool(t)

	// Every database must be ready for assess not to block on it; a
	// database that restarted since setup gets the time to come back.
	require.NoError(t, installation.WaitReady(ctx, cluster, 10*time.Minute))
	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
	res, err := tool.Run(ctx, "assess", "--json")
	require.NoError(t, err)
	writeArtifact(t, "assess.json", res.Stdout)
	a := &assess.Assessment{}
	require.NoError(t, res.DecodeJSON(a), res.String())

	t.Run("inventory", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		inv := a.Inventory
		require.NotNil(t, inv.Release, "the v1 Helm release wasn't found")
		assert.Equal(t, cfg.V1Version, inv.Release.AppVersion)
		assert.Equal(t, installation.V1.ReleaseName(), inv.Release.Name)
		assert.Equal(t, sorted(installation.V1.DBNamespaces()), sorted(inv.DBNamespaces))
		got := make([]string, 0, len(a.Databases))
		for _, d := range a.Databases {
			got = append(got, d.Key())
			assert.Equal(t, "ready", d.Status, d.Key())
		}
		want := make([]string, 0, len(installation.Databases))
		for _, d := range installation.Databases {
			want = append(want, d.Key())
		}
		assert.ElementsMatch(t, want, got)
	})

	t.Run("providers", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		checkProviders(t, a, wantChosen)
		checkMonitoringChosen(t, a)
	})

	t.Run("blockers", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		checkBlockers(t, a, res, wantBlockers(wantChosen))
	})

	t.Run("buffer pool", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		checkBufferPool(t, a)
	})

	t.Run("PMM server", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		monitored := make(map[string]bool)
		for _, d := range installation.Databases {
			if d.MonitoringConfig != "" {
				monitored[d.Namespace+"/"+d.MonitoringConfig] = true
			}
		}
		if len(monitored) == 0 {
			t.Skip("no database is monitored in this profile")
		}
		// The MonitoringConfigs name the PMM server by its Service, which
		// only resolves in the cluster: assess reaches it through a
		// port-forward.
		got := make(map[string]bool)
		for key, s := range a.PMMServers {
			got[key] = true
			if !assert.Empty(t, s.Error, "%s: assess couldn't ask the PMM server", key) {
				continue
			}
			v, err := semver.ParseTolerant(s.Version)
			if assert.NoError(t, err, "%s: version %q", key, s.Version) {
				assert.Equal(t, uint64(3), v.Major, "%s: the e2e PMM server is PMM 3", key)
			}
		}
		assert.Equal(t, monitored, got, "the MonitoringConfigs asked")
		for _, f := range allFindings(a) {
			assert.NotContains(t, []assess.Code{assess.PMMVersionUnknown, assess.PMM2Monitoring}, f.Code, f.String())
		}
	})

	t.Run("report", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		raw, err := os.ReadFile(filepath.Join(tool.Workdir, "assess.json"))
		require.NoError(t, err, "assess wrote no report")
		assert.Contains(t, string(raw), `"phase": "assess"`)
	})

	t.Run("table", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		table, err := tool.Run(ctx, "assess")
		require.NoError(t, err)
		writeArtifact(t, "assess.txt", table.Stdout+table.Stderr)
		assert.Equal(t, res.ExitCode, table.ExitCode, "--json and the table disagree")
		for _, d := range installation.Databases {
			assert.Contains(t, table.Stdout, d.Key())
		}
		assert.Contains(t, table.Stdout, "Names that change")
	})

	t.Run("names", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		checkNames(t, a)
	})

	t.Run("pinned below the floor", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		pinned, err := newTool(t).Run(ctx, append([]string{"assess", "--json"}, pinArgs(wantBelowFloor)...)...)
		require.NoError(t, err)
		writeArtifact(t, "assess.json", pinned.Stdout)
		p := &assess.Assessment{}
		require.NoError(t, pinned.DecodeJSON(p), pinned.String())
		if older := rejectedPins(p, wantBelowFloor, providers.RuleContract); len(older) > 0 {
			t.Skipf("%s was built for an older OpenEverest, which no pin overrides: "+
				"pin a release below the floor that this core takes in wantBelowFloor", strings.Join(older, ", "),
			)
		}
		if marked := rejectedPins(p, wantBelowFloor, providers.RuleAdoptionStatus); len(marked) > 0 && cfg.LiveIndex() {
			t.Skipf("the live Plugin Hub index holds back %s from adoption, which no pin overrides: "+
				"pin another release in wantBelowFloor", strings.Join(marked, ", "),
			)
		}

		chosen := maps.Clone(wantChosen)
		maps.Copy(chosen, wantBelowFloor)
		checkProviders(t, p, chosen)
		for _, e := range p.Engines {
			version, ok := wantBelowFloor[e.Engine]
			if !ok {
				continue
			}
			if assert.NotNil(t, e.Provider, "%s: the pin isn't chosen", e.Engine) {
				assert.Equal(t, version, e.Provider.Version, "%s: the release pinned", e.Engine)
			}
			assert.Contains(t, codes(e.Findings), assess.ProviderPinBelowFloor, "%s: a pin below the floor warns", e.Engine)
		}
		checkBlockers(t, p, pinned, wantBlockers(chosen))
	})

	t.Run("changed nothing", func(t *testing.T) { //nolint:paralleltest // subtests of one run of assess.
		require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
		stats := writers.Stop()
		framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
		require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
		framework.AssertUnchanged(ctx, t, before, framework.KeptAll)
	})
}

// checkNames checks that assess lists the names that change for the
// installation: v1's platform objects with their v2 names, the server's
// Service under its name, each database's credentials Secret, and the
// Provider of each engine in use.
func checkNames(t *testing.T, a *assess.Assessment) {
	t.Helper()
	got := make(map[string]string, len(a.Names))
	for _, r := range a.Names {
		got[r.Object()+" "+string(r.ID)] = r.V2Object()
	}
	sys := framework.SystemNamespace
	want := map[string]string{
		"Namespace " + sys + " " + string(names.SystemNamespace):     "Namespace " + sys,
		"Service " + sys + "/everest " + string(names.ServerService): "Service " + sys + "/everest",
	}
	for _, id := range []names.ID{names.Accounts, names.JWT, names.RBAC, names.Settings} {
		r := names.Get(id)
		want[r.Kind+" "+sys+"/"+r.V1+" "+string(id)] = r.Kind + " " + sys + "/" + r.V2
	}
	for _, d := range installation.Databases {
		id := names.Credentials
		if d.Engine == framework.PostgreSQL {
			id = names.PGCredentials
		}
		v1 := "Secret " + d.Namespace + "/" + names.V1CredentialsSecret(d.Name)
		want[v1+" "+string(id)] = "Secret " + d.Namespace + "/" + names.CredentialsSecret(string(d.Engine), d.Name)
		provider, _ := names.ProviderName(string(d.Engine))
		want["DatabaseEngine "+provider+" "+string(names.Provider)] = "Provider " + provider
	}
	for k, v := range want {
		assert.Equal(t, v, got[k], "assess names %s", k)
	}
}

// TestAssessBlocksPausedDatabase pauses a database and expects assess to
// block on it with Paused, exiting with status 2, then resumes it.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestAssessBlocksPausedDatabase(t *testing.T) {
	framework.Lane(t, cfg, framework.LaneDefault)
	ctx := context.Background()
	d := installation.Databases[len(installation.Databases)-1]
	t.Cleanup(func() { resume(t, d) })
	patchPaused(t, d, true)

	res, err := newTool(t).Run(ctx, "assess", "--json")
	require.NoError(t, err)
	writeArtifact(t, "assess.json", res.Stdout)
	a := &assess.Assessment{}
	require.NoError(t, res.DecodeJSON(a), res.String())

	assert.Equal(t, 2, res.ExitCode, "exit status of a blocked assess")
	assert.True(t, a.Blocked)
	var paused *assess.DatabaseResult
	for i := range a.Databases {
		if a.Databases[i].Key() == d.Key() {
			paused = &a.Databases[i]
		}
	}
	require.NotNil(t, paused, "%s isn't in the assessment", d.Key())
	assert.True(t, paused.Blocked)
	assert.Contains(t, codes(paused.Findings), assess.Paused)
	assert.NotContains(t, codes(paused.Findings), assess.NotReady, "Paused replaces NotReady")
}

// rejectedPins returns the releases of pins, as "<engine> <version>", that
// assess rejected by rule: providers.RuleAdoptionStatus for those the
// Plugin Hub index holds back from adoption, providers.RuleContract for
// those built for an older OpenEverest.
func rejectedPins(a *assess.Assessment, pins map[inventory.Engine]string, rule providers.Rule) []string {
	var out []string
	if a.Providers == nil {
		return nil
	}
	for _, s := range a.Providers.Selections {
		version, ok := pins[inventory.Engine(s.Extension)]
		if !ok || s.Chosen != nil {
			continue
		}
		for _, c := range s.Candidates {
			if c.Version == version && slices.ContainsFunc(c.Rejections, func(r providers.Rejection) bool {
				return r.Rule == rule
			}) {
				out = append(out, string(s.Extension)+" "+version)
			}
		}
	}
	return out
}

// checkProviders checks that assess chose, per engine, the provider
// release of want or a newer one, and none for an engine missing from want.
func checkProviders(t *testing.T, a *assess.Assessment, want map[inventory.Engine]string) {
	t.Helper()
	require.NotNil(t, a.Providers, "no provider selection in the assessment")
	t.Logf("Plugin Hub index %s, generated %s; contract window %s..%s",
		a.Providers.Index.Source, a.Providers.Index.GeneratedAt,
		a.Providers.Contract.Min, a.Providers.Contract.Current,
	)
	for _, s := range a.Providers.Selections {
		t.Logf("%s: %s", s.Extension, describeSelection(&s))
	}
	chosen := make(map[inventory.Engine]*assess.ProviderRelease)
	for _, e := range a.Engines {
		chosen[e.Engine] = e.Provider
		version, ok := want[e.Engine]
		if !ok {
			assert.Nil(t, e.Provider, "%s: no release should take it over yet", e.Engine)
			continue
		}
		if assert.NotNil(t, e.Provider, "no provider release takes over %s", e.Engine) {
			assert.Equal(t, wantProviders[e.Engine], e.Provider.Name, "provider of %s", e.Engine)
			got, err := semver.Parse(e.Provider.Version)
			if assert.NoError(t, err, "%s: version of %s", e.Engine, e.Provider.Name) {
				assert.True(t, got.GTE(semver.MustParse(version)),
					"%s: chose %s %s, older than %s", e.Engine, e.Provider.Name, e.Provider.Version, version,
				)
			}
		}
	}
	for _, d := range a.Databases {
		assert.Equal(t, chosen[d.Engine], d.Provider, "provider release of %s", d.Key())
	}
}

// checkMonitoringChosen checks that, when databases are monitored, assess
// chose a release of monitoring-pmm to take their monitoring over, at
// wantMonitoring or newer, and none otherwise.
func checkMonitoringChosen(t *testing.T, a *assess.Assessment) {
	t.Helper()
	i := slices.IndexFunc(a.Providers.Selections, func(s providers.Selection) bool { return s.Extension == providers.PMM })
	if len(monitoredDatabases()) == 0 {
		assert.Negative(t, i, "no database is monitored, yet assess chose a monitoring-pmm release")
		return
	}
	require.GreaterOrEqual(t, i, 0, "databases are monitored, but assess chose no monitoring-pmm release")
	chosen := a.Providers.Selections[i].Chosen
	require.NotNil(t, chosen, "no release of monitoring-pmm takes monitoring over: %s", describeSelection(&a.Providers.Selections[i]))
	got, err := semver.Parse(chosen.Version)
	require.NoError(t, err)
	assert.True(t, got.GTE(semver.MustParse(wantMonitoring)), "chose monitoring-pmm %s, older than %s", chosen.Version, wantMonitoring)
}

// checkBufferPool checks that assess reports, for every PXC database, the
// buffer pool v1 gives it, which doesn't fit its 1G (Database.Object): a
// BufferPoolExceedsMemory warning, or a NotAdmittedByProvider blocker if the
// release chosen refuses it (openeverest/openeverest#4118). No release does
// yet; one that did would also block the suite's migrations, until the
// databases have the 2G it fits.
func checkBufferPool(t *testing.T, a *assess.Assessment) {
	t.Helper()
	pxc := 0
	for _, d := range a.Databases {
		if d.Engine != inventory.EnginePXC {
			continue
		}
		pxc++
		want, other := assess.BufferPoolExceedsMemory, assess.NotAdmittedByProvider
		if d.Provider != nil {
			if _, refuses := providers.RefusesBufferPool(providers.DefaultBufferPoolRules(), providers.PXC, d.Provider.Version); refuses {
				want, other = other, want
			}
		}
		got := codes(d.Findings)
		assert.Contains(t, got, want, "%s: v1's buffer pool doesn't fit its memory limit", d.Key())
		assert.NotContains(t, got, other, d.Key())
	}
	if pxc == 0 {
		t.Skip("no PXC database in this profile")
	}
}

// checkBlockers checks that assess reported exactly the blockers of want,
// and exited as they say.
func checkBlockers(t *testing.T, a *assess.Assessment, res *framework.Result, want map[string][]assess.Code) {
	t.Helper()
	got := make(map[string][]assess.Code)
	for _, f := range allFindings(a) {
		switch f.Severity {
		case assess.Blocker:
			got[f.scope] = append(got[f.scope], f.Code)
		case assess.Warning:
			t.Logf("warning %s", f)
		}
	}
	assert.Equal(t, want, got, "blockers:\n%s", describeFindings(a))
	wantExit := 0
	if len(want) > 0 {
		wantExit = 2
	}
	assert.Equal(t, wantExit, res.ExitCode, res.String())
	assert.Equal(t, wantExit != 0, a.Blocked)
}

func patchPaused(t *testing.T, d *framework.Database, paused bool) {
	t.Helper()
	dc, err := framework.Get(context.Background(), cluster.Client, framework.DatabaseClusterGVK, d.Namespace, d.Name)
	require.NoError(t, err)
	patch := fmt.Appendf(nil, `{"spec":{"paused":%t}}`, paused)
	require.NoError(t, cluster.Client.Patch(context.Background(), dc, client.RawPatch(types.MergePatchType, patch)))
}

// resume resumes d, waits until it is ready, and takes a new baseline: its
// pods were replaced.
func resume(t *testing.T, d *framework.Database) {
	t.Helper()
	ctx := context.Background()
	patchPaused(t, d, false)
	require.NoError(t, installation.WaitReady(ctx, cluster, 15*time.Minute))
	w := &framework.Workload{Cluster: cluster}
	require.NoError(t, framework.Eventually(ctx, 5*time.Minute, 5*time.Second, "read "+d.Key(), func() error {
		_, err := w.Read(ctx, d, 1)
		return err
	}))
	require.NoError(t, takeBaseline(ctx))
}

func codes(fs []assess.Finding) []assess.Code {
	out := make([]assess.Code, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return out
}

type scopedFinding struct {
	assess.Finding

	scope string
}

func (f scopedFinding) String() string {
	return fmt.Sprintf("%s %s: %s\n    Remedy: %s", f.scope, f.Code, f.Message, f.Remedy)
}

func allFindings(a *assess.Assessment) []scopedFinding {
	var out []scopedFinding
	for _, f := range a.Findings {
		out = append(out, scopedFinding{Finding: f, scope: "installation"})
	}
	for _, e := range a.Engines {
		for _, f := range e.Findings {
			out = append(out, scopedFinding{Finding: f, scope: "engine " + string(e.Engine)})
		}
	}
	for _, d := range a.Databases {
		for _, f := range d.Findings {
			out = append(out, scopedFinding{Finding: f, scope: "database " + d.Key()})
		}
	}
	return out
}

func describeFindings(a *assess.Assessment) string {
	var b strings.Builder
	for _, f := range allFindings(a) {
		if f.Severity == assess.Blocker {
			fmt.Fprintf(&b, "  blocker %s\n", f)
		}
	}
	return b.String()
}

func describeSelection(s *providers.Selection) string {
	if s.Chosen != nil {
		return fmt.Sprintf("%s %s (operator %s, contract %s): %s",
			s.Name, s.Chosen.Version, s.Chosen.OperatorVersion, s.Chosen.ContractVersion, s.Reason,
		)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "none: %s", s.Reason)
	for _, c := range s.Candidates {
		for _, r := range c.Rejections {
			fmt.Fprintf(&b, "\n    %s %s: rule %s: %s", s.Name, c.Version, r.Rule, r.Reason)
		}
	}
	for _, adv := range s.Advice {
		fmt.Fprintf(&b, "\n    advice: %s", adv)
	}
	return b.String()
}

func writeArtifact(t *testing.T, name, content string) {
	t.Helper()
	dir := filepath.Join(cfg.Artifacts, t.Name())
	if err := os.MkdirAll(dir, 0o750); err == nil {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)
	}
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

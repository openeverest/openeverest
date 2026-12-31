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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/export"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/plan"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// coreChartFile is the OpenEverest chart plan installs.
type coreChartFile struct {
	// Path is the chart's archive.
	Path string
	// Version is the chart's version, which the lockfile pins.
	Version string
	// Digest is the digest of its OCI manifest, which a published tool's
	// lockfile must pin, and SHA256 the archive's sha256; none for a chart
	// built from the checkout.
	Digest, SHA256 string
}

// theCoreChart is the chart coreChart returned first.
//
//nolint:gochecknoglobals // a cache of the run.
var theCoreChart *coreChartFile

// coreChart returns the OpenEverest chart plan installs, which a build of
// the tool from a checkout can't name: E2E_CORE_CHART, the checkout's
// (make v1-to-v2-e2e-core), so that the tool is tested against the core
// it ships with; or else the release E2E_CORE_CHART_VERSION names,
// pulled from its OCI repository to the artifacts.
func coreChart(ctx context.Context, t *testing.T) coreChartFile {
	t.Helper()
	if theCoreChart != nil {
		return *theCoreChart
	}
	c := &coreChartFile{}
	if cfg.CoreChart != "" {
		ch, err := loader.Load(cfg.CoreChart)
		require.NoError(t, err, "E2E_CORE_CHART")
		c.Version, c.Path = ch.Metadata.Version, cfg.CoreChart
		if info, err := os.Stat(cfg.CoreChart); err == nil && info.IsDir() {
			c.Path, err = chartutil.Save(ch, cfg.Artifacts)
			require.NoError(t, err)
		}
		t.Logf("the core chart is %s %s, of E2E_CORE_CHART", ch.Name(), c.Version)
	} else {
		oci, err := providers.NewOCICharts()
		require.NoError(t, err)
		data, digest, err := oci.Pull(ctx, plan.DefaultCoreChart, cfg.CoreChartVersion, "")
		require.NoError(t, err)
		require.NotEmpty(t, digest)
		sum := sha256.Sum256(data)
		c.Version, c.Digest, c.SHA256 = cfg.CoreChartVersion, digest, hex.EncodeToString(sum[:])
		c.Path = filepath.Join(cfg.Artifacts, "openeverest-"+c.Version+".tgz")
		require.NoError(t, os.WriteFile(c.Path, data, 0o600))
		t.Logf("the core chart is the published %s %s, %s", plan.DefaultCoreChart, c.Version, digest)
	}
	theCoreChart = c
	return *c
}

// coreChartArgs returns the arguments that give plan the OpenEverest
// chart, and the chart, whose digests the lockfile must pin (none for
// E2E_CORE_CHART). A tool built from the checkout has no published chart
// of its own: it gets coreChart's with --core-chart. A published tool
// (E2E_TOOL) pulls its own from OCI, unless E2E_CORE_CHART names one.
func coreChartArgs(ctx context.Context, t *testing.T) ([]string, coreChartFile) {
	t.Helper()
	c := coreChart(ctx, t)
	if cfg.Tool != "" && cfg.CoreChart == "" {
		return nil, c
	}
	return []string{"--core-chart", c.Path}, c
}

// unplannable returns the engines of the installation that plan can't
// take over yet, sorted: those no provider release takes over, which
// wantChosen and pins leave out, and those of refused, whose releases plan
// refuses for the Provider they install.
func unplannable(pins, refused map[inventory.Engine]string) []framework.Engine {
	var out []framework.Engine
	for _, d := range installation.Databases {
		e := inventory.Engine(d.Engine)
		_, chosen := wantChosen[e]
		_, pinned := pins[e]
		_, refuses := refused[e]
		if (refuses || !chosen && !pinned) && !slices.Contains(out, d.Engine) {
			out = append(out, d.Engine)
		}
	}
	slices.Sort(out)
	return out
}

// planPins returns the releases of wantPinned that plan may pin, the
// --provider arguments that pin them, and, by engine of the installation,
// the Provider its provider installs when plan refuses it for its name
// (preGAProviders): such an engine isn't pinned, and plan stops on it. On
// the live Plugin Hub index, which the nightly reads, a release the index
// marks isn't pinned: no pin overrides the mark, and the engine is then
// one plan blocks on.
func planPins(ctx context.Context, t *testing.T, tool *framework.Tool) (map[inventory.Engine]string, []string, map[inventory.Engine]string) {
	t.Helper()
	pins := maps.Clone(wantPinned)
	engines := make(map[inventory.Engine]string)
	for _, d := range installation.Databases {
		engines[inventory.Engine(d.Engine)] = ""
	}
	refused := preGAProviders(ctx, t, engines)
	for e, provider := range refused {
		t.Logf("the Plugin Hub index's %s installs the Provider %s, not %s, OpenEverest 2's name: plan refuses its releases, "+
			"so it isn't pinned, and plan stops on its engine", e, provider, mustProviderName(t, e),
		)
		delete(pins, e)
	}
	if cfg.LiveIndex() {
		res, err := tool.Run(ctx, append([]string{"assess", "--json"}, pinArgs(pins)...)...)
		require.NoError(t, err)
		a := &assess.Assessment{}
		require.NoError(t, res.DecodeJSON(a), res.String())
		if marked := rejectedPins(a, pins, providers.RuleAdoptionStatus); len(marked) > 0 {
			t.Logf("the live Plugin Hub index holds back %s from adoption, which no pin overrides: "+
				"plan doesn't pin it, and blocks on its engine", strings.Join(marked, ", "),
			)
			for _, m := range marked {
				delete(pins, inventory.Engine(strings.Fields(m)[0]))
			}
		}
	}
	return pins, pinArgs(pins), refused
}

// preGAProviders returns, by engine of engines, the Provider each engine's
// provider installs, as the Plugin Hub index the tool reads says, when it
// isn't OpenEverest 2's name for it (names.ProviderName): a release
// before the provider's rename, which plan refuses, since every Instance
// names its Provider.
func preGAProviders(ctx context.Context, t *testing.T, engines map[inventory.Engine]string) map[inventory.Engine]string {
	t.Helper()
	idx, err := providers.LoadIndex(ctx, cfg.Index, http.DefaultClient)
	require.NoError(t, err)
	out := make(map[inventory.Engine]string)
	for e := range engines {
		want := mustProviderName(t, e)
		for _, ext := range idx.Extensions {
			if ext.Name == want && ext.Provider != nil && ext.Provider.ProviderName != want {
				out[e] = ext.Provider.ProviderName
			}
		}
	}
	return out
}

// mustProviderName returns OpenEverest 2's name of the Provider of engine
// e, which is also the name of its provider's entry in the Plugin Hub
// index.
func mustProviderName(t *testing.T, e inventory.Engine) string {
	t.Helper()
	name, ok := names.ProviderName(string(e))
	require.True(t, ok, "no Provider name for %s", e)
	return name
}

// pinArgs returns the --provider arguments that pin the releases of pins.
func pinArgs(pins map[inventory.Engine]string) []string {
	args := make([]string, 0, 2*len(pins))
	for _, e := range slices.Sorted(maps.Keys(pins)) {
		args = append(args, "--provider", string(e)+"="+pins[e])
	}
	return args
}

// notIgnored returns the blockers of a blocked plan that weren't ignored,
// by scope.
func notIgnored(t *testing.T, res *framework.Result) map[string][]assess.Code {
	t.Helper()
	a := &assess.Assessment{}
	require.NoError(t, res.DecodeJSON(a), res.String())
	got := make(map[string][]assess.Code)
	for _, f := range allFindings(a) {
		if f.Severity == assess.Blocker && !f.Ignored {
			got[f.scope] = append(got[f.scope], f.Code)
		}
	}
	return got
}

// removeDatabases deletes the databases of engines through their v1
// DatabaseCluster, waits until they and their volumes are gone and the
// cluster has settled, and leaves the installation with the others.
func removeDatabases(ctx context.Context, t *testing.T, engines []framework.Engine) {
	t.Helper()
	var kept, removed []*framework.Database
	for _, d := range installation.Databases {
		if !slices.Contains(engines, d.Engine) {
			kept = append(kept, d)
			continue
		}
		removed = append(removed, d)
		dc, err := framework.Get(ctx, cluster.Client, framework.DatabaseClusterGVK, d.Namespace, d.Name)
		require.NoError(t, err)
		require.NoError(t, client.IgnoreNotFound(cluster.Client.Delete(ctx, dc)))
		t.Logf("deleting %s, which no provider release takes over yet", d.Key())
	}
	require.NoError(t, framework.Eventually(ctx, 15*time.Minute, 5*time.Second, "the databases deleted", func() error {
		for _, d := range removed {
			for _, gvk := range []schema.GroupVersionKind{framework.DatabaseClusterGVK, d.UpstreamGVK()} {
				_, err := framework.Get(ctx, cluster.Client, gvk, d.Namespace, d.Name)
				switch {
				case err == nil:
					return fmt.Errorf("%s %s isn't gone", gvk.Kind, d.Key())
				case !apierrors.IsNotFound(err):
					return err
				}
			}
			var pvcs corev1.PersistentVolumeClaimList
			if err := cluster.Client.List(ctx, &pvcs, client.InNamespace(d.Namespace),
				client.MatchingLabels{"app.kubernetes.io/instance": d.Name},
			); err != nil {
				return err
			}
			if len(pvcs.Items) > 0 {
				return fmt.Errorf("%d PersistentVolumeClaims of %s aren't gone", len(pvcs.Items), d.Key())
			}
		}
		return nil
	}))
	installation.Databases = kept
	// What the operators and the garbage collector delete after them.
	require.NoError(t, framework.Eventually(ctx, 10*time.Minute, time.Second, "the cluster settled", func() error {
		before, err := framework.SnapshotCluster(ctx, cluster)
		if err != nil {
			return err
		}
		time.Sleep(30 * time.Second)
		after, err := framework.SnapshotCluster(ctx, cluster)
		if err != nil {
			return err
		}
		if diff := framework.DiffCluster(before, after); len(diff) > 0 {
			return fmt.Errorf("%d objects changed in 30s: %s", len(diff), strings.Join(diff, "; "))
		}
		return nil
	}))
}

// migrationObjects are the objects plan and prepare may create or change:
// their own, in the system namespace.
func migrationObjects() []framework.Allow {
	ns := framework.SystemNamespace
	return []framework.Allow{
		{
			Kind: "ConfigMap", Namespace: ns, Name: state.ProgressName, Changes: []framework.Change{framework.Created, framework.Changed},
			Why: "the progress record of the migration",
		},
		{
			Kind: "Secret", Namespace: ns, Name: state.ManagedBy + "-*", Changes: []framework.Change{framework.Created},
			Why: "the copy of the export and the ledger",
		},
	}
}

// TestPlanPrepare plans the upgrade of the installation and prepares it,
// in a lane of its own: it leaves a prepared migration behind.
//
// Plan pins the releases of wantPinned, and must first block on exactly
// the engines no provider release takes over yet if any, or stop on a
// release whose Provider name it refuses, and the scenario then deletes
// those engines' databases. Then plan, which must warn of each pin below the
// adoption floor, and of no other, with every database's writer running;
// prepare, interrupted after its export, resumed, and run once more, which
// must redo nothing. It checks that the plan validates, that the
// lockfile's charts are in the work directory, that actions.json acts on
// every object of the v1 releases, that the export and the ledger in the
// cluster are the work directory's, that no write failed, and that nothing
// but the migration's own objects changed.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestPlanPrepare(t *testing.T) {
	framework.Lane(t, cfg, framework.LanePlanPrepare)
	ctx := context.Background()
	tool := newTool(t)
	ns := framework.SystemNamespace
	coreArgs, core := coreChartArgs(ctx, t)
	require.NoError(t, installation.WaitReady(ctx, cluster, 10*time.Minute))

	pins, pinned, refused := planPins(ctx, t, tool)
	planArgs := slices.Concat([]string{"plan", "--json"}, coreArgs, pinned)

	if engines := unplannable(pins, refused); len(engines) > 0 {
		t.Run("plan blocked", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
			res, err := tool.Run(ctx, planArgs...)
			require.NoError(t, err)
			writeArtifact(t, "plan.json", res.Stdout)
			if len(refused) > 0 {
				// Plan stops on a Provider name before it reports blockers.
				require.Equal(t, 1, res.ExitCode, res.String())
				assert.True(t, slices.ContainsFunc(slices.Collect(maps.Keys(refused)), func(e inventory.Engine) bool {
					return strings.Contains(res.Stderr, fmt.Sprintf("installs the Provider %s, not %s", refused[e], mustProviderName(t, e)))
				}), "plan refuses a release for the Provider it installs: %s", res.String())
				return
			}
			require.Equal(t, 2, res.ExitCode, res.String())
			want := make(map[string][]assess.Code)
			for _, e := range engines {
				want["engine "+string(e)] = []assess.Code{assess.NoProviderRelease}
			}
			assert.Equal(t, want, notIgnored(t, res), "plan blocks on the engines no provider takes over, and nothing else")
		})
		removeDatabases(ctx, t, engines)
	}
	require.NotEmpty(t, installation.Databases)

	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)

	planned, err := tool.Run(ctx, planArgs...)
	require.NoError(t, err)
	writeArtifact(t, "plan.json", planned.Stdout)

	t.Run("plan", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		res := planned
		require.Equal(t, 0, res.ExitCode, res.String())
		var s planfile.Summary
		require.NoError(t, res.DecodeJSON(&s))
		assert.Equal(t, len(installation.Databases), s.Databases)
		for _, e := range slices.Sorted(maps.Keys(pins)) {
			warning := fmt.Sprintf("Warning, engine %s (%s): ", e, assess.ProviderPinBelowFloor)
			if belowFloor(t, e, pins[e]) {
				assert.Contains(t, res.Stderr, warning, "plan warns of the pin of %s %s below the floor", e, pins[e])
			} else {
				assert.NotContains(t, res.Stderr, warning, "%s %s isn't below the floor", e, pins[e])
			}
		}
		for _, d := range installation.Databases {
			if inventory.Engine(d.Engine) == inventory.EnginePXC {
				assert.Contains(t, res.Stderr, fmt.Sprintf("Warning, %s (%s): ", d.Key(), assess.BufferPoolExceedsMemory),
					"plan warns that v1's buffer pool of %s doesn't fit its memory limit", d.Key(),
				)
			}
		}
		for _, n := range s.Notes {
			t.Logf("note: %s %s: %s", n.Object, n.Field, n.Message)
		}

		lock, _, err := planfile.ReadLock(tool.Workdir)
		require.NoError(t, err)
		p, sum, err := planfile.ReadPlan(tool.Workdir)
		require.NoError(t, err, "plan wrote a plan that doesn't validate")
		assert.Equal(t, lock.PlanSHA256, sum)
		assert.Len(t, p.Instances, len(installation.Databases))
		assert.Equal(t, coreChart(ctx, t).Version, lock.Core.Version)
		if core.SHA256 != "" {
			assert.Equal(t, core.SHA256, lock.Core.ArchiveSHA256, "the core chart pinned is the one published")
		}
		if coreArgs == nil {
			assert.Equal(t, plan.DefaultCoreChart, lock.Core.Chart, "a published tool pulls its core chart from OCI")
			assert.Equal(t, core.Digest, lock.Core.IndexDigest, "and pins the digest of its manifest")
		}
		for _, c := range lock.Charts() {
			require.NoError(t, planfile.VerifyChart(tool.Workdir, c), "chart %s", c.Chart)
		}
		for _, d := range p.Databases {
			if assert.NotNil(t, d.Backup, "%s: every database of the installation is backed up", d.Key()) {
				assert.NotEmpty(t, d.Backup.Converts, "%s: adopt converts the backups of a storage", d.Key())
			}
		}
		checkActions(ctx, t, p.Actions)
		checkMonitoringPlanned(t, lock, p)
	})

	t.Run("prepare interrupted", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		res, err := tool.RunEnv(ctx, []string{framework.FaultEnv("crash-after:prepare/export")}, "prepare")
		require.NoError(t, err)
		writeArtifact(t, "prepare.txt", res.Stdout+res.Stderr)
		assert.Equal(t, 137, res.ExitCode, res.String())
		p, err := state.NewStore(cluster.Client, ns).Load(ctx)
		require.NoError(t, err)
		assert.False(t, p.PhaseDone(state.PhasePrepare))
		assert.True(t, p.Export.IsZero(), "the export isn't stored before store-export")
	})

	var prepared *state.Progress
	t.Run("prepare resumed", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		res, err := tool.Run(ctx, "prepare", "--break-lock", "--take-backups", "--backup-timeout", "20m")
		require.NoError(t, err)
		writeArtifact(t, "prepare.txt", res.Stdout+res.Stderr)
		require.Equal(t, 0, res.ExitCode, res.String())
		assert.Contains(t, res.Stdout, "Resuming migration")
		assert.Equal(t, 4, strings.Count(res.Stdout, "done earlier"), res.Stdout)

		p, err := state.NewStore(cluster.Client, ns).Load(ctx)
		require.NoError(t, err)
		assert.Equal(t, state.StatePrepared, p.State)
		assert.False(t, p.Export.IsZero())
		prepared = p
	})

	t.Run("prepare again", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		require.NotNil(t, prepared)
		res, err := tool.Run(ctx, "prepare")
		require.NoError(t, err)
		writeArtifact(t, "prepare.txt", res.Stdout+res.Stderr)
		require.Equal(t, 0, res.ExitCode, res.String())
		assert.Equal(t, 5, strings.Count(res.Stdout, "done earlier"), "prepare redoes nothing:\n%s", res.Stdout)
		p, err := state.NewStore(cluster.Client, ns).Load(ctx)
		require.NoError(t, err)
		assert.Equal(t, prepared.Export, p.Export, "the export isn't stored again")
		assert.Equal(t, prepared.MigrationID, p.MigrationID)
	})

	t.Run("export and ledger", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		blobs := state.NewBlobStore(cluster.Client, ns)
		progress := state.NewStore(cluster.Client, ns)
		stored, err := export.Load(ctx, blobs, progress)
		require.NoError(t, err)
		local, err := export.ReadDir(filepath.Join(tool.Workdir, export.Dir))
		require.NoError(t, err)
		assert.True(t, local.Equal(stored), "the export in the cluster is the work directory's")
		for _, r := range installation.V1.DBNamespaces() {
			assert.Contains(t, local.Files, filepath.ToSlash(filepath.Join(export.NamespacesDir, r+".yaml")))
		}
		for _, d := range installation.Databases {
			assert.Contains(t, local.Files, export.ObjectPath(framework.DatabaseClusterGVK, d.Namespace, d.Name))
		}
		l, err := state.NewLedgerStore(blobs, progress, tool.Workdir).Load(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, l.SystemNamespaceUID)
		assert.NotEmpty(t, l.V1Releases)
		assert.Len(t, l.PerconaCRs, len(installation.Databases))
		require.NoError(t, ledger.CheckCurrent(ctx, cluster.Client, l), "v1 is what prepare recorded")
	})

	t.Run("changed nothing", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
		stats := writers.Stop()
		framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
		require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
		framework.AssertUnchanged(ctx, t, before, framework.KeptAll, migrationObjects()...)
	})
}

// checkActions checks that actions lists every live object of the v1
// releases, as the release records them.
func checkActions(ctx context.Context, t *testing.T, actions []planfile.Action) {
	t.Helper()
	listed := make(map[string]bool, len(actions))
	for _, a := range actions {
		listed[a.Object.Kind+"/"+a.Object.Namespace+"/"+a.Object.Name] = true
	}
	ns := framework.SystemNamespace
	rels, err := helmx.DiscoverV1Releases(ctx, cluster.Client, ns, "", installation.V1.DBNamespaces())
	require.NoError(t, err)
	all := rels.All()
	assert.Len(t, all, 1+len(rels.DBNamespaces))
	for _, r := range all {
		var s corev1.Secret
		require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: r.Secret.Namespace, Name: r.Secret.Name}, &s))
		rel, err := helmx.ReleaseFromRecord(&s)
		require.NoError(t, err)
		objs, err := helmx.DecodeManifest(rel.Manifest)
		require.NoError(t, err)
		for _, o := range objs {
			if o.GetKind() == "" || o.GetName() == "" {
				continue
			}
			namespaced := o.GetNamespace()
			key := o.GetKind() + "/" + namespaced + "/" + o.GetName()
			keyDefault := o.GetKind() + "/" + r.Namespace + "/" + o.GetName()
			keyCluster := o.GetKind() + "//" + o.GetName()
			if _, err := kube.Get(ctx, cluster.Client, o.GroupVersionKind(), firstNonEmpty(namespaced, r.Namespace), o.GetName()); err != nil {
				if _, cerr := kube.Get(ctx, cluster.Client, o.GroupVersionKind(), "", o.GetName()); cerr != nil {
					continue // not live
				}
			}
			assert.True(t, listed[key] || listed[keyDefault] || listed[keyCluster],
				"actions.json doesn't list %s %s of release %s/%s", o.GetKind(), o.GetName(), r.Namespace, r.Name,
			)
		}
	}
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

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
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/export"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/plan"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// coreChartVersion is the OpenEverest chart plan pins, which a build of
// the tool from a checkout can't name: E2E_CORE_CHART_VERSION, by default
// the latest v2 release.
func coreChartVersion() string {
	if v := os.Getenv("E2E_CORE_CHART_VERSION"); v != "" {
		return v
	}
	return "2.0.0-alpha.2"
}

// fetchCoreChart downloads the OpenEverest chart to dir, or returns
// E2E_CORE_CHART when it is set.
func fetchCoreChart(ctx context.Context, t *testing.T, dir string) string {
	t.Helper()
	if p := os.Getenv("E2E_CORE_CHART"); p != "" {
		return p
	}
	data, _, err := plan.FetchCoreChart(ctx, nil, plan.DefaultCoreRepository, coreChartVersion())
	require.NoError(t, err)
	p := filepath.Join(dir, "openeverest-"+coreChartVersion()+".tgz")
	require.NoError(t, os.WriteFile(p, data, 0o600))
	return p
}

// skipIfOnlyNoProvider skips the scenario when plan is blocked by nothing
// but engines no provider release takes over yet: on v1 1.17, PSMDB, whose
// provider releases all bundle the 1.24 operator (#3924).
func skipIfOnlyNoProvider(t *testing.T, res *framework.Result) {
	t.Helper()
	if res.ExitCode != 2 {
		return
	}
	a := &assess.Assessment{}
	if err := res.DecodeJSON(a); err != nil {
		return
	}
	var engines []string
	for _, f := range allFindings(a) {
		if f.Severity != assess.Blocker || f.Ignored {
			continue
		}
		if f.Code != assess.NoProviderRelease {
			return
		}
		engines = append(engines, f.scope)
	}
	if len(engines) > 0 {
		t.Skipf("plan is blocked only by NoProviderRelease (%s): see #3924", strings.Join(engines, ", "))
	}
}

// fingerprints returns, for each object prepare must leave alone, what a
// change to it would change: its spec or data, labels, annotations,
// finalizers and owner references. Status and resourceVersion are left
// out: the operators keep updating them.
func fingerprints(ctx context.Context, t *testing.T, namespaces []string) map[string]string {
	t.Helper()
	kinds := []schema.GroupVersionKind{
		corev1.SchemeGroupVersion.WithKind("Secret"), corev1.SchemeGroupVersion.WithKind("Namespace"),
		{Group: "apps", Version: "v1", Kind: "Deployment"},
		{Group: "admissionregistration.k8s.io", Version: "v1", Kind: "ValidatingWebhookConfiguration"},
		{Group: "admissionregistration.k8s.io", Version: "v1", Kind: "MutatingWebhookConfiguration"},
		framework.DatabaseClusterGVK,
		{Group: "everest.percona.com", Version: "v1alpha1", Kind: "BackupStorage"},
		{Group: "everest.percona.com", Version: "v1alpha1", Kind: "MonitoringConfig"},
		{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBCluster"},
		{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"},
		{Group: "pgv2.percona.com", Version: "v2", Kind: "PerconaPGCluster"},
		{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "Subscription"},
	}
	out := make(map[string]string)
	for _, gvk := range kinds {
		objs, err := kube.List(ctx, cluster.Client, gvk, "")
		require.NoError(t, err)
		for i := range objs {
			o := &objs[i]
			if o.GetNamespace() != "" && !slices.Contains(namespaces, o.GetNamespace()) {
				continue
			}
			if o.GetLabels()[state.ManagedByLabel] == state.ManagedBy || strings.HasPrefix(o.GetName(), "sh.helm.release.") {
				continue
			}
			o.SetManagedFields(nil)
			o.SetResourceVersion("")
			delete(o.Object, "status")
			if gvk.Kind == "Namespace" {
				unstructured.RemoveNestedField(o.Object, "spec")
			}
			b, err := json.Marshal(o.Object)
			require.NoError(t, err)
			sum := sha256.Sum256(b)
			out[gvk.Kind+" "+o.GetNamespace()+"/"+o.GetName()] = hex.EncodeToString(sum[:])
		}
	}
	return out
}

func changed(before, after map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(before)) {
		switch v, ok := after[k]; {
		case !ok:
			out = append(out, k+" is gone")
		case v != before[k]:
			out = append(out, k+" changed")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(after)) {
		if _, ok := before[k]; !ok {
			out = append(out, k+" is new")
		}
	}
	return out
}

// TestPlanPrepare plans the upgrade of the whole installation and
// prepares it: prepare is interrupted after its export, resumed, and run
// once more, which must redo nothing. It checks that plan validates, that
// the lockfile's charts are in the work directory, that actions.json acts
// on every object of the v1 releases, that the export in the cluster is
// the work directory's, and that nothing but the migration's own objects
// changed, with a writer running against every database.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestPlanPrepare(t *testing.T) {
	framework.Lane(t, cfg, framework.LaneDefault)
	ctx := context.Background()
	tool := newTool(t)
	ns := framework.SystemNamespace
	watched := append([]string{ns}, installation.V1.DBNamespaces()...)
	before := fingerprints(ctx, t, watched)
	coreChart := fetchCoreChart(ctx, t, t.TempDir())

	writers := framework.StartWriters(ctx, cluster, installation.Databases, "plan-prepare", 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	var ignore []string
	if installation.PMM {
		// No release of monitoring-pmm is stamped for a contract yet
		// (openeverest/monitoring-pmm#27).
		ignore = []string{"--ignore-blocker", string(assess.NoMonitoringRelease)}
	}

	planned, err := tool.Run(ctx, append([]string{"plan", "--json", "--core-chart", coreChart}, ignore...)...)
	require.NoError(t, err)
	writeArtifact(t, "plan.json", planned.Stdout)
	skipIfOnlyNoProvider(t, planned)

	t.Run("plan", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		res := planned
		require.Equal(t, 0, res.ExitCode, res.String())
		var s planfile.Summary
		require.NoError(t, res.DecodeJSON(&s))
		assert.Equal(t, len(installation.Databases), s.Databases)
		for _, n := range s.Notes {
			t.Logf("note: %s %s: %s", n.Object, n.Field, n.Message)
		}

		lock, _, err := planfile.ReadLock(tool.Workdir)
		require.NoError(t, err)
		p, sum, err := planfile.ReadPlan(tool.Workdir)
		require.NoError(t, err, "plan wrote a plan that doesn't validate")
		assert.Equal(t, lock.PlanSHA256, sum)
		assert.Len(t, p.Instances, len(installation.Databases))
		assert.Equal(t, coreChartVersion(), lock.Core.Version)
		for _, c := range lock.Charts() {
			require.NoError(t, planfile.VerifyChart(tool.Workdir, c), "chart %s", c.Chart)
		}
		checkActions(ctx, t, p.Actions)
	})

	t.Run("prepare interrupted", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		res, err := tool.RunEnv(ctx, []string{framework.FaultEnv("crash-after:prepare/export")}, append([]string{"prepare"}, ignore...)...)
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
		res, err := tool.Run(ctx, append([]string{"prepare", "--break-lock", "--take-backups", "--backup-timeout", "20m"}, ignore...)...)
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
		res, err := tool.Run(ctx, append([]string{"prepare"}, ignore...)...)
		require.NoError(t, err)
		writeArtifact(t, "prepare.txt", res.Stdout+res.Stderr)
		require.Equal(t, 0, res.ExitCode, res.String())
		assert.Equal(t, 5, strings.Count(res.Stdout, "done earlier"), "prepare redoes nothing:\n%s", res.Stdout)
		p, err := state.NewStore(cluster.Client, ns).Load(ctx)
		require.NoError(t, err)
		assert.Equal(t, prepared.Export, p.Export, "the export isn't stored again")
		assert.Equal(t, prepared.MigrationID, p.MigrationID)
	})

	t.Run("export", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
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
			p := export.ObjectPath(framework.DatabaseClusterGVK, d.Namespace, d.Name)
			assert.Contains(t, local.Files, p)
		}
		l, err := state.NewLedgerStore(blobs, progress, tool.Workdir).Load(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, l.SystemNamespaceUID)
		assert.NotEmpty(t, l.V1Releases)
		assert.Len(t, l.PerconaCRs, len(installation.Databases))
	})

	t.Run("changed nothing", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
		stats := writers.Stop()
		for key, st := range stats {
			t.Logf("writer %s: %d writes, %d errors", key, st.Writes, st.Errors)
			assert.Zero(t, st.Errors, "%s: writes failed while plan and prepare ran: %s", key, st.LastError)
		}
		require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
		after, err := framework.TakeSnapshot(ctx, cluster, installation.Databases, seeded)
		require.NoError(t, err)
		assert.Empty(t, framework.Diff(baseline, after, framework.KeptAll))
		assert.Empty(t, changed(before, fingerprints(ctx, t, watched)), "prepare changes nothing but its own objects")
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

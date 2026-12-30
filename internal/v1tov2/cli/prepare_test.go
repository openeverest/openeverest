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

package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/registry"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/export"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/prepare"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// planned plans the migration of objs, and returns the fake cluster and
// the work directory.
//
//nolint:ireturn // the fake client is only a client.WithWatch.
func planned(t *testing.T, objs []client.Object, funcs ...interceptor.Funcs) (client.WithWatch, string) {
	t.Helper()
	c := v1test.NewClient(t, nil, objs...)
	if len(funcs) > 0 {
		c = interceptor.NewClient(c, funcs[0])
	}
	workdir := filepath.Join(t.TempDir(), "workdir")
	_, stderr, err := run(t, migrationApp(c), planArgs(t, workdir)...)
	require.NoError(t, err, stderr)
	return c, workdir
}

// versions returns the resourceVersion of every object of c, but the
// migration's own, by kind and key.
func versions(t *testing.T, c client.Reader) map[string]string {
	t.Helper()
	out := make(map[string]string)
	kinds := []string{"Secret", "ConfigMap", "Namespace", "Service"}
	for _, k := range kinds {
		list, err := kube.List(t.Context(), c, corev1.SchemeGroupVersion.WithKind(k), "")
		require.NoError(t, err)
		for i := range list {
			if list[i].GetLabels()[state.ManagedByLabel] != "" || list[i].GetName() == state.ProgressName {
				continue
			}
			out[k+" "+list[i].GetNamespace()+"/"+list[i].GetName()] = list[i].GetResourceVersion()
		}
	}
	for _, k := range []string{"DatabaseCluster", "DatabaseClusterBackup", "BackupStorage", "MonitoringConfig"} {
		list, err := kube.List(t.Context(), c, inventory.DatabaseClusterGVK().GroupVersion().WithKind(k), "")
		require.NoError(t, err)
		for i := range list {
			out[k+" "+list[i].GetNamespace()+"/"+list[i].GetName()] = list[i].GetResourceVersion()
		}
	}
	return out
}

func TestPrepare(t *testing.T) {
	t.Parallel()
	c, workdir := planned(t, migratable(t))
	before := versions(t, c)

	stdout, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "everest/mig-pxc: backup mig-pxc-recent")
	assert.Contains(t, stdout, "Prepared. The work directory")
	assert.Contains(t, stdout, "Secrets openeverest-v1-to-v2-export-*")

	assert.Equal(t, before, versions(t, c), "prepare changes no object but its own")

	p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, state.StatePrepared, p.State)
	assert.NotEmpty(t, p.MigrationID)
	assert.True(t, p.PhaseDone(state.PhasePrepare))
	_, lockSHA, err := planfile.ReadLock(workdir)
	require.NoError(t, err)
	assert.Equal(t, lockSHA, p.LockSHA256, "adopt refuses another lockfile")
	pl, _, err := planfile.ReadPlan(workdir)
	require.NoError(t, err)
	require.Len(t, p.Databases, 2)
	planned := make([]state.DatabaseProgress, 0, len(pl.Databases))
	for _, d := range pl.Databases {
		planned = append(planned, state.DatabaseProgress{Namespace: d.Namespace, Name: d.Name, Engine: d.Engine, State: state.DBv1})
	}
	assert.ElementsMatch(t, planned, p.Databases, "every planned database, in v1")

	blobs := state.NewBlobStore(c, defaultNamespace)
	progress := state.NewStore(c, defaultNamespace)
	stored, err := export.Load(t.Context(), blobs, progress)
	require.NoError(t, err)
	local, err := export.ReadDir(filepath.Join(workdir, export.Dir))
	require.NoError(t, err)
	assert.True(t, local.Equal(stored), "the export in the cluster is the work directory's")
	assert.Contains(t, local.Files, "releases/everest-system/everest/v2.json")

	l, err := state.NewLedgerStore(blobs, progress, workdir).Load(t.Context())
	require.NoError(t, err)
	assert.NotEmpty(t, l.SystemNamespaceUID)
	assert.NotEmpty(t, l.V1Objects)
	assert.FileExists(t, filepath.Join(workdir, prepare.ActionsFile))

	var res PrepareResult
	r, err := report.Read(workdir, "prepare", v1Cluster(), &res)
	require.NoError(t, err)
	assert.Equal(t, report.Succeeded, r.Result)
	assert.Equal(t, p.MigrationID, res.MigrationID)
	assert.Len(t, res.Backups, 2)

	// Running prepare again redoes nothing.
	stdout, stderr, err = executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "Resuming migration "+p.MigrationID)
	assert.Equal(t, 5, strings.Count(stdout, "done earlier"))
	again, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, p.Export, again.Export, "the export is not stored again")
	assert.Equal(t, p.MigrationID, again.MigrationID)
	assert.Equal(t, before, versions(t, c))
}

// TestPrepareAsksThePMMServer plans a database monitored by a PMM 3 server,
// which then answers as PMM 2: prepare's gate asks the server again, as
// plan's does, and blocks.
func TestPrepareAsksThePMMServer(t *testing.T) {
	t.Parallel()
	var version atomic.Pointer[string]
	version.Store(new("3.4.1"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"` + *version.Load() + `"}`))
	}))
	t.Cleanup(srv.Close)
	c := v1test.NewClient(t, nil, monitored(t, migratable(t), srv.URL, true)...)
	workdir := filepath.Join(t.TempDir(), "workdir")
	app := func() *app {
		a := migrationApp(c)
		a.pmmVersion = pmm.Version
		return a
	}
	_, stderr, err := run(t, app(), planArgs(t, workdir)...)
	require.NoError(t, err, stderr)

	version.Store(new("2.44.1"))
	stdout, _, err := executeIn(t, app(), "", "prepare", "--workdir", workdir)
	require.ErrorIs(t, err, report.ErrBlocked)
	assert.Contains(t, stdout, "blocker  "+string(assess.PMM2Monitoring)+": ")
	_, err = state.NewStore(c, defaultNamespace).Load(t.Context())
	require.ErrorIs(t, err, state.ErrNoProgress, "prepare blocks before it writes anything")
}

func TestPrepareActionsMatchPlan(t *testing.T) {
	t.Parallel()
	c, workdir := planned(t, migratable(t))
	_, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)

	p, _, err := planfile.ReadPlan(workdir)
	require.NoError(t, err)
	b, err := os.ReadFile(filepath.Join(workdir, prepare.ActionsFile)) //nolint:gosec // the test work directory
	require.NoError(t, err)
	var actions []planfile.Action
	require.NoError(t, json.Unmarshal(b, &actions))
	assert.Empty(t, prepare.DiffActions(p.Actions, actions), "prepare acts on what plan listed")
}

func TestPrepareNoRecentBackup(t *testing.T) {
	t.Parallel()
	objs := migratable(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetName() == "mig-pg-recent" {
			require.NoError(t, unstructured.SetNestedField(u.Object, testNow.Add(-48*time.Hour).Format(time.RFC3339), "status", "completed"))
		}
	}
	c, workdir := planned(t, objs)

	_, _, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.ErrorIs(t, err, report.ErrBlocked)
	assert.Equal(t, ExitBlocked, ExitStatus(err))
	require.ErrorContains(t, err, "NoRecentBackup")
	require.ErrorContains(t, err, "everest/mig-pg (pass --take-backups to take one to mig-s3)")
	_, err = state.NewStore(c, defaultNamespace).Load(t.Context())
	require.ErrorIs(t, err, state.ErrNoProgress, "refused before anything is written")

	stdout, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir,
		"--ignore-blocker", string(assess.NoRecentBackup),
	)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "everest/mig-pg: no backup newer than 24h0m0s (ignored)")
	p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	require.Len(t, p.IgnoredBlockers, 1)
	assert.Equal(t, string(assess.NoRecentBackup), p.IgnoredBlockers[0].Code)

	_, stderr, err = executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir,
		"--ignore-blocker", string(assess.NoRecentBackup),
	)
	require.NoError(t, err, stderr)
	p, err = state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	assert.Len(t, p.IgnoredBlockers, 1, "a re-run doesn't record the ignored blocker again")
}

func TestPrepareAgainLater(t *testing.T) {
	t.Parallel()
	c, workdir := planned(t, migratable(t))
	_, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)

	later := migrationApp(c)
	later.now = func() time.Time { return testNow.Add(72 * time.Hour) }
	stdout, stderr, err := executeIn(t, later, "", "prepare", "--workdir", workdir)
	require.NoError(t, err, "the backups were checked once: %s", stderr)
	assert.Equal(t, 5, strings.Count(stdout, "done earlier"), stdout)
}

func TestPrepareWaitsForItsBackup(t *testing.T) {
	t.Parallel()
	objs := migratable(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetName() == "mig-pg-recent" {
			require.NoError(t, unstructured.SetNestedField(u.Object, testNow.Add(-48*time.Hour).Format(time.RFC3339), "status", "completed"))
		}
	}
	// The v1 operator starts each backup, and is slow.
	c, workdir := planned(t, objs, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "DatabaseClusterBackup" {
				require.NoError(t, unstructured.SetNestedField(u.Object, "Running", "status", "state"))
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	args := []string{"prepare", "--workdir", workdir, "--take-backups", "--backup-timeout", "1s"}
	_, _, err := executeIn(t, migrationApp(c), "", args...)
	require.ErrorContains(t, err, "Running")

	name := prepare.BackupName("mig-pg", testNow)
	_, _, err = executeIn(t, migrationApp(c), "", args...)
	require.Error(t, err)
	require.NotErrorIs(t, err, report.ErrBlocked, "its own backup in progress doesn't block prepare")
	require.ErrorContains(t, err, "Running", "prepare waits for it again")

	u, err := kube.Get(t.Context(), c, inventory.DatabaseClusterBackupGVK(), v1test.DBNamespace, name)
	require.NoError(t, err)
	require.NoError(t, unstructured.SetNestedField(u.Object, "Succeeded", "status", "state"))
	require.NoError(t, unstructured.SetNestedField(u.Object, testNow.Format(time.RFC3339), "status", "completed"))
	require.NoError(t, c.Update(t.Context(), u))

	stdout, stderr, err := executeIn(t, migrationApp(c), "", args...)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "everest/mig-pg: backup "+name+", completed")
	list, err := kube.List(t.Context(), c, inventory.DatabaseClusterBackupGVK(), v1test.DBNamespace)
	require.NoError(t, err)
	taken := 0
	for i := range list {
		if strings.HasPrefix(list[i].GetName(), "mig-pg-pre-v2-") {
			taken++
		}
	}
	assert.Equal(t, 1, taken, "the backup taken first is reused")
}

func TestPrepareTakeBackups(t *testing.T) {
	t.Parallel()
	objs := migratable(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetName() == "mig-pg-recent" {
			require.NoError(t, unstructured.SetNestedField(u.Object, testNow.Add(-48*time.Hour).Format(time.RFC3339), "status", "completed"))
		}
	}
	// The v1 operator completes each backup as soon as it is created.
	c, workdir := planned(t, objs, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "DatabaseClusterBackup" {
				require.NoError(t, unstructured.SetNestedField(u.Object, "Succeeded", "status", "state"))
				require.NoError(t, unstructured.SetNestedField(u.Object, testNow.Format(time.RFC3339), "status", "completed"))
			}
			return c.Create(ctx, obj, opts...)
		},
	})

	stdout, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir, "--take-backups")
	require.NoError(t, err, stderr)
	name := prepare.BackupName("mig-pg", testNow)
	assert.Contains(t, stdout, "create DatabaseClusterBackup everest/"+name+" of everest/mig-pg to mig-s3")
	assert.Contains(t, stdout, "everest/mig-pg: took backup "+name)
	assert.NotContains(t, stdout, "of everest/mig-pxc", "mig-pxc has a recent backup")

	u, err := kube.Get(t.Context(), c, inventory.DatabaseClusterBackupGVK(), v1test.DBNamespace, name)
	require.NoError(t, err)
	p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, p.MigrationID, u.GetAnnotations()[state.CreatedByAnnotation], "the backup is marked as the migration's")

	storage, _, _ := unstructured.NestedString(u.Object, "spec", "backupStorageName")
	pl, _, err := planfile.ReadPlan(workdir)
	require.NoError(t, err)
	i := slices.IndexFunc(pl.Databases, func(d planfile.DatabasePlan) bool { return d.Name == "mig-pg" })
	require.GreaterOrEqual(t, i, 0)
	require.NotNil(t, pl.Databases[i].Backup)
	assert.Contains(t, pl.Databases[i].Backup.Converts, storage, "adopt converts the backup prepare took")
}

func TestPrepareTakenBackupFails(t *testing.T) {
	t.Parallel()
	objs := migratable(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetName() == "mig-pg-recent" {
			require.NoError(t, unstructured.SetNestedField(u.Object, testNow.Add(-48*time.Hour).Format(time.RFC3339), "status", "completed"))
		}
	}
	// The v1 operator fails each backup as soon as it is created.
	c, workdir := planned(t, objs, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "DatabaseClusterBackup" {
				require.NoError(t, unstructured.SetNestedField(u.Object, "Failed", "status", "state"))
			}
			return c.Create(ctx, obj, opts...)
		},
	})

	start := time.Now()
	_, _, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir, "--take-backups", "--backup-timeout", "30s")
	require.ErrorContains(t, err, "failed; look at it with kubectl describe")
	assert.Less(t, time.Since(start), 20*time.Second, "a failed backup ends the wait at once")
}

func TestPrepareResumesAfterACrash(t *testing.T) {
	t.Parallel()
	c, workdir := planned(t, migratable(t))
	before := versions(t, c)

	a := migrationApp(c)
	a.faults = func() (steps.Faults, error) { return steps.ParseFaults("crash-after:prepare/export") }
	a.exit = func(code int) { panic(crashed(code)) }
	func() {
		defer func() {
			assert.Equal(t, crashed(steps.ExitCrash), recover())
		}()
		_, _, _ = executeIn(t, a, "", "prepare", "--workdir", workdir)
	}()
	p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	assert.False(t, p.PhaseDone(state.PhasePrepare))
	assert.True(t, p.Export.IsZero(), "the export is not stored yet")

	stdout, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir, "--break-lock")
	require.NoError(t, err, stderr)
	assert.Equal(t, 4, strings.Count(stdout, "done earlier"), stdout)
	p, err = state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, state.StatePrepared, p.State)
	assert.False(t, p.Export.IsZero())
	assert.Equal(t, before, versions(t, c))
}

type crashed int

func TestPreparePreconditions(t *testing.T) {
	t.Parallel()

	t.Run("no plan", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, migratable(t)...)
		_, _, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", filepath.Join(t.TempDir(), "w"))
		require.ErrorIs(t, err, report.ErrPrecondition)
		assert.ErrorContains(t, err, "run plan first")
	})
	t.Run("plan changed", func(t *testing.T) {
		t.Parallel()
		c, workdir := planned(t, migratable(t))
		p := filepath.Join(workdir, planfile.PlanDir, planfile.ActionsFile)
		require.NoError(t, os.WriteFile(p, []byte("[]\n"), 0o600))
		_, _, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
		require.ErrorIs(t, err, report.ErrPrecondition)
		assert.ErrorContains(t, err, "changed since plan wrote it")
	})
	t.Run("a database added", func(t *testing.T) {
		t.Parallel()
		c, workdir := planned(t, migratable(t))
		dc := v1test.Fixture(t, "dc-psmdb.yaml")
		dc.SetResourceVersion("")
		require.NoError(t, c.Create(t.Context(), dc))
		_, _, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
		require.ErrorIs(t, err, report.ErrBlocked)
		assert.ErrorContains(t, err, "added: everest/mig-psmdb")
	})
	t.Run("a chart tampered with, and its source too", func(t *testing.T) {
		t.Parallel()
		c, workdir := planned(t, migratable(t))
		lock, _, err := planfile.ReadLock(workdir)
		require.NoError(t, err)
		chart := lock.Extensions[0].Path(workdir)
		require.NoError(t, os.WriteFile(chart, []byte("tampered"), 0o600))
		a := migrationApp(c)
		a.pull = func(_ context.Context, workdir string, l planfile.ChartLock) error {
			return os.WriteFile(l.Path(workdir), []byte("republished"), 0o600)
		}
		_, _, err = executeIn(t, a, "", "prepare", "--workdir", workdir)
		require.ErrorIs(t, err, planfile.ErrChartDigest)
		require.ErrorContains(t, err, "its source changed since plan. Run plan again")
	})
}

func TestPrepareTamperedChartPulledAgain(t *testing.T) {
	t.Parallel()
	c, workdir := planned(t, migratable(t))
	lock, _, err := planfile.ReadLock(workdir)
	require.NoError(t, err)
	chart := lock.Extensions[0].Path(workdir)
	original, err := os.ReadFile(chart) //nolint:gosec // the test's file
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(chart, []byte("tampered"), 0o600))

	a := migrationApp(c)
	pulled := 0
	a.pull = func(_ context.Context, workdir string, l planfile.ChartLock) error {
		pulled++
		return os.WriteFile(l.Path(workdir), original, 0o600) //nolint:gosec // the test's work directory
	}
	stdout, stderr, err := executeIn(t, a, "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)
	assert.Equal(t, 1, pulled, "the chart that isn't the one plan pinned is pulled again")
	assert.Contains(t, stdout, "the lockfile says")
}

func TestPrepareAfterPlanAgain(t *testing.T) {
	t.Parallel()
	c, workdir := planned(t, migratable(t))
	_, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)
	first, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)

	// A new plan, of another core chart: prepare starts over.
	args := planArgs(t, workdir)
	args[len(args)-1] = coreChart(t)
	stdout, stderr, err := run(t, migrationApp(c), args...)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "prepare ran with the previous plan")
	_, lockSHA, err := planfile.ReadLock(workdir)
	require.NoError(t, err)
	require.NotEqual(t, first.LockSHA256, lockSHA)

	stdout, stderr, err = executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)
	assert.NotContains(t, stdout, "done earlier")
	p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, first.MigrationID, p.MigrationID)
	assert.Equal(t, lockSHA, p.LockSHA256)
}

func TestPrepareAfterRollback(t *testing.T) {
	t.Parallel()
	c, workdir := planned(t, migratable(t))
	_, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)
	progress := state.NewStore(c, defaultNamespace)
	first, err := progress.Load(t.Context())
	require.NoError(t, err)

	// What rollback leaves: no ledger, state rolled-back.
	_, err = progress.Update(t.Context(), func(p *state.Progress) error {
		p.State, p.Ledger = state.StateRolledBack, state.BlobRef{}
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(workdir, state.LedgerFile)))

	stdout, stderr, err := executeIn(t, migrationApp(c), "", "prepare", "--workdir", workdir)
	require.NoError(t, err, stderr)
	assert.NotContains(t, stdout, "done earlier", "a new migration prepares from scratch")
	p, err := progress.Load(t.Context())
	require.NoError(t, err)
	assert.NotEqual(t, first.MigrationID, p.MigrationID)
	assert.Equal(t, state.StatePrepared, p.State)
	assert.False(t, p.Ledger.IsZero(), "a fresh ledger")
	l, err := state.NewLedgerStore(state.NewBlobStore(c, defaultNamespace), progress, workdir).Load(t.Context())
	require.NoError(t, err)
	assert.NotEmpty(t, l.V1Objects)
}

func TestPullCoreChartByDigest(t *testing.T) {
	t.Parallel()
	ch, err := loader.Load(coreChart(t))
	require.NoError(t, err)
	saved, err := chartutil.Save(ch, t.TempDir())
	require.NoError(t, err)
	archive, err := os.ReadFile(saved) //nolint:gosec // the test's file
	require.NoError(t, err)
	version := ch.Metadata.Version
	srv, digest, _ := v1test.ChartRegistry(t, "charts/"+helmx.CoreChart, version, archive)
	ref := "oci://" + strings.TrimPrefix(srv.URL, "http://") + "/charts/" + helmx.CoreChart

	pull := func(t *testing.T, workdir, digest string) error {
		t.Helper()
		oci, err := providers.NewOCICharts(registry.ClientOptPlainHTTP(),
			registry.ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		)
		require.NoError(t, err)
		oci.CacheDir = filepath.Join(workdir, planfile.ChartsDir)
		c := planfile.ChartLock{Chart: ref, Version: version, IndexDigest: digest, File: planfile.ChartFile(helmx.CoreChart, version)}
		return pullOCIChart(t.Context(), oci, workdir, c)
	}
	t.Run("the digest plan recorded", func(t *testing.T) {
		t.Parallel()
		workdir := t.TempDir()
		require.NoError(t, pull(t, workdir, digest))
		got, err := os.ReadFile(filepath.Join(workdir, planfile.ChartFile(helmx.CoreChart, version))) //nolint:gosec // the test's work directory
		require.NoError(t, err)
		assert.Equal(t, archive, got)
	})
	t.Run("another digest", func(t *testing.T) {
		t.Parallel()
		workdir := t.TempDir()
		err := pull(t, workdir, "sha256:"+strings.Repeat("0", 64))
		require.ErrorIs(t, err, planfile.ErrChartDigest)
		assert.NoFileExists(t, filepath.Join(workdir, planfile.ChartFile(helmx.CoreChart, version)))
	})
}

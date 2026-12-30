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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// migrationApp returns the tool, with its phases, against the fake
// cluster c, choosing provider releases as assessApp does.
func migrationApp(c client.Client) *app {
	a := newApp()
	a.newClient = func(kube.Options) (client.Client, error) { return c, nil }
	a.restConfig = func(kube.Options) (*rest.Config, error) { return &rest.Config{Host: "https://0.0.0.0:6443"}, nil }
	a.clientFor = func(*rest.Config) (client.Client, error) { return c, nil }
	a.endpoint = testEndpoint
	a.now = func() time.Time { return testNow }
	a.terminal = func(any) bool { return false }
	a.faults = func() (steps.Faults, error) { return nil, nil }
	a.exit = func(code int) { panic(fmt.Sprintf("exit %d", code)) }
	a.selection = providers.Options{Window: &contract.Window{Min: "2.0.0-alpha.2", Current: "2.0.0-alpha.2"}}
	a.pull = func(context.Context, string, planfile.ChartLock) error {
		return errors.New("the tests reach no registry")
	}
	a.pmmVersion = func(context.Context, pmm.Server) (string, error) {
		return "", errors.New("no PMM server in this test")
	}
	a.portForward = func(context.Context, *rest.Config, client.Reader, service) (*tunnel, error) {
		return nil, errors.New("no port-forward in this test")
	}
	a.resolves = func(context.Context, string) bool { return false }
	a.discover = func(*rest.Config) (func() error, error) { return func() error { return nil }, nil }
	return a
}

// migratable is the installation of v1test.Rendered without its MongoDB
// database, as ready is, with a backup of each database completed an hour
// before testNow.
func migratable(t *testing.T) []client.Object {
	t.Helper()
	objs := slices.DeleteFunc(v1test.Rendered(t), func(o client.Object) bool {
		u, ok := o.(*unstructured.Unstructured)
		return ok && u.GetName() == "mig-psmdb"
	})
	for _, db := range []string{"mig-pxc", "mig-pg"} {
		objs = append(objs, v1Backup(t, db+"-recent", db, "Succeeded", testNow.Add(-time.Hour)))
	}
	return append(objs, v1test.UsersSecrets()[0])
}

// v1Backup returns a DatabaseClusterBackup of database to the storage
// mig-s3, in state, completed at completed.
func v1Backup(t *testing.T, name, database, st string, completed time.Time) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "everest.percona.com/v1alpha1", "kind": "DatabaseClusterBackup",
		"metadata": map[string]any{"namespace": v1test.DBNamespace, "name": name, "uid": "uid-" + name},
		"spec":     map[string]any{"dbClusterName": database, "backupStorageName": "mig-s3"},
		"status":   map[string]any{"state": st, "completed": completed.UTC().Format(time.RFC3339)},
	}}
	return u
}

// providerCharts returns a directory of the provider charts of the
// fixtures, each with templates that render its Provider and BackupClass
// as the real charts do, and the chart of monitoring-pmm 0.1.2, the
// release the fixture index has stamped, with the template of its
// MonitoringClass.
func providerCharts(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(chartsFixture)))
	fixtures := map[string][2]string{
		"provider-percona-xtradb-cluster": {"provider-pxc.yaml", "backupclass-pxc.yaml"},
		"provider-percona-server-mongodb": {"provider-psmdb.yaml", "backupclass-psmdb.yaml"},
		"provider-percona-postgresql":     {"provider-pg.yaml", "backupclass-pg.yaml"},
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		for prefix, files := range fixtures {
			if len(e.Name()) <= len(prefix) || e.Name()[:len(prefix)+1] != prefix+"-" {
				continue
			}
			templates := filepath.Join(dir, e.Name(), "templates")
			require.NoError(t, os.MkdirAll(templates, 0o750))
			for _, f := range []string{"../convert/instance/testdata/" + files[0], "../convert/backup/testdata/" + files[1]} {
				b, err := os.ReadFile(f) //nolint:gosec // a fixture
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(templates, filepath.Base(f)), b, 0o600)) //nolint:gosec // a test directory
			}
		}
	}
	pmm := filepath.Join(dir, "monitoring-pmm-0.1.2")
	require.NoError(t, os.MkdirAll(filepath.Join(pmm, "templates"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(pmm, "Chart.yaml"),
		[]byte("apiVersion: v2\nname: monitoring-pmm\nversion: 0.1.2\n"), 0o600,
	))
	b, err := os.ReadFile("../convert/monitoring/testdata/monitoringclass-pmm.yaml")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(pmm, "templates", "monitoringclass-pmm.yaml"), b, 0o600)) //nolint:gosec // a test directory
	return dir
}

// coreChart writes a chart openeverest 2.0.0-alpha.2 and returns its
// directory.
func coreChart(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), helmx.CoreChart)
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Chart.yaml"),
		[]byte("apiVersion: v2\nname: openeverest\nversion: 2.0.0-alpha.2\nappVersion: 2.0.0-alpha.2\n"), 0o600,
	))
	return dir
}

// planArgs are the arguments of plan in the tests. They pin
// provider-percona-postgresql 0.8.0, the fixtures' newest release, below
// the floor of 0.8.1 (provider-percona-postgresql#152), as a user who
// accepts the risk does. The core chart is the last argument.
func planArgs(t *testing.T, workdir string) []string {
	t.Helper()
	return []string{
		"plan", "--workdir", workdir, "--index", indexFixture, "--charts", providerCharts(t), "--provider", "postgresql=0.8.0",
		"--core-chart", coreChart(t),
	}
}

func TestPlan(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, migratable(t)...)
	workdir := filepath.Join(t.TempDir(), "workdir")

	stdout, stderr, err := run(t, migrationApp(c), planArgs(t, workdir)...)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "OpenEverest v1 1.17.1 to v2 2.0.0-alpha.2")
	assert.Contains(t, stdout, "Warning, engine postgresql (ProviderPinBelowFloor): ", "plan warns of the pin below the floor")
	assert.Contains(t, stdout, "Warning, everest/mig-pxc (BufferPoolExceedsMemory): innodb_buffer_pool_size in its MySQL "+
		"configuration is 1398838681 bytes (1.3GiB), v1's for a PXC cluster below 8G, which doesn't fit its memory limit of 1G.",
		"plan warns of v1's buffer pool on a 1G PXC database (#4118)",
	)
	assert.Contains(t, stdout, "\n  Remedy: Before upgrading, in v1, raise the database's memory limit to at least 2G, ",
		"plan gives the remedy of a warning",
	)
	assert.Contains(t, stdout, "everest/mig-pxc")
	assert.Contains(t, stdout, "Next: openeverest-v1-to-v2 prepare")

	lock, _, err := planfile.ReadLock(workdir)
	require.NoError(t, err)
	assert.Equal(t, v1Cluster(), lock.Cluster)
	require.Len(t, lock.Extensions, 2)
	assert.Equal(t, "0.6.0", lock.Extensions[0].Version)
	assert.Equal(t, "0.8.0", lock.Extensions[1].Version)
	for _, ch := range lock.Charts() {
		require.NoError(t, planfile.VerifyChart(workdir, ch))
	}
	p, sum, err := planfile.ReadPlan(workdir)
	require.NoError(t, err)
	assert.Equal(t, lock.PlanSHA256, sum)
	assert.Len(t, p.Instances, 2)

	var summary planfile.Summary
	r, err := report.Read(workdir, "plan", v1Cluster(), &summary)
	require.NoError(t, err)
	assert.Equal(t, report.Succeeded, r.Result)
	assert.Equal(t, 2, summary.Databases)

	_, err = state.NewStore(c, defaultNamespace).Load(t.Context())
	require.ErrorIs(t, err, state.ErrNoProgress, "plan changes nothing")
}

func TestPlanJSON(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, migratable(t)...)
	workdir := filepath.Join(t.TempDir(), "workdir")

	stdout, stderr, err := run(t, migrationApp(c), append(planArgs(t, workdir), "--json")...)
	require.NoError(t, err, stderr)
	var s planfile.Summary
	require.NoError(t, json.Unmarshal([]byte(stdout), &s))
	assert.Equal(t, 2, s.Databases)
	assert.Positive(t, s.Actions)
}

func TestPlanBlocked(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, set(t, migratable(t), "mig-pxc", true, "spec", "paused")...)
	workdir := filepath.Join(t.TempDir(), "workdir")

	stdout, _, err := run(t, migrationApp(c), planArgs(t, workdir)...)
	require.ErrorIs(t, err, report.ErrBlocked)
	assert.Equal(t, ExitBlocked, ExitStatus(err))
	assert.Contains(t, stdout, "Paused", "the blockers, as assess shows them")
	assert.NoFileExists(t, filepath.Join(workdir, planfile.LockFile))

	stdout, _, err = run(t, migrationApp(c), append(planArgs(t, workdir), "--json")...)
	require.ErrorIs(t, err, report.ErrBlocked)
	var a assess.Assessment
	require.NoError(t, json.Unmarshal([]byte(stdout), &a), "--json prints the assessment")
	assert.True(t, a.Blocked)
}

// TestPlanAsksThePMMServer runs plan on a database monitored by a PMM 2
// server, and a PMM 3 one: plan's gate asks the server, as assess does.
// PMM 2 monitoring blocks; PMM 3 monitoring is taken over by
// monitoring-pmm 0.1.2, which the lock pins.
func TestPlanAsksThePMMServer(t *testing.T) {
	t.Parallel()
	t.Run("2.44.1", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, monitoredPXC(t, pmmVersionServer(t, "2.44.1").URL, true)...)
		a := migrationApp(c)
		a.pmmVersion = pmm.Version
		workdir := filepath.Join(t.TempDir(), "workdir")

		stdout, _, err := run(t, a, append(planArgs(t, workdir), "--json")...)
		require.ErrorIs(t, err, report.ErrBlocked)
		var got assess.Assessment
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		assert.Equal(t, "2.44.1", got.PMMServers["everest/mig-pmm"].Version)
		var codes []assess.Code
		for _, d := range got.Databases {
			for _, f := range d.Findings {
				if f.Code == assess.PMM2Monitoring || f.Code == assess.PMMVersionUnknown {
					codes = append(codes, f.Code)
				}
			}
		}
		assert.Equal(t, []assess.Code{assess.PMM2Monitoring}, codes)
		assert.NoFileExists(t, filepath.Join(workdir, planfile.LockFile))
	})
	t.Run("3.4.1", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, monitoredPXC(t, pmmVersionServer(t, "3.4.1").URL, true)...)
		a := migrationApp(c)
		a.pmmVersion = pmm.Version
		workdir := filepath.Join(t.TempDir(), "workdir")

		stdout, stderr, err := run(t, a, planArgs(t, workdir)...)
		require.NoError(t, err, stderr)
		assert.NotContains(t, stdout, string(assess.PMMVersionUnknown), "the PMM server answered")
		lock, _, err := planfile.ReadLock(workdir)
		require.NoError(t, err)
		i := slices.IndexFunc(lock.Extensions, func(l planfile.ChartLock) bool { return l.Extension == string(providers.PMM) })
		require.GreaterOrEqual(t, i, 0, "the lock pins monitoring-pmm")
		assert.Equal(t, "monitoring-pmm", lock.Extensions[i].Release)
		assert.Equal(t, "0.1.2", lock.Extensions[i].Version)
		p, _, err := planfile.ReadPlan(workdir)
		require.NoError(t, err)
		require.Len(t, p.MonitoringDestinations, 1, "switch creates the MonitoringDestination of mig-pmm")
		for _, in := range p.Instances {
			if in.GetName() != "mig-pxc" {
				continue
			}
			dests, _, _ := unstructured.NestedSlice(in.Object, "spec", "monitoring", "destinations")
			assert.Len(t, dests, 1, "the Instance of mig-pxc keeps its monitoring")
		}
	})
}

// TestPlanHoldsBackPostgreSQL runs plan without the pin of planArgs:
// provider-percona-postgresql 0.8.0 is below the floor, so plan blocks the
// PostgreSQL database.
func TestPlanHoldsBackPostgreSQL(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, migratable(t)...)
	workdir := filepath.Join(t.TempDir(), "workdir")
	args := slices.DeleteFunc(planArgs(t, workdir), func(a string) bool { return a == "--provider" || a == "postgresql=0.8.0" })

	stdout, _, err := run(t, migrationApp(c), append(args, "--json")...)
	require.ErrorIs(t, err, report.ErrBlocked)
	var a assess.Assessment
	require.NoError(t, json.Unmarshal([]byte(stdout), &a))
	var codes []assess.Code
	for _, e := range a.Engines {
		if e.Engine != inventory.EnginePostgreSQL {
			continue
		}
		for _, f := range e.Findings {
			codes = append(codes, f.Code)
		}
	}
	assert.Equal(t, []assess.Code{assess.NoProviderRelease}, codes)
	assert.NoFileExists(t, filepath.Join(workdir, planfile.LockFile))
}

func TestPlanAfterSwitch(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, migratable(t)...)
	_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
		p.Cluster = v1Cluster()
		p.Phase(state.PhaseSwitch).State = state.StepRunning
		return nil
	})
	require.NoError(t, err)

	_, _, err = run(t, migrationApp(c), planArgs(t, filepath.Join(t.TempDir(), "workdir"))...)
	require.ErrorIs(t, err, report.ErrPrecondition)
	assert.ErrorContains(t, err, "switch has started")
}

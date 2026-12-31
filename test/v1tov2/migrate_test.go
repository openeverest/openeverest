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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/adopt"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/cli"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// The lanes of the scenarios that change v1 for good. Each needs a cluster
// of its own: E2E_LANE selects one, and the scenarios of the other lanes
// skip.
const (
	laneFullSmoke    = "full-smoke"
	laneEngines      = "engines"
	laneAdoptFaults  = "adopt-faults"
	laneAdoptPartial = "adopt-partial"
)

//nolint:gochecknoinits // adds this file's lanes to the suite's.
func init() {
	framework.Lanes[laneFullSmoke] = "run --yes then run --finalize on the whole installation: adopt, finalize, the platform, v1's backups"
	framework.Lanes[laneEngines] = "adopt one database at a time, each in a subtest named after it, which E2E_RUN can select"
	framework.Lanes[laneAdoptFaults] = "adopt --all crashed at its riskiest points, and resumed after each crash"
	framework.Lanes[laneAdoptPartial] = "adopt's refusals, adopt --continue-on-error, and finalize --drop-unadopted"
}

// The v2 kinds the scenarios check.
//
//nolint:gochecknoglobals // constants.
var (
	instanceGVK     = schema.GroupVersionKind{Group: "core.openeverest.io", Version: "v1", Kind: "Instance"}
	backupGVK       = schema.GroupVersionKind{Group: "backup.openeverest.io", Version: "v1", Kind: "Backup"}
	backupImportGVK = schema.GroupVersionKind{Group: "backup.openeverest.io", Version: "v1", Kind: "BackupImport"}
	restoreGVK      = schema.GroupVersionKind{Group: "backup.openeverest.io", Version: "v1", Kind: "Restore"}
)

// migrationTool returns the tool with the work directory the whole
// migration shares: adopt and finalize read the plan prepare wrote.
func migrationTool(t *testing.T) *framework.Tool {
	t.Helper()
	dir := filepath.Join(cfg.Artifacts, "workdirs", "migration")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	return &framework.Tool{Path: toolPath, Cluster: cluster, Workdir: dir, Args: cfg.ToolArgs, Index: cfg.Index, Charts: cfg.Charts, Timeout: adoptToolTimeout}
}

// adoptToolTimeout bounds a run of the tool that adopts every database:
// one after the other, each may wait for its takeover up to 20 minutes,
// and a single-node PXC can take most of that to recover from the roll.
const adoptToolTimeout = 40 * time.Minute

// pgProviderVersion is the PostgreSQL provider release the lanes pin with
// --provider: E2E_PG_PROVIDER, by default 0.10.0. The pin keeps every lane
// on the same release whichever the Plugin Hub index offers, and lets
// E2E_PG_PROVIDER test a build of the provider.
func pgProviderVersion() string {
	return cmp.Or(os.Getenv("E2E_PG_PROVIDER"), "0.10.0")
}

// providerPins returns the --provider flags of the plan: the PostgreSQL
// provider's, when the installation has a PostgreSQL database.
func providerPins() []string {
	if slices.ContainsFunc(installation.Databases, func(d *framework.Database) bool { return d.Engine == framework.PostgreSQL }) {
		return []string{"--provider", "postgresql=" + pgProviderVersion()}
	}
	return nil
}

// singleNodeOutage is the longest outage adopt may cause a database with
// one replica, while it replaces the pod.
const singleNodeOutage = 3 * time.Minute

// singleNodeStray is how many writes a database with one replica may
// reject around the replacement of a pod, outside an outage: a connection
// the proxy or the server drops as it goes.
const singleNodeStray = 3

// checkAdoptOutages checks what the writers of dbs saw while adopt ran,
// against a budget by topology, which the plan of the run records: no
// failed write for a database with more than one replica, which adopt
// must roll without an outage; for one with a single replica, at most one
// outage of up to singleNodeOutage per pod the plan says adopt rolls.
func checkAdoptOutages(ctx context.Context, t *testing.T, tool *framework.Tool, dbs []*framework.Database, stats map[string]framework.WriterStats) {
	t.Helper()
	plans := planByKey(readPlan(t, tool))
	framework.CheckOutages(t, dbs, stats, func(d *framework.Database) framework.Budget {
		dp, ok := plans[d.Key()]
		if !ok || !dp.Restarts.SingleReplica {
			return framework.Budget{}
		}
		// The outages bound the share of failed writes: one per pod
		// rolled, each within singleNodeOutage.
		return framework.Budget{Outage: singleNodeOutage, Stray: singleNodeStray, ErrorRate: 1}
	})
	for _, d := range dbs {
		dp, ok := plans[d.Key()]
		if !ok || !dp.Restarts.SingleReplica {
			continue
		}
		n := len(stats[d.Key()].Outages)
		if d.Engine == framework.PXC {
			n -= garbdCrashOutages(ctx, t, d, stats[d.Key()].Outages)
			n -= proxyMonitorOutages(ctx, t, d, stats[d.Key()].Outages)
		}
		if n > dp.Restarts.Pods {
			t.Errorf("writer %s: %d outages, more than the %d pods adopt rolls", d.Key(), n, dp.Restarts.Pods)
		}
	}
}

// garbdCrashIssue is garbd segfaulting as a PXC backup ends, which blocks
// the writes of a single-node cluster until evs.suspect_timeout.
const garbdCrashIssue = "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/101"

// garbdCrashWindow is how long after garbd crashes the outage it causes
// starts, at the latest: the writer sees the next write fail.
const garbdCrashWindow = 15 * time.Second

// garbdAftermath is how long after garbd crashes the PXC node's own
// exit counts as its aftermath: seen once 85s after, with the operator
// recovering the cluster from a full crash.
const garbdAftermath = 3 * time.Minute

// garbdCrashed matches the backup script's report of garbd crashing:
// SIGSEGV (139) or SIGABRT (134, "free(): invalid pointer").
var garbdCrashed = regexp.MustCompile(`garbd exited with 13[49]`)

// garbdCrashOutages returns how many of the outages of the PXC database d
// a backup Job's garbd crashing caused (#101): those that start within
// garbdCrashWindow of a backup pod of d failing with garbdCrashed, and
// those that start within garbdCrashWindow of a PXC container of d
// exiting within garbdAftermath after such a crash. Those aren't
// adopt's, so they don't count against its budget.
func garbdCrashOutages(ctx context.Context, t *testing.T, d *framework.Database, outages []framework.Outage) int {
	t.Helper()
	pods := &corev1.PodList{}
	if err := cluster.Client.List(ctx, pods, client.InNamespace(d.Namespace)); err != nil {
		t.Logf("%s: list the backup pods: %v", d.Key(), err)
		return 0
	}
	var crashes []time.Time
	for _, p := range pods.Items {
		if !strings.HasPrefix(p.Name, "xb-"+d.Name+"-") {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			term := cs.State.Terminated
			if term == nil || term.ExitCode == 0 {
				continue
			}
			logs, err := cluster.Kubectl(ctx, "logs", "-n", d.Namespace, p.Name, "-c", cs.Name)
			if err == nil && garbdCrashed.MatchString(logs) {
				crashes = append(crashes, term.FinishedAt.Time)
			}
		}
	}
	exits := nodeExitsAfter(pods.Items, d, crashes)
	n := 0
	for _, o := range outages {
		if at, ok := startsNear(o, crashes, time.Second); ok {
			t.Logf("expected external failure, %s: %s: the outage of %s from %s follows garbd crashing at %s",
				garbdCrashIssue, d.Key(), o.Duration.Round(time.Second), o.Start.Format(time.TimeOnly), at.Format(time.TimeOnly),
			)
			n++
		} else if at, ok := startsNear(o, exits, garbdCrashWindow); ok {
			t.Logf("expected external failure, %s: %s: the outage of %s from %s follows the PXC node exiting at %s, after garbd crashed",
				garbdCrashIssue, d.Key(), o.Duration.Round(time.Second), o.Start.Format(time.TimeOnly), at.Format(time.TimeOnly),
			)
			n++
		}
	}
	return n
}

// nodeExitsAfter returns when the pxc containers of d's PXC pods last
// exited, if within garbdAftermath after one of crashes.
func nodeExitsAfter(pods []corev1.Pod, d *framework.Database, crashes []time.Time) []time.Time {
	var out []time.Time
	for _, p := range pods {
		if !strings.HasPrefix(p.Name, d.Name+"-pxc-") {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			last := cs.LastTerminationState.Terminated
			if cs.Name != "pxc" || last == nil {
				continue
			}
			at := last.FinishedAt.Time
			if slices.ContainsFunc(crashes, func(c time.Time) bool { return at.After(c) && at.Before(c.Add(garbdAftermath)) }) {
				out = append(out, at)
			}
		}
	}
	return out
}

// startsNear returns the time of times the outage o starts from lead
// before to garbdCrashWindow after, and whether there is one. A process
// that dies refuses writes as it shuts down, before it exits.
func startsNear(o framework.Outage, times []time.Time, lead time.Duration) (time.Time, bool) {
	for _, at := range times {
		if !o.Start.Before(at.Add(-lead)) && o.Start.Before(at.Add(garbdCrashWindow)) {
			return at, true
		}
	}
	return time.Time{}, false
}

// proxyMonitorIssue is the pxc-monit sidecar of a ProxySQL pod restarting
// once the PXC pod it watches is replaced, which takes the proxy out of
// its Service.
const proxyMonitorIssue = "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/103"

// proxyMonitorWindow is how far from the last restart of a ProxySQL
// sidecar the outage it causes starts, at most: the sidecar may have
// restarted more than once, and the pod reports only its last restart.
const proxyMonitorWindow = 30 * time.Second

// proxyMonitorOutage is how long the outage a ProxySQL sidecar's restart
// causes lasts, at most: the restart, and the pod's readiness probe.
const proxyMonitorOutage = 30 * time.Second

// proxyMonitorOutages returns how many of the outages of the PXC database
// d behind ProxySQL a sidecar of its ProxySQL pod restarting caused
// (#103): one at most, of at most proxyMonitorOutage, starting within
// proxyMonitorWindow of the last restart of the pod's pxc-monit or
// proxysql-monit. Those aren't adopt's, so they don't count against its
// budget.
func proxyMonitorOutages(ctx context.Context, t *testing.T, d *framework.Database, outages []framework.Outage) int {
	t.Helper()
	if d.Proxy != "proxysql" {
		return 0
	}
	pod := &corev1.Pod{}
	if err := cluster.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: d.Name + "-proxysql-0"}, pod); err != nil {
		t.Logf("%s: get the ProxySQL pod: %v", d.Key(), err)
		return 0
	}
	for _, cs := range pod.Status.ContainerStatuses {
		last := cs.LastTerminationState.Terminated
		if (cs.Name != "pxc-monit" && cs.Name != "proxysql-monit") || cs.RestartCount == 0 || last == nil {
			continue
		}
		at := last.FinishedAt.Time
		for _, o := range outages {
			if o.Duration <= proxyMonitorOutage && o.Start.After(at.Add(-proxyMonitorWindow)) && o.Start.Before(at.Add(proxyMonitorWindow)) {
				t.Logf("expected external failure, %s: %s: the outage of %s from %s follows %s restarting (%d times, last at %s)",
					proxyMonitorIssue, d.Key(), o.Duration.Round(time.Second), o.Start.Format(time.TimeOnly), cs.Name, cs.RestartCount, at.Format(time.TimeOnly),
				)
				return 1
			}
		}
	}
	return 0
}

// readPlan reads the plan the migration's runs share.
func readPlan(t *testing.T, tool *framework.Tool) *planfile.Plan {
	t.Helper()
	p, _, err := planfile.ReadPlan(tool.Workdir)
	require.NoError(t, err, "read the plan")
	return p
}

// planByKey returns the plan of each database of p, by namespace/name.
func planByKey(p *planfile.Plan) map[string]planfile.DatabasePlan {
	out := make(map[string]planfile.DatabasePlan, len(p.Databases))
	for _, dp := range p.Databases {
		out[dp.Key()] = dp
	}
	return out
}

// switchToV2 runs the phases up to switch, with a writer on every
// database, and checks they changed no database: no pod replaced or
// restarted, every identity, credential and row kept.
func switchToV2(ctx context.Context, t *testing.T, tool *framework.Tool) {
	t.Helper()
	ns := &corev1.Namespace{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Name: framework.SystemNamespace}, ns))
	baselineSystemNamespaceUID = ns.UID

	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name()+"-switch", 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	args := append([]string{"run", "--yes", "--until", "switch", "--core-chart", coreChart(ctx, t).Path}, providerPins()...)
	res, err := tool.Run(ctx, args...)
	require.NoError(t, err)
	writeArtifact(t, "run-until-switch.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())
	checkCoreImages(ctx, t)
	checkMonitoringSwitched(ctx, t, tool)

	stats := writers.Stop()
	framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	after, err := framework.TakeSnapshot(ctx, cluster, installation.Databases, installation.Rows)
	require.NoError(t, err)
	assert.Empty(t, framework.Diff(baseline, after, framework.KeptAll), "switch must not touch a database")
	baseline = after
}

// pmmTokenKeys are the keys of the PMM server's token in the users Secret
// of PXC and PSMDB, which the provider removes once the database is
// unmonitored.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var pmmTokenKeys = []string{"pmmservertoken", "PMM_SERVER_TOKEN"}

// TestMigrate is full-smoke: run --yes on the whole installation, then run
// --yes --finalize, with a writer on every database. Every pod is replaced
// at most once, and only by adopt; the data, credentials and endpoints
// work; every Instance is Ready; the first v2 backup succeeds and a v1
// backup restores through the Backup adopt converted it to. finalize,
// with --remove-olm-crds when v1 installed OLM, interrupts no database
// and changes nothing but what it removes of v1, and nothing of v1
// remains. Each schedule converted from v1 then runs, and its first
// backup succeeds. The v1
// accounts log in to v2 with their passwords and reach what they did,
// with the full profile's RBAC policy translated, and monitoring-pmm takes
// v1's PMM 3 monitoring over: each monitored database's MonitoringBinding
// is Ready, and its pmm-clients are connected to the same PMM server.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestMigrate(t *testing.T) {
	framework.Lane(t, cfg, laneFullSmoke)
	ctx := context.Background()
	tool := migrationTool(t)
	platform := recordPlatform(ctx, t)

	switchToV2(ctx, t, tool)

	watcher := watchPods(ctx, t, installation.Databases)
	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name()+"-adopt", 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	// Without --finalize, run stops after adopt.
	res, err := tool.Run(ctx, "run", "--yes")
	require.NoError(t, err)
	writeArtifact(t, "run.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())

	stats := writers.Stop()
	replaced := watcher.Stop()
	checkAdoptOutages(ctx, t, tool, installation.Databases, stats)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	checkAdopted(ctx, t, installation.Databases, readAdoptReport(t, tool), replaced)

	t.Run("finalize", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		finalizeAndCheck(ctx, t, tool, removeOLMCRDs(t, tool))
	})
	t.Run("v1 is gone", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		checkV1Gone(ctx, t)
	})
	t.Run("first scheduled backup", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		checkScheduledBackups(ctx, t)
	})
	t.Run("platform", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		platform.check(ctx, t)
	})
	t.Run("v1 backups restore", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		for _, d := range installation.Databases {
			if d.BackupStorage != "" {
				checkV1Restore(ctx, t, d)
			}
		}
	})
}

// removeOLMCRDs reports whether v1 installed OLM, as plan recorded it in
// the lock: finalize may then remove OLM's CRDs.
func removeOLMCRDs(t *testing.T, tool *framework.Tool) bool {
	t.Helper()
	lock, _, err := planfile.ReadLock(tool.Workdir)
	require.NoError(t, err, "read the lock")
	if !lock.V1.OLMInstalledByV1 {
		t.Logf("v1 didn't install OLM: finalize keeps its CRDs")
	}
	return lock.V1.OLMInstalledByV1
}

// finalizeAndCheck runs run --yes --finalize, with --remove-olm-crds when
// removeOLM, and a writer on every database. finalize must interrupt no
// database, and change nothing in the cluster but what it removes of v1:
// it orphans what v1's objects own, so it garbage-collects nothing.
func finalizeAndCheck(ctx context.Context, t *testing.T, tool *framework.Tool, removeOLM bool) {
	t.Helper()
	olm := olmClusterRoles(ctx, t)
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	args := []string{"run", "--yes", "--finalize"}
	if removeOLM {
		args = append(args, "--remove-olm-crds")
	}
	res, err := tool.Run(ctx, args...)
	require.NoError(t, err)
	writeArtifact(t, "run-finalize.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())

	stats := writers.Stop()
	framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	if !removeOLM {
		olm = nil
	}
	framework.AssertUnchanged(ctx, t, before, framework.KeptAll, finalizeAllowed(olm)...)
	if removeOLM {
		checkOLMGone(ctx, t)
	}
}

// TestMigrateEngines adopts the databases one at a time, each in a
// subtest named after it, which is the engine lane: E2E_LANE=engines
// E2E_RUN=TestMigrateEngines/psmdb-sharded runs that lane alone. The
// other databases keep running under v1's handover state meanwhile, and
// adopting one changes nothing of the others, nor anything else in the
// cluster but the objects of the database adopted. After them, a PostgreSQL
// database nothing writes to, made for the lane, is adopted: without a
// transaction committed after the handover (#4049). Before switch, the
// lane deletes a v1 backup keeping its data, and a database keeping its
// backups: adopt converts neither, though an import of the storage finds
// both (#4068).
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestMigrateEngines(t *testing.T) {
	framework.Lane(t, cfg, laneEngines)
	ctx := context.Background()
	tool := migrationTool(t)
	idle := idlePG()
	createIdle(ctx, t, idle)
	left := createLeftovers(ctx, t)
	switchToV2(ctx, t, tool)

	reports := make(map[string]adopt.Result)
	for _, d := range installation.Databases {
		t.Run(d.Name, func(t *testing.T) { //nolint:paralleltest // adoptions run in turn.
			dbs := []*framework.Database{d}
			if d.PITR {
				writeMarker(ctx, t, d, m0)
			}
			others := slices.DeleteFunc(slices.Clone(installation.Databases), func(o *framework.Database) bool { return o == d })
			before := framework.Capture(ctx, t, cluster, others, installation.Rows, cfg.Artifacts)
			watcher := watchPods(ctx, t, dbs)
			writers := framework.StartWriters(ctx, cluster, dbs, t.Name(), 2*time.Second)
			t.Cleanup(func() { writers.Stop() })
			require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

			res, err := tool.Run(ctx, "adopt", d.Key(), "--yes")
			require.NoError(t, err)
			writeArtifact(t, "adopt.txt", res.String())
			require.Equal(t, 0, res.ExitCode, res.String())

			stats := writers.Stop()
			replaced := watcher.Stop()
			checkAdoptOutages(ctx, t, tool, dbs, stats)
			require.NoError(t, framework.VerifyWrites(ctx, cluster, dbs, stats))
			report := readAdoptReport(t, tool)
			maps.Copy(reports, report)
			checkAdopted(ctx, t, dbs, report, replaced)
			framework.AssertUnchanged(ctx, t, before, framework.KeptAll, adoptAllowed(d)...)
		})
	}
	// Then a database nothing writes to, whose adoption mustn't wait for
	// a transaction to commit.
	t.Run(idle.Name, func(t *testing.T) { //nolint:paralleltest // adoptions run in turn.
		checkIdleAdoption(ctx, t, tool, idle)
	})
	// adopt brought over only what v1 listed.
	t.Run("v1's leftovers aren't converted", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		checkLeftoversNotConverted(ctx, t, left)
	})
	// Then the restores of v1's backups, each into a database of its own,
	// deleted once checked: before point-in-time recovery, whose PXC
	// restore the provider refuses (#97).
	t.Run("v1 backups restore", func(t *testing.T) { //nolint:paralleltest // restores run in turn.
		for _, d := range installation.Databases {
			if d.BackupStorage != "" {
				checkV1Restore(ctx, t, d)
			}
		}
	})
	// Last, point-in-time recovery, on every database at once: each waits
	// for logs to reach the storage.
	t.Run("point-in-time recovery", func(t *testing.T) { //nolint:paralleltest // its subtests run in parallel.
		for _, d := range installation.Databases {
			if !d.PITR || d.BackupStorage == "" {
				continue
			}
			t.Run(d.Name, func(t *testing.T) {
				t.Parallel()
				shortenOplogSpan(ctx, t, d)
				checkPITR(ctx, t, d, reports[d.Key()])
			})
		}
	})
	// A converted backup deleted, which v2's provider must not mirror
	// back from the operator's backup of v1's data.
	t.Run("a deleted converted backup stays deleted", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		checkDeletedStaysDeleted(ctx, t, left)
	})
	// Last, as a user would import their storages: the import lists the
	// leftovers, and none of the converted backups again.
	t.Run("an import lists v1's backups once", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		checkImportListsOnce(ctx, t, append(slices.Clone(installation.Databases), idle), left)
	})
}

// TestAdoptResumesAfterCrash crashes adopt at its riskiest points, in
// turn, and runs it again after each crash: the handover patch sent but
// not recorded, the provider taking over, the Instance created but not
// recorded. After each crash the cluster must be in a state the next run
// can resume from, and status must not offer rollback. The last run,
// without a fault, must finish every adoption with each pod replaced at
// most once.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestAdoptResumesAfterCrash(t *testing.T) {
	framework.Lane(t, cfg, laneAdoptFaults)
	ctx := context.Background()
	tool := migrationTool(t)
	switchToV2(ctx, t, tool)

	watcher := watchPods(ctx, t, installation.Databases)
	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	// A crashed run leaves the migration lock held until its lease
	// expires, so each run after a crash takes it over, as its user would.
	args := []string{"adopt", "--all", "--yes"}
	for _, step := range []string{adopt.StepHandover, adopt.StepWaitReady, adopt.StepCreateInstance} {
		fault := "crash-mid:adopt/*/*/" + step
		if step == adopt.StepWaitReady {
			fault = "crash-after:adopt/*/*/" + step
		}
		res, err := tool.RunEnv(ctx, []string{framework.FaultEnv(fault)}, args...)
		require.NoError(t, err)
		writeArtifact(t, "adopt-"+strings.NewReplacer(":", "_", "/", "_", "*", "x").Replace(fault)+".txt", res.String())
		require.Equal(t, steps.ExitCrash, res.ExitCode, "%s: %s", fault, res.String())
		checkAfterCrash(ctx, t, tool, step)
		args = []string{"adopt", "--all", "--yes", "--break-lock"}
	}
	res, err := tool.Run(ctx, args...)
	require.NoError(t, err)
	writeArtifact(t, "adopt.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())

	stats := writers.Stop()
	replaced := watcher.Stop()
	checkAdoptOutages(ctx, t, tool, installation.Databases, stats)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	checkAdopted(ctx, t, installation.Databases, nil, replaced)

	instancesReady(ctx, t, installation.Databases)
	res, err = tool.Run(ctx, "finalize", "--yes")
	require.NoError(t, err)
	writeArtifact(t, "finalize.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())
	checkV1Gone(ctx, t)
}

// checkAfterCrash checks the state a crash of adopt in step left:
//
//   - status reads it, and offers no rollback, and lists every database
//     whose Instance exists as past the point of no return;
//   - each custom resource has at most one controller, and only the
//     Instance of its database. The provider's first apply removes the
//     v1 fields adopt gave it: a custom resource the Instance controls
//     soon has none of the paths the plan strips, and PMM off when the
//     Instance has no monitoring. One without its Instance has them all:
//     giving them to the provider changes no spec;
//   - a crash in the handover left exactly one custom resource handed
//     over, and one in create-instance at most one Instance that controls
//     nothing yet: the provider may set the controller before the
//     handover does.
func checkAfterCrash(ctx context.Context, t *testing.T, tool *framework.Tool, step string) {
	t.Helper()
	status := readStatus(ctx, t, tool)
	assert.False(t, status.Rollback.Available, "after a crash in %s, status offers rollback to v1", step)

	var handedOver, notYet []string
	for _, dp := range readPlan(t, tool).Databases {
		d := installation.Database(dp.Key())
		require.NotNil(t, d, "the plan has a database the installation hasn't: %s", dp.Key())
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		if apierrors.IsNotFound(err) {
			in = nil
			cr, err := framework.Get(ctx, cluster.Client, d.UpstreamGVK(), d.Namespace, d.Name)
			require.NoError(t, err, d.Key())
			for _, p := range dp.StripPaths {
				assert.True(t, pointerSet(cr.Object, p), "%s %s has no Instance, and lost %s", cr.GetKind(), d.Key(), p)
			}
		} else {
			require.NoError(t, err, d.Key())
			assert.Contains(t, status.Rollback.PastPointOfNoReturn, d.Key(),
				"after a crash in %s, status doesn't count %s, whose Instance exists, as past the point of no return", step, d.Key(),
			)
		}
		cr, err := framework.Get(ctx, cluster.Client, d.UpstreamGVK(), d.Namespace, d.Name)
		require.NoError(t, err, d.Key())
		controllers := controllerRefs(cr)
		if !assert.LessOrEqual(t, len(controllers), 1, "%s %s has several controllers: %v", cr.GetKind(), d.Key(), controllers) {
			continue
		}
		if len(controllers) == 0 {
			if in != nil {
				notYet = append(notYet, d.Key())
			}
			continue
		}
		if !assert.NotNil(t, in, "%s %s is controlled by %s %s, and has no Instance", cr.GetKind(), d.Key(), controllers[0].Kind, controllers[0].Name) {
			continue
		}
		if !assert.Equal(t, in.GetUID(), controllers[0].UID, "%s %s is controlled by another object than its Instance", cr.GetKind(), d.Key()) {
			continue
		}
		handedOver = append(handedOver, d.Key())
		dests, _, _ := unstructured.NestedSlice(in.Object, "spec", "monitoring", "destinations")
		err = framework.Eventually(ctx, 2*time.Minute, 5*time.Second, d.Key()+": the provider's first apply", func() error {
			cr, err := framework.Get(ctx, cluster.Client, d.UpstreamGVK(), d.Namespace, d.Name)
			if err != nil {
				return err
			}
			for _, p := range dp.StripPaths {
				if pointerSet(cr.Object, p) {
					return fmt.Errorf("%s %s is handed over and still has %s, which the provider's apply removes", cr.GetKind(), d.Key(), p)
				}
			}
			if enabled, _, _ := unstructured.NestedBool(cr.Object, "spec", "pmm", "enabled"); enabled && len(dests) == 0 {
				return fmt.Errorf("%s %s is handed over to an unmonitored Instance, with PMM on", cr.GetKind(), d.Key())
			}
			return nil
		})
		require.NoError(t, err)
	}
	switch step {
	case adopt.StepHandover:
		assert.Len(t, handedOver, 1, "a crash right after the first handover patch: the custom resources handed over")
	case adopt.StepCreateInstance:
		assert.LessOrEqual(t, len(notYet), 1, "a crash in an Instance's creation: the Instances that control nothing yet")
	}
}

// readStatus runs status --json.
func readStatus(ctx context.Context, t *testing.T, tool *framework.Tool) *cli.Status {
	t.Helper()
	res, err := tool.Run(ctx, "status", "--json")
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, res.String())
	s := &cli.Status{}
	require.NoError(t, res.DecodeJSON(s))
	return s
}

// controllerRefs returns the owner references of u that say they are its
// controller.
func controllerRefs(u *unstructured.Unstructured) []metav1.OwnerReference {
	var out []metav1.OwnerReference
	for _, o := range u.GetOwnerReferences() {
		if o.Controller != nil && *o.Controller {
			out = append(out, o)
		}
	}
	return out
}

// pointerSet reports whether the JSON pointer p is set in obj.
func pointerSet(obj map[string]any, p string) bool {
	var cur any = obj
	for tok := range strings.SplitSeq(strings.TrimPrefix(p, "/"), "/") {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[tok]
			if !ok {
				return false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(v) {
				return false
			}
			cur = v[i]
		default:
			return false
		}
	}
	return true
}

// readAdoptReport returns what the last adopt reported, by database.
func readAdoptReport(t *testing.T, tool *framework.Tool) map[string]adopt.Result {
	t.Helper()
	out := make(map[string]adopt.Result)
	for _, d := range readAdoptPayload(t, tool).Databases {
		out[d.Database] = d
	}
	return out
}

// readAdoptPayload returns the payload of the last adopt's report.
func readAdoptPayload(t *testing.T, tool *framework.Tool) cli.AdoptResult {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(tool.Workdir, "adopt.json"))
	require.NoError(t, err, "adopt wrote no report")
	var r struct {
		Payload cli.AdoptResult `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(raw, &r))
	return r.Payload
}

// checkNeverRejected checks the Instance of d never reported its
// configuration rejected: the handover patch must leave the cluster valid,
// as when it strips v1's PITR storage of PXC.
func checkNeverRejected(ctx context.Context, t *testing.T, d *framework.Database) {
	t.Helper()
	var events corev1.EventList
	require.NoError(t, cluster.Client.List(ctx, &events, client.InNamespace(d.Namespace)))
	for _, e := range events.Items {
		if e.InvolvedObject.Kind == "Instance" && e.InvolvedObject.Name == d.Name && strings.Contains(e.Message, `"ConfigurationRejected"`) {
			t.Errorf("%s: %s", d.Key(), e.Message)
		}
	}
}

// maxReplacements returns how many times adopt may replace pod, given as
// <namespace>/<name>: once, for the provider's first apply, and once more
// for a pod of a PostgreSQL database. Its provider moves v1's pgBackRest
// repo to a new slot rather than rewrite a repo WAL is archived to
// (provider-percona-postgresql#173), and retires v1's slot once the new
// one has a backup, which rolls the pods again.
func maxReplacements(dbs []*framework.Database, pod string) int {
	ns, name, _ := strings.Cut(pod, "/")
	for _, d := range dbs {
		if d.Engine == framework.PostgreSQL && d.Namespace == ns && strings.HasPrefix(name, d.Name+"-") {
			return 2
		}
	}
	return 1
}

// checkAdopted checks the databases dbs after their adoption: their
// identity, credentials and rows kept, each pod replaced at most once
// (twice for PostgreSQL, see maxReplacements), the Instance Ready and
// controlling the cluster, the connection details working, their first v2
// backup taken and their v1 backups converted.
// reports is what adopt reported, nil when adopt ran more than once.
func checkAdopted(ctx context.Context, t *testing.T, dbs []*framework.Database, reports map[string]adopt.Result, replaced map[string]int) {
	t.Helper()
	after, err := framework.TakeSnapshot(ctx, cluster, dbs, installation.Rows)
	require.NoError(t, err)
	before := &framework.Snapshot{Databases: map[string]*framework.DatabaseSnapshot{}}
	for _, d := range dbs {
		before.Databases[d.Key()] = baseline.Databases[d.Key()]
	}
	// The operators add keys to the users Secret, such as PG's uri: adopt
	// notes them. A key gone or changed is a failure, the PMM token of a
	// monitored database included: its provider keeps it.
	diffs := slices.DeleteFunc(framework.Diff(before, after, framework.Kept{Identity: true, Credentials: true, Rows: true}), func(d string) bool {
		return strings.Contains(d, "users Secret key ") && strings.HasSuffix(d, " is new")
	})
	assert.Empty(t, diffs)
	for pod, n := range replaced {
		assert.LessOrEqual(t, n, maxReplacements(dbs, pod), "pod %s was replaced %d times", pod, n)
	}
	for _, d := range dbs {
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		require.NoError(t, err, d.Key())
		if msg := conditionMessage(in, "Ready"); d.Engine == framework.PXC && !conditionTrue(in, "Ready") && collectorDown(ctx, d) {
			// Seen once in a few runs: a known failure, not an expected one.
			t.Logf("known failure, %s: %s: the binlog collector crash-loops: %s", pxcCollectorIssue, d.Key(), msg)
		} else {
			assert.True(t, conditionTrue(in, "Ready"), "%s: the Instance isn't Ready: %s", d.Key(), msg)
		}
		cr, err := framework.Get(ctx, cluster.Client, d.UpstreamGVK(), d.Namespace, d.Name)
		require.NoError(t, err, d.Key())
		owner := metav1ControllerUID(cr)
		assert.Equal(t, in.GetUID(), owner, "%s: the Instance doesn't control the cluster", d.Key())
		checkPinGone(t, d, cr)
		checkNeverRejected(ctx, t, d)
		checkNoV2Imports(ctx, t, []*framework.Database{d})
		checkConnectionDetails(ctx, t, d, in)
		checkCredentialsCopied(ctx, t, d)
		if d.Engine == framework.PostgreSQL {
			require.NoError(t, checkPGSchema(ctx, d), d.Key())
		}
		if r, ok := reports[d.Key()]; ok {
			assert.Equal(t, "adopted", string(r.State), d.Key())
			t.Logf("%s: replaced %v, restarted %v, notes %v", d.Key(), r.ReplacedPods, r.RestartedPods, r.Notes)
		}
		if d.BackupStorage == "" {
			continue
		}
		if r, ok := reports[d.Key()]; ok && assert.NotNil(t, r.FirstV2BackupAt, "%s: no first v2 backup reported", d.Key()) &&
			assert.NotNil(t, r.HandoverAt, "%s: no handover time reported", d.Key()) {
			assert.True(t, r.FirstV2BackupAt.After(r.HandoverAt.Time), "%s: the first v2 backup, %s, isn't after the handover, %s",
				d.Key(), r.FirstV2BackupAt, r.HandoverAt,
			)
		}
		// PostgreSQL's operator takes the first full backup to the
		// repository with PITR itself: adopt takes none.
		if d.Engine != framework.PostgreSQL || !d.PITR {
			b, err := framework.Get(ctx, cluster.Client, backupGVK, d.Namespace, d.Name+"-post-adoption-"+d.BackupStorage)
			if assert.NoError(t, err, "%s: no post-adoption backup", d.Key()) {
				s, _, _ := unstructured.NestedString(b.Object, "status", "state")
				assert.Equal(t, "Succeeded", s, "%s: the first v2 backup", d.Key())
			}
		}
		checkConverted(ctx, t, d, reports[d.Key()])
	}
}

// checkConverted checks that adopt converted the v1 backup of d the suite
// took to a v2 Backup of the same name, External, Retain and Succeeded,
// and that it reported as many converted as succeeded in d's storage.
func checkConverted(ctx context.Context, t *testing.T, d *framework.Database, r adopt.Result) {
	t.Helper()
	b, err := framework.Get(ctx, cluster.Client, backupGVK, d.Namespace, framework.BackupName(d))
	if assert.NoError(t, err, "%s: its v1 backup isn't converted", d.Key()) {
		origin, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "type")
		policy, _, _ := unstructured.NestedString(b.Object, "spec", "deletionPolicy")
		s, _, _ := unstructured.NestedString(b.Object, "status", "state")
		assert.Equal(t, "External", origin, d.Key())
		assert.Equal(t, "Retain", policy, d.Key())
		assert.Equal(t, "Succeeded", s, "%s: the converted backup", d.Key())
		assert.Equal(t, framework.BackupName(d), b.GetLabels()[state.V1BackupLabel], d.Key())
	}
	for _, c := range r.V1Backups {
		if c.Storage == d.BackupStorage {
			assert.Len(t, c.Converted, c.Succeeded, "%s: adopt converted %v of the %d v1 backups that succeeded", d.Key(), c.Converted, c.Succeeded)
		}
	}
}

// checkCredentialsCopied checks that v1's users Secret of the adopted
// database d is copied to v2's name, which its cluster reads once its
// provider names it: by adopt for MySQL and MongoDB, with the same
// credentials, and by the operator for PostgreSQL, with the same password.
// The PMM token may differ: the provider removes it from the Secret its
// cluster reads when the database is unmonitored under v2.
func checkCredentialsCopied(ctx context.Context, t *testing.T, d *framework.Database) {
	t.Helper()
	target := names.CredentialsSecret(string(d.Engine), d.Name)
	reads, err := d.ReadUsersSecret(ctx, cluster.Client)
	require.NoError(t, err, d.Key())
	if reads != target {
		t.Logf("%s: its cluster reads %s, as its provider names it, not v2's %s", d.Key(), reads, target)
	}
	v1 := &corev1.Secret{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: d.UsersSecret()}, v1), d.Key())
	v2 := &corev1.Secret{}
	err = cluster.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: target}, v2)
	if d.Engine == framework.PostgreSQL {
		if reads != target {
			return // the operator copies the password once the cluster reads it
		}
		require.NoError(t, err, d.Key())
		assert.Equal(t, string(v1.Data["password"]), string(v2.Data["password"]), "%s: the postgres user's password in %s isn't v1's", d.Key(), target)
		return
	}
	require.NoError(t, err, "%s: adopt copies v1's %s to %s", d.Key(), d.UsersSecret(), target)
	assert.Equal(t, d.UsersSecret(), v2.Annotations[adopt.CopiedFromAnnotation], d.Key())
	for _, k := range slices.Sorted(maps.Keys(v1.Data)) {
		if slices.Contains(pmmTokenKeys, k) {
			continue
		}
		assert.Equal(t, string(v1.Data[k]), string(v2.Data[k]), "%s: key %s of %s isn't v1's", d.Key(), k, target)
	}
}

// checkConnectionDetails checks that the Instance's connection details
// hold a password of the database's users Secret.
func checkConnectionDetails(ctx context.Context, t *testing.T, d *framework.Database, in *unstructured.Unstructured) {
	t.Helper()
	name, _, _ := unstructured.NestedString(in.Object, "status", "connectionSecretRef", "name")
	if !assert.NotEmpty(t, name, "%s: the Instance publishes no connection details", d.Key()) {
		return
	}
	conn := &corev1.Secret{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: name}, conn))
	users, err := (&framework.Workload{Cluster: cluster}).Credentials(ctx, d)
	require.NoError(t, err)
	found := false
	for _, v := range users {
		found = found || string(v) == string(conn.Data["password"])
	}
	assert.True(t, found, "%s: the connection details hold a password the database's users don't have", d.Key())
}

// checkV1Restore restores the v1 backup of d that adopt converted into a
// new database, as the plan tells users to (P1 d): PG can't restore into
// the database itself (provider-percona-postgresql#153), and PXC refuses a
// restore at v1's 1G, as its prepare job would run out of memory
// (provider-percona-xtradb-cluster#97).
// The restored database must hold the row written before the backup and
// not one written after it.
// It runs as a subtest, so that the new database is deleted once checked.
func checkV1Restore(ctx context.Context, t *testing.T, d *framework.Database) {
	t.Helper()
	t.Run(d.Name, func(t *testing.T) {
		require.NoError(t, restoreV1Backup(ctx, t, d, 30*time.Minute), d.Key())
	})
}

// pxcRestoreIssue is the provider bug that had a PXC restore at v1's memory
// OOMKilled, and the database left paused: the provider now refuses such a
// restore up front.
const pxcRestoreIssue = "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/97"

// proxyRestoreIssue is the provider bug that leaves the ProxySQL of a PXC
// database restored into a new Instance denying root, the password of the
// new Instance's users Secret, which PXC itself takes.
const proxyRestoreIssue = "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/102"

// psmdbResyncIssue is the bug that fails a PSMDB restore into a new
// Instance when PBM's resync of the backup's storage is over before the
// operator sees it start.
const psmdbResyncIssue = "https://github.com/openeverest/provider-percona-server-mongodb/issues/214"

// psmdbMetaNotFound is the error of a PSMDB restore that psmdbResyncIssue
// fails.
const psmdbMetaNotFound = "failed to validate backup: validate backup in metadata: get backup meta: not found"

// retryDataSource deletes the Restore that seeds d, and waits for the
// runtime to create it again: the workaround for psmdbResyncIssue.
func retryDataSource(ctx context.Context, d *framework.Database) error {
	name := d.Name + "-datasource"
	old, err := framework.Get(ctx, cluster.Client, restoreGVK, d.Namespace, name)
	if err != nil {
		return err
	}
	if err := cluster.Client.Delete(ctx, old); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete the Restore %s: %w", name, err)
	}
	return framework.Eventually(ctx, 5*time.Minute, 5*time.Second, "the Restore "+name+" again", func() error {
		got, err := framework.Get(ctx, cluster.Client, restoreGVK, d.Namespace, name)
		if err != nil {
			return err
		}
		if got.GetUID() == old.GetUID() {
			return fmt.Errorf("the Restore %s is still the failed one", name)
		}
		return nil
	})
}

// pxcRestoreMemory is the memory of a PXC database restored from a v1
// backup: v1's small buffer pool, 1.3G, needs it (#97).
const pxcRestoreMemory = "2G"

// restoreV1Backup restores the v1 backup of d that adopt converted into a
// new database, waiting for it up to timeout, checks the row written
// before the backup reads back there while a row written after it
// doesn't, and deletes the new database.
func restoreV1Backup(ctx context.Context, t *testing.T, d *framework.Database, timeout time.Duration) error {
	t.Helper()
	w := &framework.Workload{Cluster: cluster}
	if err := w.Write(ctx, d, 2, "written-after-the-v1-backup"); err != nil {
		return err
	}
	backup := convertedBackup(ctx, t, d)
	if backup == "" {
		return nil
	}
	in, err := restoredInstance(ctx, d, backup)
	if err != nil {
		return err
	}
	if d.Engine == framework.PSMDB {
		// PSMDB starts the new database with the users of the Secret
		// userSecretRef names, which must be those of the backup.
		users, err := restoreUsers(ctx, d, in.GetName()+"-users")
		if err != nil {
			return err
		}
		t.Cleanup(func() {
			_ = cluster.Client.Delete(context.WithoutCancel(ctx), users)
		})
		if err := unstructured.SetNestedField(in.Object, users.Name, "spec", "userSecretRef", "name"); err != nil {
			return err
		}
	}
	if err := cluster.Client.Create(ctx, in); err != nil {
		return fmt.Errorf("create the Instance %s from %s: %w", in.GetName(), backup, err)
	}
	t.Cleanup(func() {
		_ = cluster.Client.Delete(context.WithoutCancel(ctx), in)
	})
	nd := d.Restored(in.GetName())
	if d.Engine == framework.PostgreSQL {
		nd.UserSecretsName = in.GetName() + "-pguser-postgres"
	}
	var failed error
	retried := false
	err = framework.Eventually(ctx, timeout, 10*time.Second, "restore "+nd.Key()+" from the v1 backup "+backup, func() error {
		got, err := framework.Get(ctx, cluster.Client, instanceGVK, nd.Namespace, nd.Name)
		if err != nil {
			return err
		}
		msg := conditionMessage(got, "DataSourceReady")
		if strings.HasPrefix(msg, "Failed:") && retried {
			// The Instance reports the failed Restore until it sees
			// the new one.
			r, err := framework.Get(ctx, cluster.Client, restoreGVK, nd.Namespace, nd.Name+"-datasource")
			if err != nil {
				return err
			}
			if s, _, _ := unstructured.NestedString(r.Object, "status", "state"); s != "Failed" {
				return fmt.Errorf("the retried restore is %q", s)
			}
		}
		if strings.HasPrefix(msg, "Failed:") {
			if !retried && d.Engine == framework.PSMDB && strings.Contains(msg, psmdbMetaNotFound) {
				// Seen once in a few runs: a known failure, not an
				// expected one. The runbook's workaround must then
				// restore the data, which the checks below read.
				retried = true
				t.Logf("known failure, %s: %s: %s", psmdbResyncIssue, nd.Key(), msg)
				if err := retryDataSource(ctx, nd); err != nil {
					return err
				}
				t.Logf("workaround for provider-percona-server-mongodb#214: deleted %s-datasource", nd.Key())
				return errors.New("the restore is retried")
			}
			failed = fmt.Errorf("the restore failed: %s", msg)
			return nil
		}
		if !conditionTrue(got, "DataSourceReady") || !conditionTrue(got, "Ready") {
			return fmt.Errorf("the restore is %q; Ready is %q", msg, conditionMessage(got, "Ready"))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if failed != nil {
		return failed
	}
	read := func(timeout time.Duration) error {
		return framework.Eventually(ctx, timeout, 10*time.Second, "read "+nd.Key(), func() error {
			v, err := w.Read(ctx, nd, 1)
			if err != nil {
				return err
			}
			if want := installation.Rows[1]; v != want {
				return fmt.Errorf("row 1 reads %q, want %q", v, want)
			}
			return nil
		})
	}
	err = read(5 * time.Minute)
	switch {
	case framework.ProxyDenied(err):
		// Seen once in a few runs: a known failure, not an expected one.
		// The restored data must still read back, through PXC.
		t.Logf("known failure, %s: %s: %v\n%s", proxyRestoreIssue, nd.Key(), err, w.BypassProxy(ctx, nd))
		err = read(2 * time.Minute)
	case err != nil:
		err = read(10 * time.Minute)
	}
	if err != nil {
		return err
	}
	if v, _ := w.Read(ctx, nd, 2); v != "" {
		return fmt.Errorf("%s holds a row written after the v1 backup: %q", nd.Key(), v)
	}
	return nil
}

// restoreUsers creates the user Secret name, labelled
// openeverest.io/definition=user, with the database users of d: those of
// its v1 backups.
func restoreUsers(ctx context.Context, d *framework.Database, name string) (*corev1.Secret, error) {
	data, err := (&framework.Workload{Cluster: cluster}).Credentials(ctx, d)
	if err != nil {
		return nil, fmt.Errorf("read the users of %s: %w", d.Key(), err)
	}
	users := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: d.Namespace,
			Labels:    map[string]string{"openeverest.io/definition": "user"},
		},
		Data: make(map[string][]byte),
	}
	for k, v := range data {
		if strings.HasPrefix(k, "MONGODB_") {
			users.Data[k] = v
		}
	}
	if err := cluster.Client.Create(ctx, users); err != nil && !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create the user Secret %s: %w", name, err)
	}
	return users, nil
}

// restoredInstance returns a new Instance restored from backup, a v1
// backup of d: d's own spec, seeded from backup, reached through a
// ClusterIP Service, with no backup schedule nor PITR, and, for PXC, the
// memory v1's buffer pool needs.
func restoredInstance(ctx context.Context, d *framework.Database, backup string) (*unstructured.Unstructured, error) {
	src, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
	if err != nil {
		return nil, err
	}
	spec, _, _ := unstructured.NestedMap(src.Object, "spec")
	delete(spec, "dataSource")
	delete(spec, "monitoring")
	spec["dataSource"] = map[string]any{"type": "Backup", "backup": map[string]any{"backupRef": map[string]any{"name": backup}}}
	if storages, ok, _ := unstructured.NestedSlice(spec, "backup", "storages"); ok {
		for i, s := range storages {
			if m, ok := s.(map[string]any); ok {
				storages[i] = map[string]any{"storageRef": m["storageRef"]}
			}
		}
		if err := unstructured.SetNestedSlice(spec, storages, "backup", "storages"); err != nil {
			return nil, err
		}
	}
	components, _, _ := unstructured.NestedMap(spec, "components")
	for name, c := range components {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := m["service"]; ok {
			m["service"] = map[string]any{"type": "ClusterIP"}
		}
		if d.Engine == framework.PXC && name == "engine" {
			for _, kind := range []string{"requests", "limits"} {
				if err := unstructured.SetNestedField(m, pxcRestoreMemory, "resources", kind, "memory"); err != nil {
					return nil, err
				}
			}
		}
		components[name] = m
	}
	spec["components"] = components
	in := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	in.SetGroupVersionKind(instanceGVK)
	in.SetNamespace(d.Namespace)
	in.SetName(d.Name + "-v1")
	return in, nil
}

// convertedBackup returns the name of the newest Backup adopt converted
// from a v1 backup of d, in d's storage, once it succeeded: the last one,
// as PG's first, taken as the cluster started, holds no rows.
func convertedBackup(ctx context.Context, t *testing.T, d *framework.Database) string {
	t.Helper()
	var name string
	err := framework.Eventually(ctx, 5*time.Minute, 10*time.Second, "a converted backup of "+d.Key(), func() error {
		l := &unstructured.UnstructuredList{}
		l.SetGroupVersionKind(backupGVK.GroupVersion().WithKind(backupGVK.Kind + "List"))
		if err := cluster.Client.List(ctx, l, client.InNamespace(d.Namespace), client.HasLabels{state.V1BackupLabel}); err != nil {
			return err
		}
		var newest string
		var paths []string
		for i := range l.Items {
			b := l.Items[i].Object
			path, _, _ := unstructured.NestedString(b, "spec", "origin", "external", "path")
			storage, _, _ := unstructured.NestedString(b, "spec", "storageRef", "name")
			state, _, _ := unstructured.NestedString(b, "status", "state")
			if storage != d.BackupStorage || !slices.Contains(strings.Split(path, "/"), d.Name) {
				continue
			}
			paths = append(paths, path)
			if done, _, _ := unstructured.NestedString(b, "status", "completedAt"); state == "Succeeded" && done > newest {
				name, newest = l.Items[i].GetName(), done
			}
		}
		if name != "" {
			return nil
		}
		return fmt.Errorf("none Succeeded among the converted paths %v", paths)
	})
	assert.NoError(t, err, "%s: adopt converted no v1 backup of it", d.Key())
	return name
}

// checkV1Gone checks no object, CRD or Helm release of v1 remains.
func checkV1Gone(ctx context.Context, t *testing.T) {
	t.Helper()
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(crdGVK.GroupVersion().WithKind(crdGVK.Kind + "List"))
	require.NoError(t, cluster.Client.List(ctx, l))
	for _, crd := range l.Items {
		g, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
		assert.NotEqual(t, framework.DatabaseClusterGVK.Group, g, "the v1 CRD %s remains", crd.GetName())
	}
	// Every revision of every release, as Helm records them: the tool's
	// notion of a v1 release, and Helm's own list, by chart name.
	records, err := helmx.Records(ctx, cluster.Client, "", "")
	require.NoError(t, err)
	for _, r := range records {
		assert.False(t, r.IsV1(), "the v1 Helm release %s/%s remains (chart %s %s, revision %d)",
			r.Namespace, r.Name, r.Chart, r.Version, r.Revision,
		)
	}
	out, err := cluster.Helm(ctx, "list", "-A", "-a", "-o", "json")
	require.NoError(t, err)
	var releases []struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		Chart     string `json:"chart"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &releases))
	for _, r := range releases {
		v1 := slices.ContainsFunc(v1ChartPrefixes, func(p string) bool { return strings.HasPrefix(r.Chart, p) })
		assert.False(t, v1, "the v1 Helm release %s/%s (%s) remains", r.Namespace, r.Name, r.Chart)
	}
	for _, d := range installation.Databases {
		checkV1CredentialsGone(ctx, t, d)
	}
	ns := &corev1.Namespace{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Name: framework.SystemNamespace}, ns))
	assert.Equal(t, baselineSystemNamespaceUID, ns.UID, "the system namespace was re-created")
	assert.NotContains(t, ns.Annotations, contract.SwitchedAnnotation, "v1's CRDs are gone, and the switched annotation with them")
	assert.Equal(t, common.OriginV1, ns.Labels[common.OriginLabel], "telemetry reports a migrated install")
	for _, kind := range []string{"Secret", "ConfigMap"} {
		for _, name := range names.V1Platform(kind) {
			_, err := framework.Get(ctx, cluster.Client, schema.GroupVersionKind{Version: "v1", Kind: kind}, framework.SystemNamespace, name)
			assert.True(t, apierrors.IsNotFound(err), "v1's %s %s remains", kind, name)
		}
	}
	namespaces := &corev1.NamespaceList{}
	require.NoError(t, cluster.Client.List(ctx, namespaces, client.MatchingLabels{inventory.DBNamespaceLabel: inventory.DBNamespaceLabelValue}))
	for _, n := range namespaces.Items {
		assert.Fail(t, "v1's marker remains", "the namespace %s still has %s=%s", n.Name, inventory.DBNamespaceLabel, inventory.DBNamespaceLabelValue)
	}
	for _, name := range installation.V1.DBNamespaces() {
		require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Name: name}, ns))
		assert.Equal(t, common.ManagedNamespaceValue, ns.Labels[common.ManagedNamespaceLabel], "v2 manages the DB namespace %s", name)
	}
}

// checkV1CredentialsGone checks finalize deleted v1's users Secret of d,
// everest-secrets-<db>, once its cluster reads v2's, and kept it while
// its cluster still reads it.
func checkV1CredentialsGone(ctx context.Context, t *testing.T, d *framework.Database) {
	t.Helper()
	v1 := names.V1CredentialsSecret(d.Name)
	reads, err := d.ReadUsersSecret(ctx, cluster.Client)
	require.NoError(t, err, d.Key())
	err = cluster.Client.Get(ctx, client.ObjectKey{Namespace: d.Namespace, Name: v1}, &corev1.Secret{})
	if reads == v1 {
		require.NoError(t, err, "%s: finalize deleted %s, which its cluster reads", d.Key(), v1)
		t.Logf("%s: kept %s: its provider still names it", d.Key(), v1)
		return
	}
	assert.True(t, apierrors.IsNotFound(err), "%s: v1's %s remains, while its cluster reads %s", d.Key(), v1, reads)
}

// v1ChartPrefixes are the charts of v1 releases, with their version as
// helm list prints them: the main chart, named everest before 1.16 and
// openeverest since, and the chart of each DB namespace.
//
//nolint:gochecknoglobals // a constant list.
var v1ChartPrefixes = []string{"everest-1.", "openeverest-1.", "everest-db-namespace-1."}

// baselineSystemNamespaceUID is the UID of the system namespace before the
// migration, which it must keep.
//
//nolint:gochecknoglobals // recorded once, by switchToV2.
var baselineSystemNamespaceUID types.UID

// pxcCollectorIssue is the provider bug that leaves PXC's binlog
// collector crash-looping after a restart.
const pxcCollectorIssue = framework.PXCCollectorIssue

// collectorDown says whether the binlog collector of the PXC database d
// has a container that is restarting.
func collectorDown(ctx context.Context, d *framework.Database) bool {
	pods := &corev1.PodList{}
	if err := cluster.Client.List(ctx, pods, client.InNamespace(d.Namespace)); err != nil {
		return false
	}
	for _, p := range pods.Items {
		if !strings.HasPrefix(p.Name, d.Name+"-pitr-") {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			if cs.RestartCount > 0 && !cs.Ready {
				return true
			}
		}
	}
	return false
}

// instanceReadyTimeout is how long instancesReady waits for an Instance
// to be Ready again: long enough for PXC's binlog collector to settle
// after #100 when it does.
const instanceReadyTimeout = 10 * time.Minute

// instancesReady waits until the Instance of each of dbs is Ready, as
// finalize requires, and names #100 for a PXC database whose binlog
// collector keeps it from being so.
func instancesReady(ctx context.Context, t *testing.T, dbs []*framework.Database) {
	t.Helper()
	err := framework.Eventually(ctx, instanceReadyTimeout, 10*time.Second, "every adopted Instance Ready", func() error {
		var notReady []string
		for _, d := range dbs {
			in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
			if err != nil {
				return err
			}
			if !conditionTrue(in, "Ready") {
				notReady = append(notReady, d.Key()+": "+conditionMessage(in, "Ready"))
			}
		}
		if len(notReady) > 0 {
			return fmt.Errorf("not Ready: %s", strings.Join(notReady, "; "))
		}
		return nil
	})
	if err != nil {
		for _, d := range dbs {
			if d.Engine == framework.PXC && collectorDown(ctx, d) {
				t.Errorf("known failure, %s: %s: the binlog collector crash-loops, so its Instance isn't Ready", pxcCollectorIssue, d.Key())
			}
		}
	}
	require.NoError(t, err)
}

// conditionMessage returns the reason and message of the condition typ of u.
func conditionMessage(u *unstructured.Unstructured, typ string) string {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["type"] == typ {
			return fmt.Sprintf("%v: %v", m["reason"], m["message"])
		}
	}
	return ""
}

func conditionTrue(u *unstructured.Unstructured, typ string) bool {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["type"] == typ {
			return m["status"] == "True"
		}
	}
	return false
}

func metav1ControllerUID(u *unstructured.Unstructured) types.UID {
	for _, o := range u.GetOwnerReferences() {
		if o.Controller != nil && *o.Controller {
			return o.UID
		}
	}
	return ""
}

// podWatcher counts how many times each pod of some databases is
// replaced, by polling: a pod replaced twice between two polls counts
// once, so a poll every 2s is well under any database pod's start time.
type podWatcher struct {
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	uids map[string][]types.UID
}

func watchPods(ctx context.Context, t *testing.T, dbs []*framework.Database) *podWatcher {
	t.Helper()
	w := &podWatcher{stop: make(chan struct{}), done: make(chan struct{}), uids: map[string][]types.UID{}}
	poll := func() {
		for _, d := range dbs {
			sel := client.MatchingLabels{"app.kubernetes.io/instance": d.Name}
			if d.Engine == framework.PostgreSQL {
				sel = client.MatchingLabels{"postgres-operator.crunchydata.com/cluster": d.Name}
			}
			var pods corev1.PodList
			if err := cluster.Client.List(ctx, &pods, client.InNamespace(d.Namespace), sel); err != nil {
				continue
			}
			w.mu.Lock()
			for _, p := range pods.Items {
				if !ownedByWorkload(&p) {
					continue
				}
				key := d.Namespace + "/" + p.Name
				if seen := w.uids[key]; !slices.Contains(seen, p.UID) {
					w.uids[key] = append(seen, p.UID)
				}
			}
			w.mu.Unlock()
		}
	}
	poll()
	go func() {
		defer close(w.done)
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-w.stop:
				return
			case <-tick.C:
				poll()
			}
		}
	}()
	t.Cleanup(func() { w.Stop() })
	return w
}

// Stop stops the watcher and returns, by pod, how many times it was
// replaced.
func (w *podWatcher) Stop() map[string]int {
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}
	<-w.done
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[string]int, len(w.uids))
	for pod, uids := range w.uids {
		out[pod] = len(uids) - 1
	}
	return out
}

func ownedByWorkload(p *corev1.Pod) bool {
	for _, o := range p.OwnerReferences {
		if o.Kind == "StatefulSet" || o.Kind == "ReplicaSet" {
			return true
		}
	}
	return false
}

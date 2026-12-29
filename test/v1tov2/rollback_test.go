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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/adopt"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/cli"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/rollback"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// rollbackFromSmoke are the steps of switch that a rollback scenario
// crashes switch after, in the smoke profile: OLM removed, and the v1
// releases removed. The scenarios that crash rollback itself run switch
// to the end.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var rollbackFromSmoke = []string{ledger.StepRemoveOLM, ledger.StepRemoveV1Release}

// rollbackFromFull are those of the full profile: one step of each kind
// of change: v1 frozen, OLM removed, the v1 releases removed, v2
// installed, and switch done. E2E_ROLLBACK_FROM=all runs every step.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var rollbackFromFull = []string{
	ledger.StepFreezeV1, ledger.StepRemoveOLM, ledger.StepRemoveV1Release, ledger.StepInstallCore, ledger.StepVerify,
}

// rollbackFromEnv chooses the steps of switch to roll back from: "all",
// or a comma-separated list.
const rollbackFromEnv = "E2E_ROLLBACK_FROM"

// upgradeToEnv is the v1 release a v1 upgrade after a rollback goes to,
// 1.18.0 by default; "none" skips it.
const upgradeToEnv = "E2E_ROLLBACK_UPGRADE_TO"

// adoptStepUnmark is the step of adopt before state.CreateInstanceStep,
// after the one that converts v1's backups: rollback deletes the Backups
// it made, keeping v1's backups, and puts back the marks it removed from
// the operators' backups.
const adoptStepUnmark = adopt.StepUnmarkBackups

// installTimeout bounds each Helm install of switch in the scenarios that
// make one fail, so that they don't wait out the default.
const installTimeout = "3m"

// perconaCRDsWhy is why rollbackAllow allows the Percona CRDs to change.
const perconaCRDsWhy = "apply-crds and OLM label and annotate the Percona CRDs, which rollback keeps"

// rollbackAllow are the changes a switch and a rollback may make to the
// cluster, against a State captured before switch: what OLM and the v1
// releases create again, and the tool's own records. Any other change, a
// Percona custom resource's or a DatabaseCluster's above all, fails the
// scenario.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var rollbackAllow = []framework.Allow{
	{Group: "apps", Kind: "Deployment", Why: "the operators are created again: v1's by its release, the DB ones by OLM"},
	{Group: "apps", Kind: "ReplicaSet", Why: "the operators' Deployments are created again"},
	{Group: "operators.coreos.com", Why: "OLM installs v1's operators again: Subscriptions with a startingCSV, CSVs, InstallPlans"},
	{Group: "operators.coreos.com", Kind: "OperatorGroup", Changes: []framework.Change{framework.Replaced}, Why: "the DB namespaces' releases create them again"},
	{Kind: "Namespace", Name: "everest-olm", Why: "OLM's namespace is deleted with OLM, and created again"},
	{Kind: "Namespace", Name: "everest-monitoring", Why: "v1's monitoring namespace is deleted with its release, and created again"},
	{Namespace: "everest-olm", Why: "OLM is installed again"},
	{Namespace: "everest-monitoring", Why: "v1's monitoring is installed again"},
	{Kind: "Secret", Name: "sh.helm.release.v1.*", Why: "Helm's records of the releases switch removes and rollback reinstalls"},
	{Name: state.ManagedBy + "*", Why: "the tool's progress, lock and blobs"},
	// Their spec isn't allowed to change: OLM puts back v1's versions,
	// which apply-crds updated, as it installs v1's operators again.
	{
		Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition", Name: "*.pxc.percona.com",
		Changes: []framework.Change{framework.Changed}, Parts: []string{framework.PartLabels, framework.PartAnnotations}, Why: perconaCRDsWhy,
	},
	{
		Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition", Name: "*.psmdb.percona.com",
		Changes: []framework.Change{framework.Changed}, Parts: []string{framework.PartLabels, framework.PartAnnotations}, Why: perconaCRDsWhy,
	},
	{
		Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition", Name: "*.pgv2.percona.com",
		Changes: []framework.Change{framework.Changed}, Parts: []string{framework.PartLabels, framework.PartAnnotations}, Why: perconaCRDsWhy,
	},
	{
		Group: "rbac.authorization.k8s.io", Changes: []framework.Change{framework.Created, framework.Deleted, framework.Replaced},
		Why: "OLM and the v1 releases create their roles and bindings again, OLM's under generated names",
	},
	{Kind: "ServiceAccount", Changes: []framework.Change{framework.Replaced}, Why: "the operators' service accounts are created again"},
	// Not the server's Service, everest: switch keeps it, and rollback
	// gives it back to v1 in place, which assertV1Back checks.
	{Kind: "Service", Namespace: "everest-system", Name: "everest-*", Changes: []framework.Change{framework.Replaced}, Why: "the v1 release's other Services are created again"},
	{Kind: "ConfigMap", Namespace: "everest-system", Changes: []framework.Change{framework.Replaced}, Why: "the v1 release's ConfigMaps but the platform ones are created again"},
	{Kind: "Secret", Name: "*-token-*", Why: "service account tokens follow their accounts"},
	{Group: "admissionregistration.k8s.io", Changes: []framework.Change{framework.Replaced, framework.Created}, Why: "the webhooks of v1's operators are created again"},
	{Group: "apiregistration.k8s.io", Kind: "APIService", Name: "v1.packages.operators.coreos.com", Why: "OLM's package server is installed again"},
	{
		Kind: "Namespace", Changes: []framework.Change{framework.Changed}, Parts: []string{framework.PartLabels},
		Why: "OLM labels a namespace with the UID of its OperatorGroup, which the release creates again (assertV1Back checks v1's own labels)",
	},
	{Kind: "Service", Name: "percona-xtradb-cluster-operator", Why: "the PXC operator creates its webhook's Service when it starts"},
	{Kind: "Secret", Namespace: "everest-system", Name: "webhook-server-cert", Changes: []framework.Change{framework.Replaced}, Why: "v1's release generates its operator's webhook certificate again"},
	{Group: "networking.k8s.io", Kind: "IPAddress", Why: "the cluster IPs of the Services created again"},
	// None for v1's platform Secrets and ConfigMaps: switch leaves them as
	// they are, and v2 has its own, which rollback deletes.
}

// TestRollback rolls back from a switch crashed after each step in turn, a
// failed switch, and one that couldn't install v2; and from a rollback
// itself crashed, an adopt crashed before its Instance; then upgrades v1,
// migrates again, and checks that rollback refuses once an adoption
// started. Each rollback is checked against the state just before switch:
// every database kept as it was, no object of the cluster changed but
// those rollbackAllow allows, v1's releases with their values, and v1
// writing to a database and backing it up.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestRollback(t *testing.T) {
	framework.Lane(t, cfg, framework.LaneRollback)
	ctx := context.Background()
	tool := newTool(t)
	require.NotEmpty(t, subscriptionCSVs(ctx, t), "v1 runs its operators through OLM")
	migration = planFor(ctx, t, tool)
	// v1's backup that the setup takes can trip PXC's binlog collector
	// (#100): the first scenario's plan would find the database in error.
	databasesStable(ctx, t)

	for _, step := range rollbackFrom() {
		scenario(ctx, t, tool, "rollback-from/"+step, func(t *testing.T) {
			t.Helper()
			runSwitch(ctx, t, tool, steps.ExitCrash, framework.FaultEnv("crash-after:switch/"+step))
		})
	}
	scenario(ctx, t, tool, "failed-switch", func(t *testing.T) {
		t.Helper()
		runSwitch(ctx, t, tool, cli.ExitFailed, framework.FaultEnv("fail-before:switch/"+ledger.StepInstallProviders))
	})
	scenario(ctx, t, tool, "v2-images-unpullable", func(t *testing.T) {
		t.Helper()
		// prepare ran with the core chart: plan again with one whose images
		// don't exist, then prepare again for the lockfile.
		broken := brokenCoreChart(ctx, t)
		run(ctx, t, tool, 0, nil, slices.Concat([]string{"plan", "--core-chart", broken}, migration.pins)...)
		run(ctx, t, tool, 0, nil, "prepare", "--yes")
		res := runSwitch(ctx, t, tool, cli.ExitFailed, "", "--install-timeout", installTimeout)
		assert.Contains(t, res.String(), ledger.StepInstallCore, "switch fails installing v2's core")
	})
	for _, step := range []string{rollback.StepUninstallCore, rollback.StepReinstallV1} {
		scenario(ctx, t, tool, "rollback-crashed-after/"+step, func(t *testing.T) {
			t.Helper()
			runSwitch(ctx, t, tool, 0, "")
			res := run(ctx, t, tool, steps.ExitCrash, []string{framework.FaultEnv("crash-after:" + state.PhaseRollback + "/" + step)}, "rollback", "--yes")
			assert.Contains(t, res.String(), step)
			// The resume runs below.
		})
	}
	d := installation.Databases[0]
	adopts := adoptImplemented(ctx, t, tool)
	scenarioIf(ctx, t, tool, adopts, "adopt-crashed-before-its-instance", func(t *testing.T) {
		t.Helper()
		runSwitch(ctx, t, tool, 0, "")
		b := backedUp(t)
		scope := state.AdoptScope(b.Namespace, b.Name)
		run(ctx, t, tool, steps.ExitCrash, []string{framework.FaultEnv("crash-after:" + scope + "/" + adoptStepUnmark)}, "adopt", b.Key(), "--yes")
		assert.NotEmpty(t, managedSecrets(ctx, t), "adopt copied the credentials and took its snapshot")
		assert.Empty(t, listOf(ctx, t, backupImportGVK, b.Namespace), "adopt makes no BackupImport")
		_, err := framework.Get(ctx, cluster.Client, backupGVK, b.Namespace, framework.BackupName(b))
		assert.NoError(t, err, "adopt converted v1's backup %s", framework.BackupName(b))
		// The scenario checks the rollback leaves none, every object of
		// v1 as it was, and v1 backing up again.
	})
	t.Run("v1 upgrades after a rollback", func(t *testing.T) {
		upgradeV1(ctx, t)
	})
	t.Run("refused while an adoption is in progress", func(t *testing.T) {
		if !adopts {
			t.Skip("this build of the tool doesn't implement adopt yet (#3920)")
		}
		prepare(ctx, t, tool)
		runSwitch(ctx, t, tool, 0, "")
		st := status(ctx, t, tool)
		assert.Equal(t, string(state.StateSwitched), st.State)
		assert.True(t, st.Rollback.Available, "rollback stays available until a database is adopted")

		scope := state.AdoptScope(d.Namespace, d.Name)
		run(ctx, t, tool, steps.ExitCrash, []string{framework.FaultEnv("crash-after:" + scope + "/" + state.CreateInstanceStep)}, "adopt", d.Key(), "--yes")
		require.NoError(t, operatorsSettled(ctx))
		before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
		res := run(ctx, t, tool, int(cli.ExitBlocked), nil, "rollback", "--yes", "--break-lock")
		assert.Contains(t, res.Stderr, "rollback to v1 is not available: adoption started for "+d.Key())

		st = status(ctx, t, tool)
		assert.False(t, st.Rollback.Available)
		assert.NotEqual(t, string(state.StateRollingBack), st.State, "a refused rollback changes nothing")
		// The adoption crashed with the Instance created: its provider may
		// be rolling the database's pods, and removing the PMM token of a
		// database it doesn't monitor, which isn't rollback's doing.
		framework.AssertUnchanged(ctx, t, before, framework.Kept{Identity: true, Credentials: true, Rows: true, Droppable: pmmTokenKeys},
			framework.Allow{Name: state.ManagedBy + "*", Why: "the progress records the lock --break-lock takes"},
			framework.Allow{Group: "apps", Namespace: d.Namespace, Why: "the provider of the Instance adopt created reconciles the database's workloads"},
		)
	})
}

// operatorsSettled waits until the Percona operators that run lead, and
// the PXC operator has set up its webhook: a Lease counts when a
// Deployment of everest-system named its holder's pod. A new operator
// waits for the leader Lease of the one it replaced to expire, up to a
// minute and a half after switch, and only then does the PXC operator
// take over the Service percona-xtradb-cluster-operator the provider's
// chart created: it sets the Service's owner and selector. That is the
// operator settling, which a snapshot taken before it would put down to
// whatever ran next.
func operatorsSettled(ctx context.Context) error {
	return framework.Eventually(ctx, 5*time.Minute, 5*time.Second, "the Percona operators to lead", func() error {
		leases := &unstructured.UnstructuredList{}
		leases.SetAPIVersion("coordination.k8s.io/v1")
		leases.SetKind("LeaseList")
		if err := cluster.Client.List(ctx, leases, client.InNamespace(framework.SystemNamespace)); err != nil {
			return err
		}
		deployments := &appsv1.DeploymentList{}
		if err := cluster.Client.List(ctx, deployments, client.InNamespace(framework.SystemNamespace)); err != nil {
			return err
		}
		for _, l := range leases.Items {
			if !strings.HasSuffix(l.GetName(), ".percona.com") {
				continue
			}
			holder, _, _ := unstructured.NestedString(l.Object, "spec", "holderIdentity")
			name, _, _ := strings.Cut(holder, "_")
			// The Lease of an operator that is gone, as v1's
			// everest-operator after switch, stays as it was left.
			if !slices.ContainsFunc(deployments.Items, func(d appsv1.Deployment) bool {
				// <deployment>-<pod template hash>-<suffix>
				rest, ok := strings.CutPrefix(name, d.Name+"-")
				return ok && strings.Count(rest, "-") == 1
			}) {
				continue
			}
			pod := &corev1.Pod{}
			err := cluster.Client.Get(ctx, client.ObjectKey{Namespace: framework.SystemNamespace, Name: name}, pod)
			if err != nil {
				return fmt.Errorf("the Lease %s is held by %q: %w", l.GetName(), holder, err)
			}
			if pod.DeletionTimestamp != nil {
				return fmt.Errorf("the Lease %s is held by %q, which is deleted", l.GetName(), holder)
			}
		}
		svc := &corev1.Service{}
		err := cluster.Client.Get(ctx, client.ObjectKey{Namespace: framework.SystemNamespace, Name: "percona-xtradb-cluster-operator"}, svc)
		if client.IgnoreNotFound(err) != nil {
			return err
		}
		if err == nil && len(svc.OwnerReferences) == 0 {
			return errors.New("the PXC operator hasn't set up its webhook Service yet")
		}
		return nil
	})
}

// backedUp returns a database of the installation with a backup storage.
func backedUp(t *testing.T) *framework.Database {
	t.Helper()
	for _, d := range installation.Databases {
		if d.BackupStorage != "" {
			return d
		}
	}
	t.Fatal("the installation has no database with backups")
	return nil
}

// listOf returns the objects of gvk in namespace, nil when the kind is
// gone.
func listOf(ctx context.Context, t *testing.T, gvk schema.GroupVersionKind, namespace string) []unstructured.Unstructured {
	t.Helper()
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	err := cluster.Client.List(ctx, l, client.InNamespace(namespace))
	if meta.IsNoMatchError(err) {
		return nil
	}
	require.NoError(t, err)
	return l.Items
}

// rollbackFrom returns the steps of switch to roll back from.
func rollbackFrom() []string {
	switch from := os.Getenv(rollbackFromEnv); {
	case from == "all":
		return ledger.SwitchSteps()
	case from != "":
		return strings.Split(from, ",")
	case cfg.Profile == framework.ProfileSmoke:
		return rollbackFromSmoke
	default:
		return rollbackFromFull
	}
}

// scenario captures the state, prepares the migration, has run take it
// as far as the scenario goes, rolls back, resuming once if run left a
// rollback crashed, and checks that v1 is back as it was. A scenario
// that fails stops the test: the next would start from a broken
// installation.
func scenario(ctx context.Context, t *testing.T, tool *framework.Tool, name string, run func(t *testing.T)) {
	t.Helper()
	ok := t.Run(name, func(t *testing.T) {
		v1 := recordV1(ctx, t)
		before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
		prepare(ctx, t, tool)
		writers := framework.StartWriters(ctx, cluster, installation.Databases, "rollback", 2*time.Second)
		t.Cleanup(func() { writers.Stop() })
		require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

		run(t)

		// What run crashed left the migration's lock held.
		rollbackV1(ctx, t, tool)
		stats := writers.Stop()
		require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
		framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
		framework.AssertUnchanged(ctx, t, before, framework.KeptAll, rollbackAllow...)
		assertV1Back(ctx, t, tool, v1)
		v1WritesAndBacksUp(ctx, t)
		databasesStable(ctx, t)
	})
	if !ok {
		t.Fatalf("v1 isn't back after the scenario %s: the next scenarios would start from a broken installation", name)
	}
}

// stableFor is how long every database must stay ready, with no container
// restarting, for databasesStable.
const stableFor = time.Minute

// databasesStable checks every database is ready again after the
// scenario's backup, and stays so for stableFor, with no container of its
// pods restarting: a database left in error fails its scenario, not the
// next one's plan. The PXC operator removes the binlog collector's
// timeline file each time it reconciles a succeeded backup, which races
// the collector: it exits on "update timeline file", and its restarts
// put the cluster in error until the operator stops (#100). That
// settles: the wait allows it, and names it when it doesn't.
func databasesStable(ctx context.Context, t *testing.T) {
	t.Helper()
	var restarts map[string]int32
	since := time.Time{}
	err := framework.Eventually(ctx, 15*time.Minute, 10*time.Second, "every database ready and stable for "+stableFor.String(), func() error {
		if err := installation.WaitReady(ctx, cluster, 20*time.Second); err != nil {
			since = time.Time{}
			return err
		}
		now, err := containerRestarts(ctx)
		if err != nil {
			return err
		}
		if since.IsZero() || !maps.Equal(now, restarts) {
			restarts, since = now, time.Now()
		}
		if time.Since(since) < stableFor {
			return fmt.Errorf("ready since %s, no container restarted", since.Format(time.TimeOnly))
		}
		return nil
	})
	if err != nil {
		for _, d := range installation.Databases {
			if d.Engine == framework.PXC && collectorDown(ctx, d) {
				t.Errorf("%s: the binlog collector crash-loops, %s", d.Key(), pxcCollectorIssue)
			}
		}
	}
	require.NoError(t, err)
}

// containerRestarts returns the restart count of each container of the
// databases' pods, by pod/container.
func containerRestarts(ctx context.Context) (map[string]int32, error) {
	out := make(map[string]int32)
	for _, d := range installation.Databases {
		pods := &corev1.PodList{}
		if err := cluster.Client.List(ctx, pods, client.InNamespace(d.Namespace)); err != nil {
			return nil, err
		}
		for _, p := range pods.Items {
			if !strings.HasPrefix(p.Name, d.Name+"-") || p.Status.Phase == corev1.PodSucceeded {
				continue
			}
			for _, cs := range p.Status.ContainerStatuses {
				out[p.Name+"/"+cs.Name] = cs.RestartCount
			}
		}
	}
	return out, nil
}

// scenarioIf runs scenario name when ok, and skips it otherwise: one
// that adopts needs a build of the tool that implements adopt.
func scenarioIf(ctx context.Context, t *testing.T, tool *framework.Tool, ok bool, name string, run func(t *testing.T)) {
	t.Helper()
	if !ok {
		t.Run(name, func(t *testing.T) { t.Skip("this build of the tool doesn't implement adopt yet (#3920)") })
		return
	}
	scenario(ctx, t, tool, name, run)
}

// adoptImplemented reports whether the tool implements adopt, by its
// help: the help of a phase not implemented yet says so.
func adoptImplemented(ctx context.Context, t *testing.T, tool *framework.Tool) bool {
	t.Helper()
	res, err := tool.Run(ctx, "--help")
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, res.String())
	for line := range strings.Lines(res.Stdout) {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "adopt" {
			return !strings.Contains(line, "not implemented")
		}
	}
	t.Fatalf("the tool's help lists no adopt: %s", res.Stdout)
	return false
}

// runSwitch runs switch with args, and the fault injection fault unless "", and
// requires it to exit with exit.
func runSwitch(ctx context.Context, t *testing.T, tool *framework.Tool, exit int, fault string, args ...string) *framework.Result {
	t.Helper()
	var env []string
	if fault != "" {
		env = []string{fault}
	}
	res := run(ctx, t, tool, exit, env, append([]string{"switch", "--yes", "--break-lock"}, args...)...)
	if exit == 0 {
		checkCoreImages(ctx, t)
	}
	return res
}

// rollbackV1 rolls back, breaking the lock a crash left.
func rollbackV1(ctx context.Context, t *testing.T, tool *framework.Tool) {
	t.Helper()
	res := run(ctx, t, tool, 0, nil, "rollback", "--yes", "--break-lock")
	assert.Contains(t, res.String(), "Left in place", "rollback says what it leaves")
}

// run runs the tool with env and args, writes its output to the
// artifacts, and requires it to exit with exit.
func run(ctx context.Context, t *testing.T, tool *framework.Tool, exit int, env []string, args ...string) *framework.Result {
	t.Helper()
	res, err := tool.RunEnv(ctx, env, args...)
	require.NoError(t, err)
	writeArtifact(t, fmt.Sprintf("%s-%d.txt", args[0], time.Now().UnixNano()), res.String())
	require.Equal(t, exit, res.ExitCode, res.String())
	return res
}

// migrationArgs are the arguments every plan and prepare of the lane
// takes.
type migrationArgs struct {
	// pins are the --provider arguments of plan.
	pins []string
}

// migration are the arguments of the lane's plans and prepares, which
// TestRollback sets first.
//
//nolint:gochecknoglobals // set once by TestRollback, whose tests run in turn.
var migration migrationArgs

// planFor returns the arguments that plan and prepare the migration of
// the installation as the switch lanes do: PostgreSQL on the release
// pinned below the adoption floor (wantPinned), until
// provider-percona-postgresql#152. It first deletes the databases no
// provider release takes over yet.
func planFor(ctx context.Context, t *testing.T, tool *framework.Tool) migrationArgs {
	t.Helper()
	var m migrationArgs
	var pins map[inventory.Engine]string
	pins, m.pins = planPins(ctx, t, tool)
	if engines := unplannable(pins); len(engines) > 0 {
		removeDatabases(ctx, t, engines)
	}
	require.NotEmpty(t, installation.Databases)
	return m
}

// prepare plans and prepares the migration, again after a rollback.
func prepare(ctx context.Context, t *testing.T, tool *framework.Tool) {
	t.Helper()
	args, _ := coreChartArgs(ctx, t)
	run(ctx, t, tool, 0, nil, slices.Concat([]string{"plan"}, args, migration.pins)...)
	run(ctx, t, tool, 0, nil, "prepare", "--yes")
}

// serverImage is the server's image repository in the core chart's
// values, which the controller's defaults to: the first image repository
// set there, ghcr.io/openeverest/openeverest in a published chart and
// openeverest.local/openeverest in the checkout's (make v1-to-v2-e2e-core).
var serverImage = regexp.MustCompile(`(?m)^    repository: [a-z0-9.-]+/\S+$`)

// brokenCoreChart returns the core chart with images that don't exist,
// for switch to fail at install-core, as when a registry is unreachable:
// the core chart's uninstall hook runs the same image, so a rollback
// that ran it could never uninstall v2.
func brokenCoreChart(ctx context.Context, t *testing.T) string {
	t.Helper()
	c := coreChart(ctx, t)
	in, err := os.ReadFile(c.Path)
	require.NoError(t, err)
	zr, err := gzip.NewReader(bytes.NewReader(in))
	require.NoError(t, err)
	tr := tar.NewReader(zr)
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	tw := tar.NewWriter(zw)
	changed := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		data, err := io.ReadAll(tr)
		require.NoError(t, err)
		if strings.Count(h.Name, "/") == 1 && strings.HasSuffix(h.Name, "/values.yaml") {
			loc := serverImage.FindIndex(data)
			require.NotNil(t, loc, "the core chart's values name the server's image repository")
			data = slices.Concat(data[:loc[0]], []byte("    repository: ghcr.io/openeverest/does-not-exist"), data[loc[1]:])
			changed = true
			h.Size = int64(len(data))
		}
		require.NoError(t, tw.WriteHeader(h))
		_, err = tw.Write(data)
		require.NoError(t, err)
	}
	require.True(t, changed, "the core chart's values name its image repository")
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	p := filepath.Join(t.TempDir(), "openeverest-"+c.Version+".tgz")
	require.NoError(t, os.WriteFile(p, out.Bytes(), 0o600))
	return p
}

// v1State is what of v1 a rollback must restore exactly, besides what the
// State captures.
type v1State struct {
	// csvs are the CSVs each Subscription installed, by namespace/name.
	csvs map[string]string
	// releases are the v1 Helm releases, as "namespace/name chart-version".
	releases []string
	// values are the user-supplied values of each v1 release.
	values map[string]string
	// namespaceMeta is the managed-by label and the Helm annotations of
	// each DB namespace.
	namespaceMeta map[string]string
}

func recordV1(ctx context.Context, t *testing.T) *v1State {
	t.Helper()
	s := &v1State{csvs: subscriptionCSVs(ctx, t), releases: helmReleases(ctx, t).v1}
	s.values = releaseValues(ctx, t, s.releases)
	s.namespaceMeta = namespaceMeta(ctx, t, installation.V1.DBNamespaces())
	require.NotEmpty(t, s.releases)
	return s
}

// assertV1Back checks what the State doesn't: the same releases, with the
// same values, and operators, the DB namespaces' metadata, nothing of v2
// or of the migration left, v1's API serving its admin, and the
// migration back at prepare.
func assertV1Back(ctx context.Context, t *testing.T, tool *framework.Tool, before *v1State) {
	t.Helper()
	require.NoError(t, installation.WaitReady(ctx, cluster, time.Minute))
	assert.Equal(t, before.csvs, subscriptionCSVs(ctx, t), "OLM runs the operators at the CSVs v1 ran")
	helm := helmReleases(ctx, t)
	assert.ElementsMatch(t, before.releases, helm.v1, "the v1 releases are back")
	assert.Empty(t, helm.v2, "no v2 release is left")
	assert.Equal(t, before.values, releaseValues(ctx, t, helm.v1), "the v1 releases have their values")
	assert.Equal(t, before.namespaceMeta, namespaceMeta(ctx, t, installation.V1.DBNamespaces()),
		"the DB namespaces have v1's labels and Helm annotations again",
	)
	for _, d := range installation.Databases {
		managers, err := cluster.Kubectl(ctx, "get", d.UpstreamGVK().Kind, "-n", d.Namespace, d.Name, "-o", "jsonpath={.metadata.managedFields[*].manager}")
		require.NoError(t, err)
		assert.NotContains(t, managers, "provider-", "%s: a v2 provider still owns fields of its custom resource", d.Key())
	}
	for _, kind := range []string{"backupstorages.backup.openeverest.io", "monitoringdestinations.monitoring.openeverest.io", "instances.core.openeverest.io"} {
		out, _ := cluster.Kubectl(ctx, "get", kind, "-A", "-o", "name") // the kind may be gone.
		assert.Empty(t, strings.TrimSpace(out), "no %s is left", kind)
	}
	for _, s := range managedSecrets(ctx, t) {
		assert.NotContains(t, s, "-export-", "the cluster's copy of the export is deleted")
		assert.NotContains(t, s, "-ledger-", "the ledger is deleted")
		assert.True(t, strings.HasPrefix(s, "everest-system/"), "%s: adopt's copies and snapshots are deleted", s)
	}
	webhooks, err := cluster.Kubectl(ctx, "get", "validatingwebhookconfigurations,mutatingwebhookconfigurations", "-o", "name")
	require.NoError(t, err)
	assert.NotContains(t, webhooks, "percona-xtradbcluster-webhook", "the webhook v2's PXC operator created is deleted")
	crds, err := cluster.Kubectl(ctx, "get", "crds", "-o", "name")
	require.NoError(t, err)
	assert.NotContains(t, crds, ".openeverest.io", "v2's CRDs are deleted: v1's next upgrade fails on them")

	svc := &corev1.Service{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: framework.SystemNamespace, Name: "everest"}, svc))
	assert.NotContains(t, svc.Labels, common.ServerServiceLabel, "v2's controller no longer keeps the server's Service")
	assert.NotEqual(t, common.ServerSelectorLabels(), svc.Spec.Selector, "the server's Service selects v1's server")

	api, err := framework.LoginV1(ctx, cluster, "admin", framework.AdminPassword)
	require.NoError(t, err, "v1's admin logs in")
	defer api.Close()
	for _, ns := range installation.V1.DBNamespaces() {
		var list struct {
			Items []json.RawMessage `json:"items"`
		}
		require.NoError(t, api.Do(ctx, http.MethodGet, "/v1/namespaces/"+ns+"/database-clusters", nil, &list))
		want := 0
		for _, d := range installation.Databases {
			if d.Namespace == ns {
				want++
			}
		}
		assert.Len(t, list.Items, want, "v1's API lists the databases of %s", ns)
	}

	st := status(ctx, t, tool)
	assert.Equal(t, string(state.StateRolledBack), st.State)
	assert.Contains(t, st.Next, "prepare")
	for _, d := range st.Databases {
		assert.Equal(t, state.DBv1, d.State, d.Key())
	}
}

// v1WritesAndBacksUp checks that v1 is in charge again: an edit through
// its API reaches the Percona custom resource, and a backup it takes
// succeeds. The edit, a backup schedule, is undone, and changes no pod.
func v1WritesAndBacksUp(ctx context.Context, t *testing.T) {
	t.Helper()
	i := slices.IndexFunc(installation.Databases, func(d *framework.Database) bool {
		return d.BackupStorage != "" && (d.Engine == framework.PXC || d.Engine == framework.PSMDB)
	})
	if i < 0 {
		t.Log("no PXC or PSMDB database with backups: v1's write and backup are not checked")
		return
	}
	d := installation.Databases[i]
	api, err := framework.LoginV1(ctx, cluster, "admin", framework.AdminPassword)
	require.NoError(t, err)
	defer api.Close()
	path := "/v1/namespaces/" + d.Namespace + "/database-clusters/" + d.Name
	schedule := map[string]any{"name": "rollback-check", "enabled": true, "schedule": "0 3 * * *", "backupStorageName": d.BackupStorage, "retentionCopies": int64(1)}

	edit := func(add bool) {
		require.NoError(t, framework.Eventually(ctx, 2*time.Minute, 5*time.Second, "edit "+d.Key()+" through v1's API", func() error {
			dc := map[string]any{}
			if err := api.Do(ctx, http.MethodGet, path, nil, &dc); err != nil {
				return err
			}
			schedules, _, _ := unstructured.NestedSlice(dc, "spec", "backup", "schedules")
			schedules = slices.DeleteFunc(schedules, func(s any) bool { m, _ := s.(map[string]any); return m["name"] == "rollback-check" })
			if add {
				schedules = append(schedules, schedule)
			}
			if err := unstructured.SetNestedSlice(dc, schedules, "spec", "backup", "schedules"); err != nil {
				return framework.Permanent(err)
			}
			return api.Do(ctx, http.MethodPut, path, dc, nil)
		}))
	}
	scheduled := func() (bool, error) {
		cr, err := framework.Get(ctx, cluster.Client, d.UpstreamGVK(), d.Namespace, d.Name)
		if err != nil {
			return false, err
		}
		field := []string{"spec", "backup", "schedule"}
		if d.Engine == framework.PSMDB {
			field = []string{"spec", "backup", "tasks"}
		}
		tasks, _, _ := unstructured.NestedSlice(cr.Object, field...)
		return slices.ContainsFunc(tasks, func(s any) bool { m, _ := s.(map[string]any); return m["name"] == "rollback-check" }), nil
	}
	reaches := func(want bool) {
		require.NoError(t, framework.Eventually(ctx, 3*time.Minute, 5*time.Second, "v1's operator to write the schedule to "+d.Key(), func() error {
			got, err := scheduled()
			if err == nil && got != want {
				err = fmt.Errorf("scheduled: %t", got)
			}
			return err
		}))
	}
	edit(true)
	reaches(true)
	edit(false)
	reaches(false)

	name := fmt.Sprintf("rollback-check-%d", time.Now().Unix())
	require.NoError(t, api.Create(ctx, "/v1/namespaces/"+d.Namespace+"/database-cluster-backups", map[string]any{
		"apiVersion": framework.DatabaseClusterBackupGVK.GroupVersion().String(),
		"kind":       framework.DatabaseClusterBackupGVK.Kind,
		"metadata":   map[string]any{"name": name, "namespace": d.Namespace},
		"spec":       map[string]any{"dbClusterName": d.Name, "backupStorageName": d.BackupStorage},
	}))
	require.NoError(t, framework.Eventually(ctx, 20*time.Minute, 10*time.Second, "v1's backup "+name, func() error {
		b, err := framework.Get(ctx, cluster.Client, framework.DatabaseClusterBackupGVK, d.Namespace, name)
		if err != nil {
			return err
		}
		switch s, _, _ := unstructured.NestedString(b.Object, "status", "state"); s {
		case "Succeeded":
			return nil
		case "Failed", "Error":
			return framework.Permanent(fmt.Errorf("the backup is %s", s))
		default:
			return fmt.Errorf("the backup is %q", s)
		}
	}))
}

// upgradeV1 upgrades v1 the way it was installed, as a user would after
// giving up on the migration for now, and checks that it serves every
// database.
func upgradeV1(ctx context.Context, t *testing.T) {
	t.Helper()
	to := os.Getenv(upgradeToEnv)
	if to == "" {
		to = "1.18.0"
	}
	if to == "none" || to == cfg.V1Version {
		t.Skipf("v1 %s: no upgrade to %s", cfg.V1Version, to)
	}
	out, err := installation.V1.Upgrade(ctx, cluster, to)
	writeArtifact(t, "v1-upgrade.txt", out)
	require.NoError(t, err, out)
	require.NoError(t, installation.WaitReady(ctx, cluster, 15*time.Minute))
	helm := helmReleases(ctx, t)
	assert.Contains(t, strings.Join(helm.v1, "\n"), "openeverest-"+to, "the v1 release is at %s", to)
	v1WritesAndBacksUp(ctx, t)
}

// namespaceMeta returns the managed-by label and the Helm annotations of
// each namespace.
func namespaceMeta(ctx context.Context, t *testing.T, namespaces []string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	for _, ns := range namespaces {
		meta, err := cluster.Kubectl(ctx, "get", "namespace", ns, "-o", `jsonpath=managed-by={.metadata.labels.app\.kubernetes\.io/managed-by}`+
			` release={.metadata.annotations.meta\.helm\.sh/release-name}/{.metadata.annotations.meta\.helm\.sh/release-namespace}`,
		)
		require.NoError(t, err)
		out[ns] = meta
	}
	return out
}

// managedSecrets returns the Secrets the tool labels as its own, as
// namespace/name.
func managedSecrets(ctx context.Context, t *testing.T) []string {
	t.Helper()
	out, err := cluster.Kubectl(ctx, "get", "secrets", "-A", "-l", state.ManagedByLabel+"="+state.ManagedBy,
		"-o", `jsonpath={range .items[*]}{.metadata.namespace}/{.metadata.name}{"\n"}{end}`,
	)
	require.NoError(t, err)
	return strings.Fields(out)
}

// subscriptionCSVs returns the CSV each Subscription of the DB namespaces
// installed, by namespace/name.
func subscriptionCSVs(ctx context.Context, t *testing.T) map[string]string {
	t.Helper()
	out := make(map[string]string)
	for _, ns := range installation.V1.DBNamespaces() {
		raw, err := cluster.Kubectl(ctx, "get", "subscriptions.operators.coreos.com", "-n", ns, "-o",
			`jsonpath={range .items[*]}{.metadata.name}{" "}{.status.installedCSV}{"\n"}{end}`,
		)
		if err != nil && strings.Contains(err.Error(), "the server doesn't have a resource type") {
			continue
		}
		require.NoError(t, err)
		for line := range strings.Lines(raw) {
			if f := strings.Fields(line); len(f) == 2 {
				out[ns+"/"+f[0]] = f[1]
			}
		}
	}
	return out
}

type releases struct {
	v1, v2 []string
}

// helmReleases returns the Helm releases of the cluster, as
// "namespace/name chart-version", split by OpenEverest line.
func helmReleases(ctx context.Context, t *testing.T) releases {
	t.Helper()
	raw, err := cluster.Helm(ctx, "list", "-A", "-a", "-o", "json")
	require.NoError(t, err)
	var list []struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		Chart     string `json:"chart"`
		Status    string `json:"status"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &list))
	var r releases
	for _, l := range list {
		id := fmt.Sprintf("%s/%s %s", l.Namespace, l.Name, l.Chart)
		switch {
		case strings.HasPrefix(l.Chart, "everest-db-namespace-"), strings.HasPrefix(l.Chart, "openeverest-1."):
			assert.Equal(t, "deployed", l.Status, id)
			r.v1 = append(r.v1, id)
		case strings.HasPrefix(l.Chart, "openeverest-"), strings.HasPrefix(l.Chart, "provider-"):
			r.v2 = append(r.v2, id+" "+l.Status)
		}
	}
	return r
}

// releaseValues returns the user-supplied values of each release of
// releases, as helmReleases names them, by namespace/name.
func releaseValues(ctx context.Context, t *testing.T, releases []string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	for _, r := range releases {
		key, _, _ := strings.Cut(r, " ")
		ns, name, _ := strings.Cut(key, "/")
		values, err := cluster.Helm(ctx, "get", "values", "-n", ns, name, "-o", "json")
		require.NoError(t, err)
		out[key] = values
	}
	return out
}

// status returns the tool's status of the migration.
func status(ctx context.Context, t *testing.T, tool *framework.Tool) *cli.Status {
	t.Helper()
	res, err := tool.Run(ctx, "status", "--json")
	require.NoError(t, err)
	writeArtifact(t, fmt.Sprintf("status-%d.json", time.Now().Unix()), res.Stdout)
	st := &cli.Status{}
	require.NoError(t, res.DecodeJSON(st), res.String())
	return st
}

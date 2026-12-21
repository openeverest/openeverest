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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/adopt"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/cli"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/plan"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// The lanes of the scenarios that change v1 for good. Each needs a cluster
// of its own: E2E_LANE selects one, and the scenarios of the other lanes
// skip.
const (
	laneFullSmoke   = "full-smoke"
	laneEngines     = "engines"
	laneAdoptFaults = "adopt-faults"
)

// The v2 kinds the scenarios check.
//
//nolint:gochecknoglobals // constants.
var (
	instanceGVK     = schema.GroupVersionKind{Group: "core.openeverest.io", Version: "v1alpha1", Kind: "Instance"}
	backupGVK       = schema.GroupVersionKind{Group: "backup.openeverest.io", Version: "v1alpha1", Kind: "Backup"}
	backupImportGVK = schema.GroupVersionKind{Group: "backup.openeverest.io", Version: "v1alpha1", Kind: "BackupImport"}
	restoreGVK      = schema.GroupVersionKind{Group: "backup.openeverest.io", Version: "v1alpha1", Kind: "Restore"}
	crdGVK          = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"}
)

// requireLane skips the test unless E2E_LANE is lane.
func requireLane(t *testing.T, lane string) {
	t.Helper()
	if cfg.Lane != lane {
		t.Skipf("runs in lane %s only: set E2E_LANE=%s, on a cluster of its own", lane, lane)
	}
}

// migrationTool returns the tool with the work directory the whole
// migration shares: adopt and finalize read the plan prepare wrote.
func migrationTool(t *testing.T) *framework.Tool {
	t.Helper()
	dir := filepath.Join(cfg.Artifacts, "workdirs", "migration")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	return &framework.Tool{Path: toolPath, Cluster: cluster, Workdir: dir, Args: cfg.ToolArgs}
}

// migrationCoreChart returns the OpenEverest chart plan installs, which a
// build of the tool from a checkout can't name: E2E_CORE_CHART, or else
// the release E2E_CORE_CHART_VERSION names, by default the latest v2
// release, downloaded to the artifacts.
func migrationCoreChart(ctx context.Context, t *testing.T) string {
	t.Helper()
	if p := os.Getenv("E2E_CORE_CHART"); p != "" {
		return p
	}
	version := os.Getenv("E2E_CORE_CHART_VERSION")
	if version == "" {
		version = "2.0.0-alpha.2"
	}
	p := filepath.Join(cfg.Artifacts, "openeverest-"+version+".tgz")
	if _, err := os.Stat(p); err == nil { //nolint:gosec // a file in the artifacts directory.
		return p
	}
	data, _, err := plan.FetchCoreChart(ctx, nil, plan.DefaultCoreRepository, version)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, data, 0o600)) //nolint:gosec // a file in the artifacts directory.
	return p
}

// adoptOutage is the longest outage adopt may cause a database: it
// replaces each pod once, and a single-node database is down while its pod
// restarts.
func adoptOutage(*framework.Database) time.Duration { return 3 * time.Minute }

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

	res, err := tool.Run(ctx, "run", "--yes", "--until", "switch", "--core-chart", migrationCoreChart(ctx, t))
	require.NoError(t, err)
	writeArtifact(t, "run-until-switch.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())

	stats := writers.Stop()
	framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	after, err := framework.TakeSnapshot(ctx, cluster, installation.Databases, installation.Rows)
	require.NoError(t, err)
	assert.Empty(t, framework.Diff(baseline, after, framework.KeptAll), "switch must not touch a database")
	baseline = after
}

// TestMigrate is full-smoke: run --yes --finalize on the whole
// installation, with a writer on every database. Every pod is replaced at
// most once, and only by adopt; the data, credentials and endpoints work;
// every Instance is Ready; the first v2 backup succeeds and a v1 backup
// restores through its import; nothing of v1 remains. With the full
// profile it checks the platform too: the v1 accounts log in to v2 with
// their passwords, RBAC grants them what it did, and PMM keeps reporting
// to the same server.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestMigrate(t *testing.T) {
	requireLane(t, laneFullSmoke)
	ctx := context.Background()
	tool := migrationTool(t)
	platform := recordPlatform(ctx, t)

	switchToV2(ctx, t, tool)

	watcher := watchPods(ctx, t, installation.Databases)
	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	res, err := tool.Run(ctx, "run", "--yes", "--finalize")
	require.NoError(t, err)
	writeArtifact(t, "run-finalize.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())

	stats := writers.Stop()
	replaced := watcher.Stop()
	framework.CheckOutages(t, installation.Databases, stats, adoptOutage)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))

	adopted := readAdoptReport(t, tool)
	checkAdopted(ctx, t, installation.Databases, adopted, replaced)

	t.Run("v1 is gone", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		checkV1Gone(ctx, t)
	})
	t.Run("platform", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		platform.check(ctx, t)
	})
	t.Run("v1 backups restore", func(t *testing.T) { //nolint:paralleltest // checks of one migration.
		for _, d := range installation.Databases {
			if d.BackupStorage != "" {
				restoreV1Backup(ctx, t, d)
			}
		}
	})
}

// TestMigrateEngines adopts the databases one at a time, each in a
// subtest named after it, which is the engine lane: E2E_LANE=engines
// E2E_RUN=TestMigrateEngines/psmdb-sharded runs that lane alone. The
// other databases keep running under v1's handover state meanwhile.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestMigrateEngines(t *testing.T) {
	requireLane(t, laneEngines)
	ctx := context.Background()
	tool := migrationTool(t)
	switchToV2(ctx, t, tool)

	for _, d := range installation.Databases {
		t.Run(d.Name, func(t *testing.T) { //nolint:paralleltest // adoptions run in turn.
			dbs := []*framework.Database{d}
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
			framework.CheckOutages(t, dbs, stats, adoptOutage)
			require.NoError(t, framework.VerifyWrites(ctx, cluster, dbs, stats))
			checkAdopted(ctx, t, dbs, readAdoptReport(t, tool), replaced)
			if d.BackupStorage != "" {
				restoreV1Backup(ctx, t, d)
			}
		})
	}
}

// TestAdoptResumesAfterCrash crashes adopt at its riskiest points, in
// turn, and runs it again after each crash: the handover patch sent but
// not recorded, the provider taking over, the Instance created but not
// recorded. The last run, without a fault, must finish every adoption with
// each pod replaced at most once.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestAdoptResumesAfterCrash(t *testing.T) {
	requireLane(t, laneAdoptFaults)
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
	for _, fault := range []string{
		"crash-mid:adopt/*/*/" + adopt.StepHandover,
		"crash-after:adopt/*/*/" + adopt.StepWaitReady,
		"crash-mid:adopt/*/*/" + adopt.StepCreateInstance,
	} {
		res, err := tool.RunEnv(ctx, []string{framework.FaultEnv(fault)}, args...)
		require.NoError(t, err)
		writeArtifact(t, "adopt-"+strings.NewReplacer(":", "_", "/", "_", "*", "x").Replace(fault)+".txt", res.String())
		require.Equal(t, steps.ExitCrash, res.ExitCode, "%s: %s", fault, res.String())
		args = []string{"adopt", "--all", "--yes", "--break-lock"}
	}
	res, err := tool.Run(ctx, args...)
	require.NoError(t, err)
	writeArtifact(t, "adopt.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())

	stats := writers.Stop()
	replaced := watcher.Stop()
	framework.CheckOutages(t, installation.Databases, stats, adoptOutage)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	checkAdopted(ctx, t, installation.Databases, nil, replaced)

	res, err = tool.Run(ctx, "finalize", "--yes")
	require.NoError(t, err)
	writeArtifact(t, "finalize.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())
	checkV1Gone(ctx, t)
}

// readAdoptReport returns what the last adopt reported, by database.
func readAdoptReport(t *testing.T, tool *framework.Tool) map[string]adopt.Result {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(tool.Workdir, "adopt.json"))
	require.NoError(t, err, "adopt wrote no report")
	var r struct {
		Payload cli.AdoptResult `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(raw, &r))
	out := make(map[string]adopt.Result, len(r.Payload.Databases))
	for _, d := range r.Payload.Databases {
		out[d.Database] = d
	}
	return out
}

// checkAdopted checks the databases dbs after their adoption: their
// identity, credentials and rows kept, each pod replaced at most once, the
// Instance Ready and controlling the cluster, the connection details
// working, and their first v2 backup and v1 import done. reports is what
// adopt reported, nil when adopt ran more than once.
func checkAdopted(ctx context.Context, t *testing.T, dbs []*framework.Database, reports map[string]adopt.Result, replaced map[string]int) {
	t.Helper()
	after, err := framework.TakeSnapshot(ctx, cluster, dbs, installation.Rows)
	require.NoError(t, err)
	before := &framework.Snapshot{Databases: map[string]*framework.DatabaseSnapshot{}}
	for _, d := range dbs {
		before.Databases[d.Key()] = baseline.Databases[d.Key()]
	}
	assert.Empty(t, framework.Diff(before, after, framework.Kept{Identity: true, Credentials: true, Rows: true}))
	for pod, n := range replaced {
		assert.LessOrEqual(t, n, 1, "pod %s was replaced %d times", pod, n)
	}
	for _, d := range dbs {
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		require.NoError(t, err, d.Key())
		assert.True(t, conditionTrue(in, "Ready"), "%s: the Instance isn't Ready", d.Key())
		cr, err := framework.Get(ctx, cluster.Client, d.UpstreamGVK(), d.Namespace, d.Name)
		require.NoError(t, err, d.Key())
		owner := metav1ControllerUID(cr)
		assert.Equal(t, in.GetUID(), owner, "%s: the Instance doesn't control the cluster", d.Key())
		checkConnectionDetails(ctx, t, d, in)
		if r, ok := reports[d.Key()]; ok {
			assert.Equal(t, "adopted", string(r.State), d.Key())
			t.Logf("%s: replaced %v, restarted %v, notes %v", d.Key(), r.ReplacedPods, r.RestartedPods, r.Notes)
		}
		if d.BackupStorage == "" {
			continue
		}
		b, err := framework.Get(ctx, cluster.Client, backupGVK, d.Namespace, d.Name+"-post-adoption-"+d.BackupStorage)
		if assert.NoError(t, err, "%s: no post-adoption backup", d.Key()) {
			s, _, _ := unstructured.NestedString(b.Object, "status", "state")
			assert.Equal(t, "Succeeded", s, "%s: the first v2 backup", d.Key())
		}
		imp, err := importOf(ctx, d)
		if assert.NoError(t, err, d.Key()) {
			s, _, _ := unstructured.NestedString(imp.Object, "status", "state")
			n, _, _ := unstructured.NestedInt64(imp.Object, "status", "discoveredCount")
			assert.Equal(t, "Succeeded", s, "%s: the import of v1's backups", d.Key())
			assert.Positive(t, n, "%s: the import found no v1 backup", d.Key())
		}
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

// importOf returns the BackupImport adopt made for the storage of d.
func importOf(ctx context.Context, d *framework.Database) (*unstructured.Unstructured, error) {
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(backupImportGVK.GroupVersion().WithKind(backupImportGVK.Kind + "List"))
	if err := cluster.Client.List(ctx, l, client.InNamespace(d.Namespace)); err != nil {
		return nil, err
	}
	for i := range l.Items {
		if s, _, _ := unstructured.NestedString(l.Items[i].Object, "spec", "storageRef", "name"); s == d.BackupStorage {
			return &l.Items[i], nil
		}
	}
	return nil, fmt.Errorf("no BackupImport of storage %s in %s", d.BackupStorage, d.Namespace)
}

// restoreV1Backup restores, in place, the v1 backup of d that adopt
// imported, and checks the row written before it reads back while a row
// written after it is gone.
func restoreV1Backup(ctx context.Context, t *testing.T, d *framework.Database) {
	t.Helper()
	w := &framework.Workload{Cluster: cluster}
	require.NoError(t, w.Write(ctx, d, 2, "written-after-the-v1-backup"))
	backup := importedBackup(ctx, t, d)
	if backup == "" {
		return
	}
	r := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"instanceRef": map[string]any{"name": d.Name},
			"dataSource":  map[string]any{"type": "Backup", "backup": map[string]any{"backupRef": map[string]any{"name": backup}}},
		},
	}}
	r.SetGroupVersionKind(restoreGVK)
	r.SetNamespace(d.Namespace)
	r.SetName(d.Name + "-from-v1")
	require.NoError(t, cluster.Client.Create(ctx, r))
	var failed error
	require.NoError(t, framework.Eventually(ctx, 30*time.Minute, 10*time.Second, "restore "+d.Key()+" from its v1 backup", func() error {
		got, err := framework.Get(ctx, cluster.Client, restoreGVK, d.Namespace, r.GetName())
		if err != nil {
			return err
		}
		switch s, _, _ := unstructured.NestedString(got.Object, "status", "state"); s {
		case "Succeeded":
			return nil
		case "Failed", "Error":
			msg, _, _ := unstructured.NestedString(got.Object, "status", "message")
			failed = fmt.Errorf("the restore %s: %s", s, msg)
			return nil
		default:
			return fmt.Errorf("the restore is %q", s)
		}
	}))
	require.NoError(t, failed, d.Key())
	require.NoError(t, framework.Eventually(ctx, 15*time.Minute, 10*time.Second, "read "+d.Key()+" after the restore", func() error {
		v, err := w.Read(ctx, d, 1)
		if err != nil {
			return err
		}
		if want := installation.Rows[1]; v != want {
			return fmt.Errorf("row 1 reads %q, want %q", v, want)
		}
		return nil
	}))
	v, _ := w.Read(ctx, d, 2)
	assert.Empty(t, v, "%s: a row written after the v1 backup survived its restore", d.Key())
}

// importedBackup returns the name of a Backup the import of d's storage
// made from a v1 backup of d: its path is under d's name.
func importedBackup(ctx context.Context, t *testing.T, d *framework.Database) string {
	t.Helper()
	var name string
	var paths []string
	err := framework.Eventually(ctx, 5*time.Minute, 10*time.Second, "an imported backup of "+d.Key(), func() error {
		l := &unstructured.UnstructuredList{}
		l.SetGroupVersionKind(backupGVK.GroupVersion().WithKind(backupGVK.Kind + "List"))
		if err := cluster.Client.List(ctx, l, client.InNamespace(d.Namespace)); err != nil {
			return err
		}
		paths = paths[:0]
		for i := range l.Items {
			b := l.Items[i].Object
			path, _, _ := unstructured.NestedString(b, "spec", "origin", "external", "path")
			storage, _, _ := unstructured.NestedString(b, "spec", "storageRef", "name")
			state, _, _ := unstructured.NestedString(b, "status", "state")
			if path == "" || storage != d.BackupStorage {
				continue
			}
			paths = append(paths, path)
			if state == "Succeeded" && slices.Contains(strings.Split(path, "/"), d.Name) {
				name = l.Items[i].GetName()
				return nil
			}
		}
		return fmt.Errorf("none among the imported paths %v", paths)
	})
	assert.NoError(t, err, "%s: the import made no Backup of its v1 backup", d.Key())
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
	out, err := cluster.Helm(ctx, "list", "-A", "-o", "json")
	require.NoError(t, err)
	var releases []struct {
		Name  string `json:"name"`
		Chart string `json:"chart"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &releases))
	for _, r := range releases {
		assert.False(t, strings.HasPrefix(r.Chart, "everest-1.") || strings.HasPrefix(r.Chart, "everest-db-namespace-1."),
			"the v1 Helm release %s (%s) remains", r.Name, r.Chart,
		)
	}
	ns := &corev1.Namespace{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Name: framework.SystemNamespace}, ns))
	assert.Equal(t, baselineSystemNamespaceUID, ns.UID, "the system namespace was re-created")
}

// baselineSystemNamespaceUID is the UID of the system namespace before the
// migration, which it must keep.
//
//nolint:gochecknoglobals // recorded once, by switchToV2.
var baselineSystemNamespaceUID types.UID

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

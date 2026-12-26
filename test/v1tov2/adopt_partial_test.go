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
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/adopt"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/cli"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// TestAdoptPartial is the adopt-partial lane: what adopt refuses, and a
// migration that leaves a database behind. In turn:
//
//   - adopt refuses a database whose Instance someone else made, with
//     status 2, before it changes anything;
//   - adopt refuses a database whose Secret copy exists with other data
//     (T7), with status 2, before it changes anything;
//   - adopt --all --continue-on-error adopts every other database past one
//     that fails, and leaves that one as it was;
//   - finalize --drop-unadopted removes v1 and leaves that database running
//     without OpenEverest, with its data, Secrets and backups.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestAdoptPartial(t *testing.T) {
	framework.Lane(t, cfg, laneAdoptPartial)
	ctx := context.Background()
	tool := migrationTool(t)
	switchToV2(ctx, t, tool)

	order, err := adopt.Databases(readPlan(t, tool))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(order), 2, "the lane needs two databases")
	// The database adopt would adopt first is the one that fails, so that
	// --continue-on-error has the others to go on to.
	left := installation.Database(order[0].Key())
	require.NotNil(t, left)

	ok := t.Run("a foreign Instance is refused", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		checkForeignInstanceRefused(ctx, t, tool, order[len(order)-1].Key())
	}) && t.Run("a Secret copy with other data is refused", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		checkCopyConflictRefused(ctx, t, tool)
	}) && t.Run("continue-on-error", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
		checkContinueOnError(ctx, t, tool, left)
	})
	if ok {
		t.Run("drop-unadopted", func(t *testing.T) { //nolint:paralleltest // steps of one migration.
			checkDropUnadopted(ctx, t, tool, left)
		})
	}
}

// checkForeignInstanceRefused makes an Instance named after the database
// key, as someone other than the tool would, and checks adopt refuses the
// database with status 2, changing nothing. The Instance names no
// Provider, so that nothing acts on it.
func checkForeignInstanceRefused(ctx context.Context, t *testing.T, tool *framework.Tool, key string) {
	t.Helper()
	d := installation.Database(key)
	require.NotNil(t, d)
	foreign := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"providerRef": map[string]any{"name": "e2e-no-such-provider"}},
	}}
	foreign.SetGroupVersionKind(instanceGVK)
	foreign.SetNamespace(d.Namespace)
	foreign.SetName(d.Name)
	require.NoError(t, cluster.Client.Create(ctx, foreign))
	t.Cleanup(func() { deleteForeignInstance(context.WithoutCancel(ctx), t, foreign) })

	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
	res, err := tool.Run(ctx, "adopt", d.Key(), "--yes")
	require.NoError(t, err)
	writeArtifact(t, "adopt.txt", res.String())
	assert.Equal(t, cli.ExitBlocked, res.ExitCode, "adopt of %s, whose Instance someone else made: %s", d.Key(), res.String())
	framework.AssertUnchanged(ctx, t, before, framework.KeptAll, toolState(), framework.Allow{
		Group: instanceGVK.Group, Kind: instanceGVK.Kind, Namespace: d.Namespace, Name: d.Name, Parts: []string{framework.PartFinalizers},
		Why: "core's finalizer on the Instance the test made",
	})
}

// deleteForeignInstance deletes the Instance the test made, and waits
// until it is gone, dropping its finalizers if nothing removes them.
func deleteForeignInstance(ctx context.Context, t *testing.T, in *unstructured.Unstructured) {
	t.Helper()
	require.NoError(t, client.IgnoreNotFound(cluster.Client.Delete(ctx, in)))
	gone := func() error {
		_, err := framework.Get(ctx, cluster.Client, instanceGVK, in.GetNamespace(), in.GetName())
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err == nil {
			err = errStillThere
		}
		return err
	}
	if framework.Eventually(ctx, time.Minute, 2*time.Second, "delete the Instance the test made", gone) == nil {
		return
	}
	t.Logf("the Instance %s/%s the test made is still there: dropping its finalizers", in.GetNamespace(), in.GetName())
	patch := client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`))
	require.NoError(t, client.IgnoreNotFound(cluster.Client.Patch(ctx, in, patch)))
	require.NoError(t, framework.Eventually(ctx, time.Minute, 2*time.Second, "delete the Instance the test made", gone))
}

// errStillThere is the error of an object that should be gone.
var errStillThere = errors.New("still there")

// checkCopyConflictRefused makes the target of a Secret copy the plan
// lists, with other data than its source, and checks adopt refuses the
// database with status 2, changing nothing (T7): it never replaces a
// Secret with other data. v1 names its custom resources' Secrets as the
// provider does but for a users Secret the user made, so the full
// profile's a-team/pxc-proxysql is the one database with a copy.
func checkCopyConflictRefused(ctx context.Context, t *testing.T, tool *framework.Tool) {
	t.Helper()
	var key string
	var target types.NamespacedName
	for _, dp := range readPlan(t, tool).Databases {
		if len(dp.SecretCopies) > 0 {
			key = dp.Key()
			cp := dp.SecretCopies[0]
			target = types.NamespacedName{Namespace: cp.Namespace, Name: cp.Target}
			break
		}
	}
	if key == "" {
		if cfg.Profile == framework.ProfileSmoke {
			t.Skip("no database of the smoke profile has a Secret to copy: the full profile's a-team/pxc-proxysql has")
		}
		require.Fail(t, "no database of the plan has a Secret to copy")
	}
	conflict := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: target.Namespace, Name: target.Name},
		Data:       map[string][]byte{"e2e": []byte("not a copy")},
	}
	require.NoError(t, cluster.Client.Create(ctx, conflict))
	t.Cleanup(func() {
		assert.NoError(t, client.IgnoreNotFound(cluster.Client.Delete(context.WithoutCancel(ctx), conflict)))
	})

	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
	res, err := tool.Run(ctx, "adopt", key, "--yes")
	require.NoError(t, err)
	writeArtifact(t, "adopt.txt", res.String())
	assert.Equal(t, cli.ExitBlocked, res.ExitCode, "adopt of %s, whose Secret %s exists with other data: %s", key, target, res.String())
	assert.Contains(t, res.Stdout+res.Stderr, target.Name, "adopt doesn't name the Secret it refuses to replace")
	framework.AssertUnchanged(ctx, t, before, framework.KeptAll, toolState())
}

// checkContinueOnError runs adopt --all --continue-on-error with left
// failing before its first step, and checks adopt went on to adopt every
// other database, and left the one that failed as it was.
func checkContinueOnError(ctx context.Context, t *testing.T, tool *framework.Tool, left *framework.Database) {
	t.Helper()
	others := slices.DeleteFunc(slices.Clone(installation.Databases), func(d *framework.Database) bool { return d == left })
	allow := make([]framework.Allow, 0, 8*len(others))
	for _, d := range others {
		allow = append(allow, adoptAllowed(d)...)
	}
	before := framework.Capture(ctx, t, cluster, []*framework.Database{left}, installation.Rows, cfg.Artifacts)
	watcher := watchPods(ctx, t, others)
	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	fault := "fail-before:" + state.AdoptScope(left.Namespace, left.Name) + "/" + adopt.StepCopySecrets
	res, err := tool.RunEnv(ctx, []string{framework.FaultEnv(fault)}, "adopt", "--all", "--yes", "--continue-on-error")
	require.NoError(t, err)
	writeArtifact(t, "adopt.txt", res.String())
	assert.Equal(t, cli.ExitFailed, res.ExitCode, res.String())

	stats := writers.Stop()
	replaced := watcher.Stop()
	payload := readAdoptPayload(t, tool)
	assert.Empty(t, payload.NotAttempted, "adopt --continue-on-error stopped at %s", left.Key())
	reports := readAdoptReport(t, tool)
	if r, ok := reports[left.Key()]; assert.True(t, ok, "adopt reports nothing of %s", left.Key()) {
		assert.NotEqual(t, state.DBAdopted, r.State, "%s was adopted despite the fault", left.Key())
		assert.Contains(t, r.Error, "injected fault", left.Key())
	}

	checkAdoptOutages(ctx, t, tool, others, statsOf(stats, others))
	framework.CheckOutages(t, []*framework.Database{left}, statsOf(stats, []*framework.Database{left}), framework.NoOutage)
	// The adopted databases through verifyWrites: an adopted PG database's
	// writes from before its handover read as lost while
	// provider-percona-postgresql#152 is open, and must then be in public.
	require.NoError(t, framework.VerifyWrites(ctx, cluster, []*framework.Database{left}, statsOf(stats, []*framework.Database{left})))
	verifyWrites(ctx, t, others, statsOf(stats, others))
	checkAdopted(ctx, t, others, reports, replaced)
	framework.AssertUnchanged(ctx, t, before, framework.KeptAll, allow...)
	_, err = framework.Get(ctx, cluster.Client, instanceGVK, left.Namespace, left.Name)
	assert.True(t, apierrors.IsNotFound(err), "%s: an Instance exists: %v", left.Key(), err)
}

// statsOf returns the stats of dbs.
func statsOf(stats map[string]framework.WriterStats, dbs []*framework.Database) map[string]framework.WriterStats {
	out := make(map[string]framework.WriterStats, len(dbs))
	for _, d := range dbs {
		if st, ok := stats[d.Key()]; ok {
			out[d.Key()] = st
		}
	}
	return out
}

// checkDropUnadopted runs finalize --drop-unadopted with left never
// adopted, and a writer on every database. finalize must interrupt no
// database and change nothing but what it removes of v1: left keeps
// running without OpenEverest, its pods, data, credentials, Secrets and
// backups as they were, and no Instance controls it.
func checkDropUnadopted(ctx context.Context, t *testing.T, tool *framework.Tool, left *framework.Database) {
	t.Helper()
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))

	instancesReady(ctx, t, slices.DeleteFunc(slices.Clone(installation.Databases), func(d *framework.Database) bool { return d == left }))
	res, err := tool.Run(ctx, "finalize", "--yes", "--drop-unadopted")
	require.NoError(t, err)
	writeArtifact(t, "finalize.txt", res.String())
	require.Equal(t, 0, res.ExitCode, res.String())

	stats := writers.Stop()
	framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	framework.AssertUnchanged(ctx, t, before, framework.KeptAll, finalizeAllowed(nil)...)

	cr, err := framework.Get(ctx, cluster.Client, left.UpstreamGVK(), left.Namespace, left.Name)
	if assert.NoError(t, err, "%s: its custom resource is gone", left.Key()) {
		assert.Empty(t, controllerRefs(cr), "%s: something controls the dropped database", left.Key())
	}
	status := readStatus(ctx, t, tool)
	i := slices.IndexFunc(status.Databases, func(s cli.DatabaseStatus) bool { return s.Key() == left.Key() })
	if assert.GreaterOrEqual(t, i, 0, "status doesn't list %s", left.Key()) {
		assert.Equal(t, state.DBDropped, status.Databases[i].State, "status of %s", left.Key())
	}
	checkV1Gone(ctx, t)
}

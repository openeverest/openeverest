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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// idleAdoptBudget is the longest the idle database's adoption may take:
// about as long as a busy one's.
const idleAdoptBudget = 5 * time.Minute

// idleNote is the note adopt finishes with when the database's
// point-in-time recovery window hasn't opened in its grace period, as
// nothing committed since v2's first full backup.
const idleNote = "hasn't opened yet: it opens once a transaction commits after v2's first full backup"

// idleBackupTimeout is the --backup-timeout of the idle database's
// adoption: a backup adopt waits for that never ends fails the test in
// this time rather than in adopt's default hour.
const idleBackupTimeout = 15 * time.Minute

// idlePG is the engines lane's database that nothing writes to: a
// PostgreSQL database with point-in-time recovery, whose adoption must not
// wait for a transaction to commit (#4049). The writers of the others keep
// them busy.
func idlePG() *framework.Database {
	return &framework.Database{
		Namespace: framework.MainNamespace, Name: "pg-idle", Engine: framework.PostgreSQL, Version: framework.PGVersion,
		Proxy: "pgbouncer", BackupStorage: framework.MainStorage, PITR: true,
	}
}

// createIdle creates d through v1's API, as v1's UI does, and waits until
// v1 reports it ready and the first backup the PostgreSQL operator takes
// of it is done: a backup in progress blocks the migration. Nothing
// writes to it.
func createIdle(ctx context.Context, t *testing.T, d *framework.Database) {
	t.Helper()
	api, err := framework.LoginV1(ctx, cluster, "admin", framework.AdminPassword)
	require.NoError(t, err)
	defer api.Close()
	require.NoError(t, api.Create(ctx, "/v1/namespaces/"+d.Namespace+"/database-clusters", d.Object()), "create %s", d.Key())
	err = framework.Eventually(ctx, 20*time.Minute, 10*time.Second, d.Key()+" ready", func() error {
		dc, err := framework.Get(ctx, cluster.Client, framework.DatabaseClusterGVK, d.Namespace, d.Name)
		if err != nil {
			return err
		}
		if s, _, _ := unstructured.NestedString(dc.Object, "status", "status"); s != "ready" {
			return fmt.Errorf("%s is %q", d.Key(), s)
		}
		return nil
	})
	require.NoError(t, err)
	err = framework.Eventually(ctx, 20*time.Minute, 10*time.Second, "the first backup of "+d.Key(), func() error {
		l := &unstructured.UnstructuredList{}
		l.SetGroupVersionKind(framework.DatabaseClusterBackupGVK.GroupVersion().WithKind(framework.DatabaseClusterBackupGVK.Kind + "List"))
		if err := cluster.Client.List(ctx, l, client.InNamespace(d.Namespace)); err != nil {
			return err
		}
		n := 0
		for i := range l.Items {
			b := &l.Items[i]
			if db, _, _ := unstructured.NestedString(b.Object, "spec", "dbClusterName"); db != d.Name {
				continue
			}
			n++
			switch s, _, _ := unstructured.NestedString(b.Object, "status", "state"); s {
			case "Succeeded", "Failed", "Error":
			default:
				return fmt.Errorf("the backup %s is %q", b.GetName(), s)
			}
		}
		if n == 0 {
			return fmt.Errorf("no backup of %s yet", d.Key())
		}
		return nil
	})
	require.NoError(t, err)
}

// checkIdleAdoption adopts d, which nothing writes to, and checks the
// adoption completes, without waiting for a transaction to commit, and
// changes nothing of the other databases. Either the window opened, from
// after the handover, or adopt notes it hasn't and reports no first v2
// backup.
func checkIdleAdoption(ctx context.Context, t *testing.T, tool *framework.Tool, d *framework.Database) {
	t.Helper()
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
	start := time.Now()
	res, err := tool.Run(ctx, "adopt", d.Key(), "--yes", "--backup-timeout", idleBackupTimeout.String())
	require.NoError(t, err)
	writeArtifact(t, "adopt.txt", res.String())
	took := time.Since(start)
	require.Equal(t, 0, res.ExitCode, "adopting a database nothing writes to: %s", res.String())
	t.Logf("%s: adopted in %s", d.Key(), took.Round(time.Second))
	assert.Less(t, took, idleAdoptBudget, "%s: adopting a database nothing writes to takes about as long as a busy one", d.Key())

	r, ok := readAdoptReport(t, tool)[d.Key()]
	require.True(t, ok, "%s: adopt reported nothing", d.Key())
	assert.Equal(t, "adopted", string(r.State), d.Key())
	require.NotNil(t, r.HandoverAt, "%s: no handover time reported", d.Key())
	in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
	require.NoError(t, err)
	// Which way adopt went: the window may open within the grace period,
	// when something commits after the backup, such as the provider.
	if noted := slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, idleNote) }); noted {
		assert.Contains(t, res.String(), idleNote, "%s: the note isn't printed", d.Key())
		assert.Nil(t, r.FirstV2BackupAt, "%s: a first v2 backup is reported, though the window hasn't opened", d.Key())
		assert.NotContains(t, res.String(), "v2 recovers "+d.Key(), d.Key())
		t.Logf("%s: adopt noted that the window hasn't opened yet", d.Key())
	} else if assert.NotNil(t, r.FirstV2BackupAt, "%s: neither the note nor a first v2 backup is reported: %v", d.Key(), r.Notes) {
		assert.True(t, r.FirstV2BackupAt.After(r.HandoverAt.Time), "%s: the first v2 backup, %s, isn't after the handover, %s",
			d.Key(), r.FirstV2BackupAt, r.HandoverAt,
		)
		st, _, _ := unstructured.NestedString(storagePITR(in, d.BackupStorage), "state")
		assert.Equal(t, "Available", st, "%s: adopt reports a first v2 backup, and the window isn't open", d.Key())
		t.Logf("%s: the window was reported normally", d.Key())
	}
	assert.True(t, conditionTrue(in, "Ready"), "%s: the Instance isn't Ready: %s", d.Key(), conditionMessage(in, "Ready"))
	cr, err := framework.Get(ctx, cluster.Client, d.UpstreamGVK(), d.Namespace, d.Name)
	require.NoError(t, err)
	assert.Equal(t, in.GetUID(), metav1ControllerUID(cr), "%s: the Instance doesn't control the cluster", d.Key())
	framework.AssertUnchanged(ctx, t, before, framework.KeptAll, adoptAllowed(d)...)
}

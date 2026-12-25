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

package adopt

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// operatorBackup returns a backup of the engine's operator, of the
// cluster orders, with labels, and generateName unless "".
func operatorBackup(t *testing.T, engine inventory.Engine, name string, labels map[string]string, generateName string) *unstructured.Unstructured {
	t.Helper()
	gvk, ok := perconaBackupGVK(engine)
	require.True(t, ok)
	clusterField := map[inventory.Engine]string{
		inventory.EnginePXC: "pxcCluster", inventory.EnginePSMDB: "clusterName", inventory.EnginePostgreSQL: "pgCluster",
	}[engine]
	u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{clusterField: "orders"}}}
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(testNS)
	u.SetName(name)
	u.SetUID(types.UID("uid-" + name))
	u.SetLabels(labels)
	u.SetGenerateName(generateName)
	return u
}

// TestUnmarkOperatorBackups: adopt removes from each backup of the
// database's operator exactly what its provider mirrors it to a Backup
// by, and what the operator's schedule keeps it by, records it, and
// leaves the other labels, the other databases' backups and those of no
// schedule alone.
func TestUnmarkOperatorBackups(t *testing.T) {
	t.Parallel()

	cluster := map[string]string{"app.kubernetes.io/instance": "orders"}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{"app.kubernetes.io/instance": "orders"}
		maps.Copy(m, extra)
		return m
	}
	for _, tc := range []struct {
		engine inventory.Engine
		// scheduled is the backup a schedule took, and want what adopt
		// removes from it.
		scheduled *unstructured.Unstructured
		want      state.MarkRecord
		// onDemand is a backup of no schedule, which adopt leaves alone.
		onDemand *unstructured.Unstructured
		// mirrored says whether the provider would mirror a backup.
		mirrored func(*unstructured.Unstructured) bool
	}{
		{
			engine: inventory.EnginePSMDB,
			scheduled: operatorBackup(t, inventory.EnginePSMDB, "cron-orders-1",
				with(map[string]string{backupAncestorLabel: "daily", "percona.com/backup-type": "cron"}), "",
			),
			want:     state.MarkRecord{Labels: map[string]string{backupAncestorLabel: "daily"}},
			onDemand: operatorBackup(t, inventory.EnginePSMDB, "orders-b1", cluster, ""),
			// provider-percona-server-mongodb Mirror: the ancestor label.
			mirrored: func(u *unstructured.Unstructured) bool { return u.GetLabels()[backupAncestorLabel] != "" },
		},
		{
			engine: inventory.EnginePXC,
			scheduled: func() *unstructured.Unstructured {
				u := operatorBackup(t, inventory.EnginePXC, "cron-orders-1",
					with(map[string]string{backupAncestorLabel: "a1b2c-daily", pxcBackupTypeLabel: pxcBackupTypeCron}), "",
				)
				u.Object["schedulerName"] = "daily"
				return u
			}(),
			want: state.MarkRecord{
				Labels:        map[string]string{backupAncestorLabel: "a1b2c-daily", pxcBackupTypeLabel: pxcBackupTypeCron},
				SchedulerName: "daily",
			},
			onDemand: operatorBackup(t, inventory.EnginePXC, "orders-b1",
				with(map[string]string{pxcBackupTypeLabel: "xtrabackup"}), "",
			),
			// provider-percona-xtradb-cluster scheduledBackupName:
			// schedulerName, or the backup-type label cron.
			mirrored: func(u *unstructured.Unstructured) bool {
				s, _, _ := unstructured.NestedString(u.Object, "schedulerName")
				return s != "" || u.GetLabels()[pxcBackupTypeLabel] == pxcBackupTypeCron
			},
		},
		{
			engine:    inventory.EnginePostgreSQL,
			scheduled: operatorBackup(t, inventory.EnginePostgreSQL, "orders-repo1-full-abcde", cluster, "orders-repo1-full-"),
			want:      state.MarkRecord{GenerateName: "orders-repo1-full-"},
			onDemand:  operatorBackup(t, inventory.EnginePostgreSQL, "orders-b1", cluster, ""),
			// provider-percona-postgresql isScheduledBackup: generateName.
			mirrored: func(u *unstructured.Unstructured) bool { return u.GetGenerateName() != "" },
		},
	} {
		t.Run(string(tc.engine), func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			d.Plan.Engine = string(tc.engine)
			other := tc.scheduled.DeepCopy()
			other.SetName("cron-invoices-1")
			other.SetUID("uid-cron-invoices-1")
			require.NoError(t, unstructured.SetNestedField(other.Object, "invoices",
				"spec", map[inventory.Engine]string{
					inventory.EnginePXC: "pxcCluster", inventory.EnginePSMDB: "clusterName", inventory.EnginePostgreSQL: "pgCluster",
				}[tc.engine]))
			c := v1test.NewClient(t, nil, tc.scheduled, tc.onDemand, other)
			sc, out := newContext(t, c)
			require.NoError(t, sc.Ledger.Save(t.Context(), &state.Ledger{SystemNamespaceUID: "system"}))
			require.True(t, tc.mirrored(tc.scheduled), "the fixture is a backup the provider mirrors")

			require.NoError(t, runSteps(t, sc, d, &Result{}, StepUnmarkBackups))

			gvk, _ := perconaBackupGVK(tc.engine)
			got, err := kube.Get(t.Context(), c, gvk, testNS, tc.scheduled.GetName())
			require.NoError(t, err)
			assert.False(t, tc.mirrored(got), "the provider no longer mirrors it")
			assert.NotContains(t, got.GetLabels(), backupAncestorLabel, "the operator's schedule no longer keeps it")
			assert.Equal(t, "orders", got.GetLabels()["app.kubernetes.io/instance"], "the other labels stay")
			assert.Contains(t, out.String(), "so that v2 neither mirrors nor rotates it")
			for _, o := range []*unstructured.Unstructured{tc.onDemand, other} {
				kept, err := kube.Get(t.Context(), c, gvk, testNS, o.GetName())
				require.NoError(t, err)
				assert.Equal(t, o.GetLabels(), kept.GetLabels(), o.GetName())
				assert.Equal(t, o.GetGenerateName(), kept.GetGenerateName(), o.GetName())
			}

			l, err := sc.Ledger.Load(t.Context())
			require.NoError(t, err)
			want := tc.want
			want.Object = kube.RefOf(tc.scheduled)
			assert.Equal(t, []state.MarkRecord{want}, l.RemovedMarks)

			// A re-run changes nothing, and keeps the record.
			before := got.GetResourceVersion()
			require.NoError(t, runSteps(t, sc, d, &Result{}, StepUnmarkBackups))
			again, err := kube.Get(t.Context(), c, gvk, testNS, tc.scheduled.GetName())
			require.NoError(t, err)
			assert.Equal(t, before, again.GetResourceVersion())
			l, err = sc.Ledger.Load(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []state.MarkRecord{want}, l.RemovedMarks)
		})
	}
}

// TestUnmarkRecordsBeforeItRemoves: the marks are in the ledger before
// they are gone from the backup, so that rollback puts back what a crash
// in between left half done.
func TestUnmarkRecordsBeforeItRemoves(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	b := operatorBackup(t, inventory.EnginePSMDB, "cron-orders-1", map[string]string{backupAncestorLabel: "daily"}, "")
	var sc *steps.Context
	patched := 0
	c := interceptor.NewClient(v1test.NewClient(t, nil, b), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if obj.GetName() == b.GetName() {
				patched++
				l, err := sc.Ledger.Load(ctx)
				require.NoError(t, err)
				assert.Len(t, l.RemovedMarks, 1, "recorded before the patch")
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})
	sc, _ = newContext(t, c)
	require.NoError(t, sc.Ledger.Save(t.Context(), &state.Ledger{SystemNamespaceUID: "system"}))
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepUnmarkBackups))
	assert.Equal(t, 1, patched)
}

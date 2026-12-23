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
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/export"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// rollbackApp returns the tool with rollback, on the cluster c.
func rollbackApp(c client.Client, terminal bool) *app {
	a := mutatingApp(c, terminal, nil)
	a.phases = []phase{rollbackPhase()}
	return a
}

// startMigration records in c a migration whose switch started, with the
// ledger l and, unless files is nil, an export of files.
func startMigration(t *testing.T, c client.Client, l *state.Ledger, files map[string]string) {
	t.Helper()
	ctx := t.Context()
	store := state.NewStore(c, defaultNamespace)
	_, err := store.Update(ctx, func(p *state.Progress) error {
		p.Cluster.UID = v1test.ClusterUID
		p.Cluster.Namespace = defaultNamespace
		p.State = state.StateSwitching
		p.Phase(state.PhasePrepare).State = state.StepDone
		p.Phase(state.PhaseSwitch).State = state.StepFailed
		return nil
	})
	require.NoError(t, err)
	blobs := state.NewBlobStore(c, defaultNamespace)
	if l != nil {
		require.NoError(t, state.NewLedgerStore(blobs, store, "").Save(ctx, l))
	}
	if files != nil {
		e := &export.Export{Files: make(map[string][]byte), Manifest: export.Manifest{SchemaVersion: export.SchemaVersion}}
		for _, p := range slices.Sorted(maps.Keys(files)) {
			e.Files[p] = []byte(files[p])
			sum := sha256.Sum256(e.Files[p])
			e.Manifest.Files = append(e.Manifest.Files, export.File{Path: p, SHA256: hex.EncodeToString(sum[:]), Size: len(files[p])})
		}
		_, err := export.Store(ctx, blobs, store, e)
		require.NoError(t, err)
	}
}

func TestRollbackRefuses(t *testing.T) {
	t.Parallel()

	controller := true
	adopted := &unstructured.Unstructured{}
	adopted.SetAPIVersion("pxc.percona.com/v1")
	adopted.SetKind("PerconaXtraDBCluster")
	adopted.SetNamespace("db")
	adopted.SetName("orders")
	adopted.SetUID("cr-1")
	adopted.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: "orders", UID: "i-1", Controller: &controller}})
	adoptedLedger := &state.Ledger{PerconaCRs: []state.PerconaCRRecord{{ObjRef: kube.RefOf(adopted)}}}
	userStorage := &unstructured.Unstructured{}
	userStorage.SetAPIVersion("backup.openeverest.io/v1alpha1")
	userStorage.SetKind("BackupStorage")
	userStorage.SetNamespace("db")
	userStorage.SetName("s3-new")
	storageCRD := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
		"metadata": map[string]any{"name": "backupstorages.backup.openeverest.io"},
		"spec": map[string]any{
			"group": "backup.openeverest.io", "names": map[string]any{"kind": "BackupStorage", "plural": "backupstorages"},
			"versions": []any{map[string]any{"name": "v1alpha1", "served": true, "storage": true}},
		},
	}}
	exported := map[string]string{"namespaces/db.yaml": "kind: Namespace\nmetadata:\n  name: db\n"}

	testCases := []struct {
		name     string
		ledger   *state.Ledger
		export   map[string]string
		objs     []client.Object
		started  bool
		terminal bool
		yes      bool
		wantErr  string
	}{
		{name: "nothing started", wantErr: "nothing to roll back"},
		{name: "no ledger", started: true, export: exported, yes: true, wantErr: "no ledger recorded"},
		{name: "no export", started: true, ledger: &state.Ledger{}, yes: true, wantErr: "no export of v1"},
		{name: "a database adopted", started: true, ledger: adoptedLedger, export: exported, yes: true, wantErr: "an Instance controls the database of db/orders (Instance orders)"},
		{name: "a storage created through v2", started: true, ledger: &state.Ledger{}, export: exported, yes: true, objs: []client.Object{storageCRD, userStorage}, wantErr: "BackupStorage db/s3-new"},
		{name: "not confirmed", started: true, ledger: &state.Ledger{}, export: exported, wantErr: "pass --yes"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := append([]client.Object{v1test.NewKubeSystem(), v1test.NewNamespace(defaultNamespace, nil), adopted.DeepCopy()}, tc.objs...)
			c := v1test.NewClient(t, nil, objs...)
			if tc.started {
				startMigration(t, c, tc.ledger, tc.export)
			}
			args := []string{"rollback", "--workdir", t.TempDir()}
			if tc.yes {
				args = append(args, "--yes")
			}
			_, _, err := executeIn(t, rollbackApp(c, tc.terminal), "", args...)
			require.Error(t, err)
			assert.Equal(t, ExitBlocked, ExitStatus(err), err.Error())
			assert.Contains(t, err.Error(), tc.wantErr)
			if !tc.started {
				return
			}
			p, err := state.NewStore(c, defaultNamespace).Load(context.Background())
			require.NoError(t, err)
			assert.Equal(t, state.StateSwitching, p.State, "refused before any change")
			assert.NotContains(t, p.Phases, state.PhaseRollback)
		})
	}
}

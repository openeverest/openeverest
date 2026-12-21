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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// TestSwitchPreconditions checks what switch refuses before it changes
// anything: a work directory without prepare's lockfile, plan or charts,
// or another cluster's, no ledger, or a v1 that changed since prepare.
func TestSwitchPreconditions(t *testing.T) {
	t.Parallel()

	chart := planfile.ChartLock{Release: "everest", Chart: "openeverest", Version: "2.0.0", File: "charts/openeverest-2.0.0.tgz", ArchiveSHA256: "00"}
	testCases := []struct {
		name  string
		setup func(t *testing.T, workdir string)
		// ledger is the ledger prepare recorded, none when nil.
		ledger  *state.Ledger
		wantErr string
	}{
		{name: "no lockfile", wantErr: "run plan and prepare first"},
		{
			name: "another cluster's lockfile",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{SchemaVersion: planfile.LockSchemaVersion, Cluster: report.Cluster{UID: "another"}}))
			},
			wantErr: "is of the cluster with kube-system UID another",
		},
		{
			name: "plan changed",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				_, err := planfile.WritePlan(workdir, &planfile.Plan{})
				require.NoError(t, err)
				require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{SchemaVersion: planfile.LockSchemaVersion, Cluster: testCluster(), PlanSHA256: "other"}))
			},
			wantErr: "changed since plan wrote the lockfile",
		},
		{
			name: "chart missing",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				sha, err := planfile.WritePlan(workdir, &planfile.Plan{})
				require.NoError(t, err)
				require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{SchemaVersion: planfile.LockSchemaVersion, Cluster: testCluster(), PlanSHA256: sha, Core: chart}))
			},
			wantErr: "run prepare again to pull it",
		},
		{
			name: "no ledger",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				prepared(t, workdir)
			},
			wantErr: "run prepare first",
		},
		{
			name: "v1 upgraded since prepare",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				prepared(t, workdir)
			},
			ledger:  &state.Ledger{V1Releases: []state.ReleaseRecord{{Name: "everest", Namespace: defaultNamespace, Revision: 2}}},
			wantErr: "the v1 installation changed since prepare",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
			_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
				p.Cluster = testCluster()
				p.Tool = toolVersion()
				p.Phase(state.PhasePrepare).State = state.StepDone
				return nil
			})
			require.NoError(t, err)
			workdir := filepath.Join(t.TempDir(), "workdir")
			require.NoError(t, os.MkdirAll(workdir, 0o700))
			if tc.setup != nil {
				tc.setup(t, workdir)
			}
			if tc.ledger != nil {
				store := state.NewStore(c, defaultNamespace)
				require.NoError(t, state.NewLedgerStore(state.NewBlobStore(c, defaultNamespace), store, workdir).Save(t.Context(), tc.ledger))
			}
			a := mutatingApp(c, false, func(ctx context.Context, env *Env) (any, error) {
				return runSwitch(ctx, env, &switchFlags{})
			})
			_, _, err = executeIn(t, a, "", "prepare", "--workdir", workdir, "--yes")
			require.ErrorIs(t, err, report.ErrPrecondition)
			assert.Contains(t, err.Error(), tc.wantErr)
			if tc.ledger != nil {
				require.ErrorIs(t, err, ledger.ErrChanged)
			}
			assert.Equal(t, ExitBlocked, ExitStatus(err))

			p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
			require.NoError(t, err)
			assert.Equal(t, state.StepPending, p.Phase(state.PhaseSwitch).State, "switch didn't start")
		})
	}
}

// prepared writes the plan, lockfile and core chart archive prepare
// leaves; the archive is only checked against its digest before the
// preconditions this test reaches.
func prepared(t *testing.T, workdir string) {
	t.Helper()
	sha, err := planfile.WritePlan(workdir, &planfile.Plan{})
	require.NoError(t, err)
	core := planfile.ChartLock{Release: "everest", Chart: "openeverest", Version: "2.0.0", File: "charts/openeverest-2.0.0.tgz"}
	require.NoError(t, state.WriteFile(core.Path(workdir), []byte("chart")))
	core.ArchiveSHA256, err = planfile.FileSHA256(core.Path(workdir))
	require.NoError(t, err)
	require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{SchemaVersion: planfile.LockSchemaVersion, Cluster: testCluster(), PlanSHA256: sha, Core: core}))
}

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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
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
		ledger *state.Ledger
		// progress, when set, is switch's progress of an earlier run.
		progress func(*state.PhaseProgress)
		// objects are in the cluster besides kube-system.
		objects []client.Object
		flags   switchFlags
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
		{
			// An interrupted switch checks v1 again too, until
			// remove-v1-release starts.
			name: "v1 upgraded since an interrupted switch",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				prepared(t, workdir)
			},
			ledger:   &state.Ledger{V1Releases: []state.ReleaseRecord{{Name: "everest", Namespace: defaultNamespace, Revision: 2}}},
			progress: switchedUpTo(ledger.StepFreezeV1),
			wantErr:  "switch started already: run rollback first",
		},
		{
			name: "a database created since an interrupted switch",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				prepared(t, workdir, "db")
			},
			progress: switchedUpTo(ledger.StepRemoveV1Release),
			objects:  []client.Object{v1test.NewDBNamespace("db"), databaseCluster("db", "db2")},
			wantErr:  "the databases changed since plan (planned: ; now: db/db2); switch started already: run rollback first",
		},
		{
			name: "a pod accepted by pattern",
			setup: func(t *testing.T, workdir string) {
				t.Helper()
				prepared(t, workdir)
			},
			flags:   switchFlags{acceptRestarts: []string{"db/db1-rs0-*"}},
			wantErr: "--accept-restarts=db/db1-rs0-*: give each pod as <namespace>/<pod>, by its exact name",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, append([]client.Object{v1test.NewKubeSystem()}, tc.objects...)...)
			_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
				p.Cluster = testCluster()
				p.Tool = toolVersion()
				p.Phase(state.PhasePrepare).State = state.StepDone
				if tc.progress != nil {
					tc.progress(p.Phase(state.PhaseSwitch))
				}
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
				return runSwitch(ctx, env, &tc.flags)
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
			if tc.progress == nil {
				assert.Equal(t, state.StepPending, p.Phase(state.PhaseSwitch).State, "switch didn't start")
			}
		})
	}
}

// switchedUpTo returns switch's progress of a run that failed at step,
// every step before it done.
func switchedUpTo(step string) func(*state.PhaseProgress) {
	return func(ph *state.PhaseProgress) {
		ph.State = state.StepFailed
		for _, id := range ledger.SwitchSteps() {
			if id == step {
				ph.Step(id).State = state.StepFailed
				return
			}
			ph.Step(id).State = state.StepDone
		}
	}
}

func databaseCluster(namespace, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: ledger.V1Group, Version: "v1alpha1", Kind: "DatabaseCluster"})
	u.SetNamespace(namespace)
	u.SetName(name)
	return u
}

// prepared writes the plan, lockfile and core chart archive prepare
// leaves, with the DB namespaces given; the archive is only checked
// against its digest before the preconditions this test reaches.
func prepared(t *testing.T, workdir string, dbNamespaces ...string) {
	t.Helper()
	preparedPlan(t, workdir, &planfile.Plan{}, dbNamespaces...)
}

// preparedPlan is prepared, with plan.
func preparedPlan(t *testing.T, workdir string, plan *planfile.Plan, dbNamespaces ...string) {
	t.Helper()
	sha, err := planfile.WritePlan(workdir, plan)
	require.NoError(t, err)
	core := planfile.ChartLock{Release: "everest", Chart: "openeverest", Version: "2.0.0", File: "charts/openeverest-2.0.0.tgz"}
	require.NoError(t, state.WriteFile(core.Path(workdir), []byte("chart")))
	core.ArchiveSHA256, err = planfile.FileSHA256(core.Path(workdir))
	require.NoError(t, err)
	require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{
		SchemaVersion: planfile.LockSchemaVersion, Cluster: testCluster(), PlanSHA256: sha, Core: core,
		V1: planfile.V1Lock{DBNamespaces: dbNamespaces},
	}))
}

func TestAcceptedRestarts(t *testing.T) {
	t.Parallel()
	pods, err := parseAcceptRestarts([]string{"db/db1-rs0-1", " db/db1-cfg-0 "})
	require.NoError(t, err)
	assert.Equal(t, []string{"db/db1-rs0-1", "db/db1-cfg-0"}, pods)
	for _, bad := range []string{"db1-rs0-1", "db/*", "db/db1-rs0-[01]", "*/db1-rs0-1", "db/"} {
		_, err := parseAcceptRestarts([]string{bad})
		require.ErrorIs(t, err, report.ErrPrecondition, bad)
	}

	p := &state.Progress{}
	at := metav1.Now()
	recordAcceptedRestarts(p, pods, at)
	recordAcceptedRestarts(p, []string{"db/db1-rs0-1", "db/db1-rs0-2"}, at)
	got := make([]string, 0, len(p.AcceptedRestarts))
	for _, a := range p.AcceptedRestarts {
		got = append(got, a.Pod)
		assert.NotEmpty(t, a.Host)
	}
	assert.Equal(t, []string{"db/db1-rs0-1", "db/db1-cfg-0", "db/db1-rs0-2"}, got, "once each, kept across runs")
}

func TestRetakeSnapshot(t *testing.T) {
	t.Parallel()
	snapshotState := func(up string) state.StepState {
		p := &state.Progress{}
		switchedUpTo(up)(p.Phase(state.PhaseSwitch))
		retakeSnapshot(p)
		return p.Phase(state.PhaseSwitch).Step(ledger.StepSnapshot).State
	}
	// Until freeze-v1 is done, v1 runs the databases: switch records them
	// again.
	assert.Equal(t, state.StepPending, snapshotState(ledger.StepFreezeV1))
	// From then on, the snapshot is what switch must keep.
	assert.Equal(t, state.StepDone, snapshotState(ledger.StepOwnerAudit))
	assert.Equal(t, state.StepDone, snapshotState(ledger.StepVerify))
}

// TestSwitchResumeRecheck resumes switch over a v1 installation prepare
// recorded, one of whose databases v1's status calls not ready. Before
// freeze-v1, switch assesses v1 again and refuses; from freeze-v1 on, no
// v1 operator updates the status, so the stale NotReady mustn't refuse a
// resume. Without --yes and a terminal, passing the checks ends at the
// confirmation.
func TestSwitchResumeRecheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		upTo    string
		wantErr string
		// unplanned leaves a database out of the plan.
		unplanned bool
		// owned gives a planned credentials Secret a v1 owner the plan
		// doesn't remove.
		owned bool
		// paused pauses the database, a blocker of its spec, not of the
		// status its operator reports.
		paused bool
	}{
		{name: "freeze-v1 failed, a database paused", upTo: ledger.StepFreezeV1, paused: true, wantErr: "assess finds blockers now: Paused"},
		{name: "a v1 owner the plan doesn't remove", upTo: ledger.StepFreezeV1, owned: true, wantErr: "the plan doesn't remove"},
		{name: "snapshot failed", upTo: ledger.StepSnapshot, wantErr: "assess finds blockers now: NotReady"},
		{name: "freeze-v1 failed, a database not planned", upTo: ledger.StepFreezeV1, unplanned: true, wantErr: "the databases changed since plan"},
		{name: "freeze-v1 failed", upTo: ledger.StepFreezeV1, wantErr: "not confirmed"},
		{name: "owner-audit failed", upTo: ledger.StepOwnerAudit, wantErr: "not confirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			objs := v1test.Installation(t)
			for _, o := range objs {
				if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "DatabaseCluster" && u.GetName() == "mig-pxc" {
					require.NoError(t, unstructured.SetNestedField(u.Object, "initializing", "status", "status"))
					if tc.paused {
						require.NoError(t, unstructured.SetNestedField(u.Object, true, "spec", "paused"))
					}
				}
			}
			if tc.owned {
				objs = append(objs, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
					Namespace: v1test.DBNamespace, Name: "s3-creds",
					OwnerReferences: []metav1.OwnerReference{{APIVersion: "everest.percona.com/v1alpha1", Kind: "DatabaseCluster", Name: "mig-pxc", UID: "dc"}},
				}})
			}
			c := v1test.NewClient(t, nil, objs...)
			workdir := filepath.Join(t.TempDir(), "workdir")
			require.NoError(t, os.MkdirAll(workdir, 0o700))

			inv, err := inventory.Discover(ctx, c, v1test.SystemNamespace, v1test.ReleaseName)
			require.NoError(t, err)
			rels, err := helmx.DiscoverV1Releases(ctx, c, v1test.SystemNamespace, v1test.ReleaseName, inv.DBNamespaces)
			require.NoError(t, err)
			s, err := ledger.Build(ctx, c, ledger.Input{SystemNamespace: v1test.SystemNamespace, Releases: rels, Inventory: inv})
			require.NoError(t, err)
			plan := &planfile.Plan{}
			for _, db := range inv.Databases {
				plan.Databases = append(plan.Databases, planfile.DatabasePlan{Namespace: db.Namespace, Name: db.Name})
			}
			if tc.unplanned {
				plan.Databases = plan.Databases[1:]
			}
			if tc.owned {
				plan.Secrets.Changes = []planfile.SecretChange{{Namespace: v1test.DBNamespace, Name: "s3-creds"}}
			}
			preparedPlan(t, workdir, plan, inv.DBNamespaces...)

			store := state.NewStore(c, defaultNamespace)
			_, err = store.Update(ctx, func(p *state.Progress) error {
				p.Cluster = testCluster()
				p.Tool = toolVersion()
				p.Phase(state.PhasePrepare).State = state.StepDone
				switchedUpTo(tc.upTo)(p.Phase(state.PhaseSwitch))
				return nil
			})
			require.NoError(t, err)
			require.NoError(t, state.NewLedgerStore(state.NewBlobStore(c, defaultNamespace), store, workdir).Save(ctx, s.Ledger))

			a := mutatingApp(c, false, func(ctx context.Context, env *Env) (any, error) {
				return runSwitch(ctx, env, &switchFlags{})
			})
			_, _, err = executeIn(t, a, "", "prepare", "--workdir", workdir)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

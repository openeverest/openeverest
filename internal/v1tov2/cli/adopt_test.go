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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/adopt"
	convinstance "github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

const adoptNS = "db-a"

//nolint:gochecknoglobals // a constant.
var psmdbGVK = schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"}

// adoptFixture is a migration switched to v2, with the databases names
// planned, whose handover the API server refuses: it admits the dry run
// of the handover patch, and fails the patch itself.
//
//nolint:ireturn // the fake client is only a client.WithWatch.
func adoptFixture(t *testing.T, names ...string) (client.Client, string) {
	t.Helper()
	return adoptFixtureFailing(t, errHandoverRefused, names...)
}

// adoptFixtureFailing is adoptFixture, whose handover patch fails with
// handoverErr.
//
//nolint:ireturn // the fake client is only a client.WithWatch.
func adoptFixtureFailing(t *testing.T, handoverErr error, names ...string) (client.Client, string) {
	t.Helper()
	objs := make([]client.Object, 0, 3+3*len(names))
	objs = append(objs, v1test.NewKubeSystem(), v1test.NewNamespace(defaultNamespace, nil), v1test.NewDBNamespace(adoptNS))
	plan := &planfile.Plan{}
	for _, name := range names {
		cr := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
		cr.SetGroupVersionKind(psmdbGVK)
		cr.SetNamespace(adoptNS)
		cr.SetName(name)
		cr.SetUID(types.UID("cr-" + name))
		labels := map[string]string{"app.kubernetes.io/instance": name}
		objs = append(objs, cr,
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
				Namespace: adoptNS, Name: "mongod-data-" + name + "-rs0-0", UID: types.UID("pvc-" + name), Labels: labels,
			}},
			&corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Namespace: adoptNS, Name: name + "-rs0-0", UID: types.UID("pod-" + name), Labels: labels,
				OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: name + "-rs0", UID: "sts"}},
			}},
		)

		in := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"providerRef": map[string]any{"name": "psmdb"}}}}
		in.SetGroupVersionKind(adopt.InstanceGVK())
		in.SetNamespace(adoptNS)
		in.SetName(name)
		in.SetAnnotations(map[string]string{convinstance.AnnotationAdoptedFromUID: "dc-" + name})
		plan.Instances = append(plan.Instances, in)
		plan.Databases = append(plan.Databases, planfile.DatabasePlan{
			Namespace: adoptNS, Name: name, Engine: "psmdb", Instance: planfile.InstancePath(adoptNS, name),
			Handover: []kube.ObjRef{kube.RefOf(cr)},
			Restarts: planfile.RestartImpact{Replicas: 1, Pods: 1, Reasons: []string{"pod labels change"}, SingleReplica: true},
		})
	}
	workdir := t.TempDir()
	planSHA, err := planfile.WritePlan(workdir, plan)
	require.NoError(t, err)
	require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{SchemaVersion: 1, Cluster: testCluster(), PlanSHA256: planSHA}))
	_, lockSHA, err := planfile.ReadLock(workdir)
	require.NoError(t, err)

	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
			po := &client.PatchOptions{}
			po.ApplyOptions(opts)
			if obj.GetObjectKind().GroupVersionKind() == psmdbGVK && len(po.DryRun) == 0 {
				return handoverErr
			}
			return c.Patch(ctx, obj, p, opts...)
		},
	})
	_, err = state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
		p.MigrationID = "7c1d"
		p.Cluster = testCluster()
		p.Tool = toolVersion()
		p.LockSHA256 = lockSHA
		p.State = state.StateSwitched
		p.Phase(state.PhasePrepare).State = state.StepDone
		p.Phase(state.PhaseSwitch).State = state.StepDone
		for _, name := range names {
			p.Databases = append(p.Databases, state.DatabaseProgress{Namespace: adoptNS, Name: name, Engine: "psmdb", State: state.DBv1})
		}
		return nil
	})
	require.NoError(t, err)
	return c, workdir
}

// errHandoverRefused is the error of the handover patch of adoptFixture.
var errHandoverRefused = errors.New("the handover patch is refused")

func adoptApp(c client.Client, terminal bool) *app {
	a := mutatingApp(c, terminal, nil)
	a.phases = []phase{adoptPhase(), finalizePhase()}
	return a
}

func instanceExists(t *testing.T, c client.Client, name string) bool {
	t.Helper()
	_, err := kube.Get(t.Context(), c, adopt.InstanceGVK(), adoptNS, name)
	return err == nil
}

func readAdoptReport(t *testing.T, workdir string) (AdoptResult, *report.Failure) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(workdir, "adopt.json")) //nolint:gosec // the test's own file.
	require.NoError(t, err)
	var r struct {
		Payload AdoptResult     `json:"payload"`
		Failure *report.Failure `json:"failure"`
	}
	require.NoError(t, json.Unmarshal(raw, &r))
	return r.Payload, r.Failure
}

func TestAdoptStopsAtTheFirstFailure(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name            string
		args            []string
		attempted       []string
		notAttempted    []string
		instanceCreated []string
	}{
		{
			name:            "stops at the first failure",
			args:            []string{"--all"},
			attempted:       []string{"db-a/a"},
			notAttempted:    []string{"db-a/b"},
			instanceCreated: []string{"a"},
		},
		{
			name:            "goes on with --continue-on-error",
			args:            []string{"--all", "--continue-on-error"},
			attempted:       []string{"db-a/a", "db-a/b"},
			instanceCreated: []string{"a", "b"},
		},
		{
			name:            "adopts the databases named",
			args:            []string{"db-a/b"},
			attempted:       []string{"db-a/b"},
			instanceCreated: []string{"b"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, workdir := adoptFixture(t, "a", "b")
			args := append([]string{"adopt", "--workdir", workdir, "--yes"}, tc.args...)
			stdout, _, err := executeIn(t, adoptApp(c, false), "", args...)
			require.Error(t, err)
			assert.Equal(t, ExitFailed, ExitStatus(err))
			assert.Contains(t, err.Error(), errHandoverRefused.Error())
			assert.Contains(t, stdout, "[adopt 1/1] Submit every Instance to admission, as a dry run")

			res, failure := readAdoptReport(t, workdir)
			attempted := make([]string, 0, len(res.Databases))
			for _, d := range res.Databases {
				attempted = append(attempted, d.Database)
				assert.NotEmpty(t, d.Error)
			}
			assert.Equal(t, tc.attempted, attempted)
			assert.Equal(t, tc.notAttempted, res.NotAttempted)
			require.NotNil(t, failure)
			assert.Equal(t, "handover", failure.Step)
			assert.True(t, failure.RerunSafe)
			for _, name := range []string{"a", "b"} {
				assert.Equal(t, slices.Contains(tc.instanceCreated, name), instanceExists(t, c, name), name)
			}
			p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
			require.NoError(t, err)
			assert.Equal(t, state.StateAdopting, p.State)
			for _, name := range tc.instanceCreated {
				assert.Equal(t, state.DBAdopting, p.Database(adoptNS, name).State, "past the point of no return")
			}
		})
	}
}

func TestAdoptContinuesOnlyPastFailuresSafeToRunAgain(t *testing.T) {
	t.Parallel()

	// A failure that leaves the database for a person to look at, as a
	// failed verification does.
	unsafe := fmt.Errorf("%w: Secret everest-secrets-a has another MONGODB_DATABASE_ADMIN_PASSWORD", report.ErrVerification)
	c, workdir := adoptFixtureFailing(t, unsafe, "a", "b")
	args := []string{"adopt", "--workdir", workdir, "--yes", "--all", "--continue-on-error"}
	_, _, err := executeIn(t, adoptApp(c, false), "", args...)
	require.Error(t, err)
	assert.Equal(t, ExitVerification, ExitStatus(err))

	res, failure := readAdoptReport(t, workdir)
	require.Len(t, res.Databases, 1)
	assert.Equal(t, "db-a/a", res.Databases[0].Database)
	assert.Equal(t, []string{"db-a/b"}, res.NotAttempted, "adopt stops even with --continue-on-error")
	require.NotNil(t, failure)
	assert.False(t, failure.RerunSafe)
	assert.False(t, instanceExists(t, c, "b"))
}

func TestAdoptRefuses(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		args     []string
		terminal bool
		stdin    string
		mutate   func(t *testing.T, c client.Client, workdir string)
		want     string
		exit     int
	}{
		{name: "no database named", want: "name the databases to adopt, as <namespace>/<name>, or pass --all", exit: ExitBlocked},
		{name: "names and --all", args: []string{"db-a/a", "--all"}, want: "not both", exit: ExitBlocked},
		{name: "a database not planned", args: []string{"db-a/nope"}, want: "not databases of the plan: db-a/nope", exit: ExitBlocked},
		{
			name: "not confirmed, without a terminal",
			args: []string{"--all"},
			want: "not confirmed: Adopting 2 databases restarts their pods, and rollback to v1 is no longer available once one is adopted. " +
				"There is no terminal to confirm it on",
			exit: ExitBlocked,
		},
		{
			name: "another name typed", args: []string{"--all"}, terminal: true, stdin: "nope\n",
			want: `not confirmed: typed "nope"`, exit: ExitBlocked,
		},
		{
			name: "the plan changed since prepare",
			args: []string{"--all", "--yes"},
			mutate: func(t *testing.T, _ client.Client, workdir string) {
				t.Helper()
				f := filepath.Join(workdir, planfile.PlanDir, "databases", adoptNS, "a.json")
				b, err := os.ReadFile(f) //nolint:gosec // the test's own file.
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(f, append(b, '\n'), 0o600)) //nolint:gosec // the test's own file.
			},
			want: "the plan directory changed since plan wrote it",
			exit: ExitBlocked,
		},
		{
			name: "a cluster another object controls",
			args: []string{"--all", "--yes"},
			mutate: func(t *testing.T, c client.Client, _ string) {
				t.Helper()
				cr, err := kube.Get(t.Context(), c, psmdbGVK, adoptNS, "b")
				require.NoError(t, err)
				cr.SetOwnerReferences([]metav1.OwnerReference{{
					APIVersion: "everest.percona.com/v1alpha1", Kind: "DatabaseCluster", Name: "b", UID: "dc", Controller: new(true),
				}})
				require.NoError(t, c.Update(t.Context(), cr))
			},
			want: "adopting would fail, so nothing was adopted:\n  db-a/b: PerconaServerMongoDB db-a/b is controlled by DatabaseCluster b (uid dc)",
			exit: ExitBlocked,
		},
		{
			name: "switch not done",
			args: []string{"--all", "--yes"},
			mutate: func(t *testing.T, c client.Client, _ string) {
				t.Helper()
				_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
					p.Phase(state.PhaseSwitch).State = state.StepFailed
					return nil
				})
				require.NoError(t, err)
			},
			want: "adopt needs switch done first",
			exit: ExitBlocked,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, workdir := adoptFixture(t, "a", "b")
			if tc.mutate != nil {
				tc.mutate(t, c, workdir)
			}
			args := append([]string{"adopt", "--workdir", workdir}, tc.args...)
			stdout, _, err := executeIn(t, adoptApp(c, tc.terminal), tc.stdin, args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Equal(t, tc.exit, ExitStatus(err))
			assert.False(t, instanceExists(t, c, "a"), "nothing adopted")
			if tc.name == "not confirmed, without a terminal" {
				assert.Contains(t, stdout, "DATABASE  ENGINE  REPLICAS  PODS THAT ROLL  WHY")
				assert.Contains(t, stdout, "db-a/a    psmdb   1         1               pod labels change; single replica: brief outage")
			}
		})
	}
}

func TestFinalizeRefusesUnadopted(t *testing.T) {
	t.Parallel()

	c, workdir := adoptFixture(t, "a")
	dc := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"engine": map[string]any{"type": "psmdb"}}}}
	dc.SetGroupVersionKind(schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseCluster"})
	dc.SetNamespace(adoptNS)
	dc.SetName("a")
	require.NoError(t, c.Create(t.Context(), dc))

	_, _, err := executeIn(t, adoptApp(c, false), "", "finalize", "--workdir", workdir, "--yes")
	require.ErrorIs(t, err, report.ErrPrecondition)
	assert.Contains(t, err.Error(), "finalize needs every database adopted; not adopted: db-a/a")

	_, _, err = executeIn(t, adoptApp(c, false), "", "finalize", "--workdir", workdir, "--yes", "--drop-unadopted", "--remove-olm-crds")
	require.ErrorIs(t, err, report.ErrPrecondition)
	assert.Contains(t, err.Error(), "--remove-olm-crds: v1 didn't install OLM")

	_, _, err = executeIn(t, adoptApp(c, false), "", "finalize", "--workdir", workdir, "--drop-unadopted")
	require.ErrorIs(t, err, ErrNotConfirmed)
	_, err = kube.Get(t.Context(), c, dc.GroupVersionKind(), adoptNS, "a")
	require.NoError(t, err, "nothing deleted")
}

func TestWriteImpactStatesThePITRGap(t *testing.T) {
	t.Parallel()

	dbs := []*adopt.Database{
		{Plan: planfile.DatabasePlan{Namespace: "ns", Name: "orders", Engine: "pxc", PITR: &planfile.PITRPlan{Storage: "s3", LastBackupSeconds: 155}}},
		{Plan: planfile.DatabasePlan{Namespace: "ns", Name: "users", Engine: "psmdb"}},
	}
	var out bytes.Buffer
	writeImpact(steps.NewPrinter(&out, false, nil), dbs)
	assert.Contains(t, out.String(), "ns/orders: point-in-time recovery reaches no point before the handover, "+
		"and none until v2's first full backup completes, after the adoption has rolled the database's pods")
	assert.Contains(t, out.String(), "about 2m35s as v1's last one did. Don't restore to a point in that gap")
	assert.NotContains(t, out.String(), "ns/users: point-in-time", "one line per database with PITR")
}

func TestPITRWarning(t *testing.T) {
	t.Parallel()

	for engine, want := range map[string][]string{
		"pxc":        {"never ends (provider-percona-xtradb-cluster#99)", "into a new database whose memory limit fits v1's buffer pool"},
		"psmdb":      {"never ends (provider-percona-server-mongodb#206)", "into a new database, with a user Secret"},
		"postgresql": {"v2 refuses a restore to a point in that gap", "a restore into this one hangs (provider-percona-postgresql#153)"},
	} {
		got := pitrWarning(planfile.DatabasePlan{Engine: engine, PITR: &planfile.PITRPlan{Storage: "s3"}})
		assert.Contains(t, got, "reaches no point before the handover, and none until v2's first full backup completes", engine)
		assert.Contains(t, got, "v1's backups and logs stay in s3, which the tool never prunes", engine)
		for _, w := range want {
			assert.Contains(t, got, w, engine)
		}
	}
}

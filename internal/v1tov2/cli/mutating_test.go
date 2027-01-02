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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// testNow is the time of the tests of the phases that change the cluster.
var testNow = time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // a constant time.

// mutatingApp returns the tool with a single phase, prepare, that changes
// the cluster c and runs run, and whether stdin is a terminal.
func mutatingApp(c client.Client, terminal bool, run runFunc) *app {
	a := newApp()
	a.phases = []phase{{name: "prepare", mutating: true, run: run}}
	a.newClient = func(kube.Options) (client.Client, error) { return c, nil }
	a.restConfig = func(kube.Options) (*rest.Config, error) { return &rest.Config{Host: "https://0.0.0.0:6443"}, nil }
	a.clientFor = func(*rest.Config) (client.Client, error) { return c, nil }
	a.endpoint = testEndpoint
	a.now = func() time.Time { return testNow }
	a.terminal = func(any) bool { return terminal }
	a.faults = func() (steps.Faults, error) { return nil, nil }
	a.exit = func(code int) { panic(fmt.Sprintf("exit %d", code)) }
	return a
}

// executeIn runs a with args and stdin, and returns stdout and stderr.
func executeIn(t *testing.T, a *app, stdin string, args ...string) (string, string, error) {
	t.Helper()
	root := a.rootCommand()
	var stdout, stderr bytes.Buffer
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return stdout.String(), stderr.String(), err
}

// otherHolder holds the lock in the tests where another run does.
const otherHolder = "host-b/4121/abcd"

func liveLease() *coordinationv1.Lease {
	since := metav1.NewMicroTime(testNow.Add(-time.Minute))
	renewed := metav1.NewMicroTime(testNow.Add(-10 * time.Second))
	return &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: defaultNamespace, Name: state.LeaseName},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity:       new(otherHolder),
			LeaseDurationSeconds: new(int32(60)),
			AcquireTime:          &since,
			RenewTime:            &renewed,
		},
	}
}

func TestMutatingPhaseHoldsTheLock(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
	workdir := filepath.Join(t.TempDir(), "workdir")
	var holder string
	a := mutatingApp(c, false, func(ctx context.Context, env *Env) (any, error) {
		info, err := state.ReadLease(ctx, env.Client, defaultNamespace, testNow)
		require.NoError(t, err)
		holder = info.Holder
		assert.Equal(t, env.Lease.Holder(), info.Holder)
		assert.True(t, info.Live)
		require.NotNil(t, env.Transport)
		require.NotNil(t, env.REST)
		env.Printer.Printf("preparing")
		return struct{}{}, nil
	})
	stdout, stderr, err := executeIn(t, a, "", "prepare", "--workdir", workdir)
	require.NoError(t, err)
	assert.NotEmpty(t, holder)
	assert.Contains(t, stdout, "preparing")
	assert.Contains(t, stderr, "Wrote the prepare report")

	info, err := state.ReadLease(t.Context(), c, defaultNamespace, testNow)
	require.NoError(t, err)
	assert.Empty(t, info.Holder, "the lock is given up")

	logs, err := os.ReadDir(filepath.Join(workdir, steps.LogsDir))
	require.NoError(t, err)
	require.Len(t, logs, 1)
	log, err := os.ReadFile(filepath.Join(workdir, steps.LogsDir, logs[0].Name())) //nolint:gosec // the test's own file.
	require.NoError(t, err)
	assert.Contains(t, string(log), "preparing", "the progress goes to the debug log too")
}

func TestMutatingPhaseLocked(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem(), liveLease())
	ran := false
	a := mutatingApp(c, false, func(context.Context, *Env) (any, error) {
		ran = true
		return struct{}{}, nil
	})
	_, _, err := executeIn(t, a, "", "prepare", "--workdir", t.TempDir())
	require.ErrorIs(t, err, state.ErrLocked)
	assert.Equal(t, ExitBlocked, ExitStatus(err))
	assert.Contains(t, err.Error(), "host-b/4121/abcd")
	assert.Contains(t, err.Error(), "--break-lock")
	assert.False(t, ran)
}

func TestMutatingPhaseBreaksTheLock(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem(), liveLease())
	store := state.NewStore(c, defaultNamespace)
	_, err := store.Update(t.Context(), func(p *state.Progress) error {
		p.MigrationID = "7c1d"
		return nil
	})
	require.NoError(t, err)

	a := mutatingApp(c, false, func(context.Context, *Env) (any, error) { return struct{}{}, nil })
	stdout, _, err := executeIn(t, a, "", "prepare", "--workdir", t.TempDir(), "--break-lock")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Took the migration lock over from host-b/4121/abcd (--break-lock).")

	p, err := store.Load(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, p.History)
	last := p.History[len(p.History)-1]
	assert.Equal(t, "prepare", last.Phase)
	assert.Equal(t, "lock taken over from host-b/4121/abcd", last.Result)
}

func TestConfirm(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		terminal bool
		stdin    string
		args     []string
		wantErr  string
	}{
		{name: "--yes", args: []string{"--yes"}},
		{name: "-y, on a terminal", terminal: true, args: []string{"-y"}},
		{name: "the context typed", terminal: true, stdin: "k3d-everest\n"},
		{name: "the context typed, without a newline", terminal: true, stdin: "  k3d-everest"},
		{name: "another name typed", terminal: true, stdin: "k3d-other\n", wantErr: `not confirmed: typed "k3d-other", not "k3d-everest"`},
		{name: "nothing typed", terminal: true, wantErr: "not confirmed: no answer"},
		{name: "no terminal", wantErr: "not confirmed: removes v1. There is no terminal to confirm it on: pass --yes to confirm it"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
			changed := false
			a := mutatingApp(c, tc.terminal, func(_ context.Context, env *Env) (any, error) {
				if err := env.Confirm("removes v1"); err != nil {
					return nil, err
				}
				changed = true
				return struct{}{}, nil
			})
			args := append([]string{"prepare", "--workdir", t.TempDir()}, tc.args...)
			_, stderr, err := executeIn(t, a, tc.stdin, args...)
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.True(t, changed)
				return
			}
			require.ErrorIs(t, err, ErrNotConfirmed)
			require.EqualError(t, err, tc.wantErr)
			assert.Equal(t, ExitBlocked, ExitStatus(err))
			assert.False(t, changed)
			if tc.terminal {
				assert.Contains(t, stderr, `Type "k3d-everest" to continue: `)
			}
		})
	}
}

func TestBegin(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		phase    string
		progress func(p *state.Progress)
		// lock, if set, edits the cluster of the lockfile.
		lock    func(c *report.Cluster)
		wantErr string
	}{
		{name: "prepare, first", phase: state.PhasePrepare},
		{name: "switch before prepare", phase: state.PhaseSwitch, wantErr: "switch needs prepare done first"},
		{
			name:  "switch after prepare",
			phase: state.PhaseSwitch,
			progress: func(p *state.Progress) {
				p.Phase(state.PhasePrepare).State = state.StepDone
			},
		},
		{
			name:  "another cluster",
			phase: state.PhaseSwitch,
			progress: func(p *state.Progress) {
				p.Cluster.UID = "another"
			},
			wantErr: "the cluster was replaced or restored",
		},
		{name: "the plan of this cluster", phase: state.PhasePrepare, lock: func(*report.Cluster) {}},
		{
			name:    "the plan of another cluster",
			phase:   state.PhasePrepare,
			lock:    func(c *report.Cluster) { c.UID = "another" },
			wantErr: "the plan of the work directory is of the cluster with kube-system UID another",
		},
		{
			name:    "the plan of another installation",
			phase:   state.PhasePrepare,
			lock:    func(c *report.Cluster) { c.Namespace = "other-system" },
			wantErr: "the plan of the work directory is of the installation in namespace other-system",
		},
		{
			name:  "a rollback under way",
			phase: state.PhaseSwitch,
			progress: func(p *state.Progress) {
				p.Phase(state.PhasePrepare).State = state.StepDone
				p.State = state.StateRollingBack
			},
			wantErr: "a rollback to v1 is under way",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
			if tc.progress != nil {
				_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
					p.Cluster = testCluster()
					p.Tool = toolVersion()
					tc.progress(p)
					return nil
				})
				require.NoError(t, err)
			}
			a := mutatingApp(c, false, func(ctx context.Context, env *Env) (any, error) {
				_, err := env.Begin(ctx, tc.phase, false)
				return nil, err
			})
			workdir := t.TempDir()
			if tc.lock != nil {
				cluster := testCluster()
				tc.lock(&cluster)
				require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{Cluster: cluster}))
			}
			_, _, err := executeIn(t, a, "", "prepare", "--workdir", workdir)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, report.ErrPrecondition)
			assert.Contains(t, err.Error(), tc.wantErr)
			assert.Equal(t, ExitBlocked, ExitStatus(err))
		})
	}
}

func TestRecordIgnored(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
	a := mutatingApp(c, false, func(ctx context.Context, env *Env) (any, error) {
		return nil, env.RecordIgnored(ctx, "prepare", env.IgnoreBlockers)
	})
	code := string(assess.PMM2Monitoring)
	_, _, err := executeIn(t, a, "", "prepare", "--workdir", t.TempDir(), "--ignore-blocker", code, "--ignore-blocker", code)
	require.NoError(t, err)
	p, err := state.NewStore(c, defaultNamespace).Load(t.Context())
	require.NoError(t, err)
	require.Len(t, p.IgnoredBlockers, 1, "a code given twice is recorded once")
	assert.Equal(t, string(assess.PMM2Monitoring), p.IgnoredBlockers[0].Code)
	assert.Equal(t, "prepare", p.IgnoredBlockers[0].Phase)
}

func TestIgnoreBlockerNotIgnorable(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"NotReady", "SplitHorizonDNS", "OperatorNotReady", "PerconaClusterMissing", "NoSuchCode"} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")
			a := newApp()
			a.newClient = func(kube.Options) (client.Client, error) {
				return nil, errors.New("must refuse before connecting to the cluster")
			}
			_, _, err := executeIn(t, a, "", "assess", "--workdir", workdir, "--ignore-blocker", code)
			require.ErrorIs(t, err, assess.ErrNotIgnorable)
			require.ErrorIs(t, err, report.ErrPrecondition)
			assert.Equal(t, ExitBlocked, ExitStatus(err))
			assert.Contains(t, err.Error(), "--ignore-blocker="+code)
			assert.NoDirExists(t, workdir)
		})
	}
}

func TestHeader(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.Installation(t)...)
	a := mutatingApp(c, false, func(ctx context.Context, env *Env) (any, error) {
		return nil, env.Header(ctx, nil, "")
	})
	stdout, _, err := executeIn(t, a, "", "prepare", "--workdir", t.TempDir())
	require.NoError(t, err)
	assert.Contains(t, stdout, "Cluster   k3d-everest (https://0.0.0.0:6443), kube-system 6f0b…\n")
	assert.Contains(t, stdout, "v1        "+v1test.Version+": release everest, 3 databases\n")
	assert.Regexp(t, `Lock      held by this run, \S+/\d+/[0-9a-f]+\n`, stdout)
}

func TestJSONProgressToStderr(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
	a := mutatingApp(c, false, func(_ context.Context, env *Env) (any, error) {
		env.Printer.Printf("progress")
		fmt.Fprintln(env.Out, `{"payload":true}`)
		return struct{}{}, nil
	})
	stdout, stderr, err := executeIn(t, a, "", "prepare", "--workdir", t.TempDir(), "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"payload":true}`, stdout)
	assert.Contains(t, stderr, "progress")
}

func TestExitStatuses(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		err  error
		want int
	}{
		{err: nil, want: 0},
		{err: errors.New("boom"), want: ExitFailed},
		{err: fmt.Errorf("x: %w", report.ErrBlocked), want: ExitBlocked},
		{err: fmt.Errorf("x: %w", report.ErrPrecondition), want: ExitBlocked},
		{err: fmt.Errorf("x: %w", ErrNotConfirmed), want: ExitBlocked},
		{err: &state.LockedError{Holder: "h"}, want: ExitBlocked},
		{err: &steps.Failure{Phase: "adopt", Err: fmt.Errorf("x: %w", report.ErrVerification)}, want: ExitVerification},
		{err: &steps.Failure{Phase: "switch", Err: errors.New("boom"), RerunSafe: true}, want: ExitFailed},
		{err: &notImplementedError{phase: "plan", issue: 1}, want: ExitFailed},
		{err: fmt.Errorf("x: %w", state.ErrLockLost), want: ExitFailed},
		{
			err:  &steps.Failure{Phase: "switch", Err: fmt.Errorf("lost: %w (%w)", context.Canceled, state.ErrLockLost), NothingChanged: true},
			want: ExitFailed,
		},
		{err: &steps.Failure{Phase: "switch", Err: fmt.Errorf("x: %w", report.ErrPrecondition)}, want: ExitFailed},
		{err: &steps.Failure{Phase: "switch", Err: fmt.Errorf("x: %w", report.ErrPrecondition), NothingChanged: true}, want: ExitBlocked},
	}
	for _, tc := range testCases {
		assert.Equal(t, tc.want, ExitStatus(tc.err), "%v", tc.err)
	}
}

func TestPrintError(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	PrintError(&b, &steps.Failure{
		Phase: "switch", Step: "remove-olm", What: "delete Subscription", RerunSafe: true,
		Next: "openeverest-v1-to-v2 switch", Err: errors.New("boom"),
	})
	const want = "Failed          switch/remove-olm: delete Subscription\n" +
		"Safe to re-run  yes\n" +
		"Next            openeverest-v1-to-v2 switch\n"
	assert.Equal(t, want, b.String())

	b.Reset()
	PrintError(&b, fmt.Errorf("%w (1 blocker, 0 warnings)", report.ErrBlocked))
	assert.NotContains(t, b.String(), "Error:")

	b.Reset()
	PrintError(&b, errors.New("boom"))
	assert.Equal(t, "Error: boom\n", b.String())
}

// Once switch replaced the v1 release, the release is the one the
// migration recorded.
func TestReleaseAfterSwitch(t *testing.T) {
	t.Parallel()

	for _, from := range []string{"progress", "lockfile"} {
		t.Run(from, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
			workdir := t.TempDir()
			cluster := testCluster()
			cluster.Release = "my-everest"
			if from == "progress" {
				_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
					p.Cluster, p.Tool = cluster, toolVersion()
					return nil
				})
				require.NoError(t, err)
			} else {
				require.NoError(t, planfile.WriteLock(workdir, &planfile.Lock{Cluster: cluster}))
			}
			var got string
			a := mutatingApp(c, false, func(ctx context.Context, env *Env) (any, error) {
				got = env.Cluster.Release
				_, err := env.Begin(ctx, state.PhasePrepare, false)
				return nil, err
			})
			_, _, err := executeIn(t, a, "", "prepare", "--workdir", workdir)
			require.NoError(t, err)
			assert.Equal(t, "my-everest", got)
		})
	}
}

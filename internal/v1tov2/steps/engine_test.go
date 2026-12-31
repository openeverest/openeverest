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

package steps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// errExit is what the test engine's Exit panics with.
type errExit int

func testEngine(t *testing.T, faults string) (*Engine, *bytes.Buffer) {
	t.Helper()
	fs, err := ParseFaults(faults)
	require.NoError(t, err)
	var out bytes.Buffer
	c := fake.NewClientBuilder().Build()
	clock := time.Date(2026, 12, 20, 14, 2, 0, 0, time.UTC)
	return &Engine{
		Context: &Context{
			Client:   c,
			Progress: state.NewStore(c, "everest-system"),
			Workdir:  "/work",
			Out:      NewPrinter(&out, false, nil),
		},
		Faults: fs,
		Host:   "host-a/1",
		Now: func() time.Time {
			clock = clock.Add(time.Second)
			return clock
		},
		Exit:   func(code int) { panic(errExit(code)) },
		Stderr: &out,
	}, &out
}

// recorder returns steps that record their runs in runs, and fail when
// their ID is in fail.
func recorder(runs *[]string, fail map[string]error, ids ...string) []Step {
	steps := make([]Step, 0, len(ids))
	for _, id := range ids {
		steps = append(steps, Step{
			ID:     id,
			Title:  "Do " + id,
			Impact: "Databases keep running.",
			Run: func(context.Context, *Context) error {
				*runs = append(*runs, id)
				return fail[id]
			},
		})
	}
	return steps
}

func load(t *testing.T, e *Engine) *state.Progress {
	t.Helper()
	p, err := e.Context.Progress.Load(t.Context())
	require.NoError(t, err)
	return p
}

func TestEngineRunsAndSkipsDone(t *testing.T) {
	t.Parallel()
	e, out := testEngine(t, "")

	var runs []string
	steps := recorder(&runs, nil, "one", "two", "three")
	require.NoError(t, e.Run(t.Context(), "switch", steps))
	assert.Equal(t, []string{"one", "two", "three"}, runs)
	assert.Contains(t, out.String(), "[switch 1/3] Do one\n  done in 1s\n[switch 2/3] Do two")

	p := load(t, e)
	ph := p.Phases["switch"]
	require.NotNil(t, ph)
	assert.Equal(t, state.StepDone, ph.State)
	assert.Equal(t, 1, ph.Attempts)
	require.Len(t, ph.Steps, 3)
	for _, s := range ph.Steps {
		assert.Equal(t, state.StepDone, s.State)
		assert.Equal(t, 1, s.Attempts)
		assert.Equal(t, "host-a/1", s.Host)
	}

	out.Reset()
	runs = nil
	steps[1].AlwaysRun = true
	require.NoError(t, e.Run(t.Context(), "switch", steps))
	assert.Equal(t, []string{"two"}, runs, "done steps are skipped, but AlwaysRun ones")
	assert.Contains(t, out.String(), "[switch 1/3] Do one: done earlier (")
	assert.Equal(t, 2, load(t, e).Phases["switch"].Attempts)
}

func TestEngineFailureAndResume(t *testing.T) {
	t.Parallel()
	e, out := testEngine(t, "")

	var runs []string
	fail := map[string]error{"three": errors.New("connection refused")}
	steps := recorder(&runs, fail, "one", "two", "three", "four")
	err := e.Run(t.Context(), "switch", steps)
	var f *Failure
	require.ErrorAs(t, err, &f)
	want := &Failure{
		Phase:     "switch",
		Step:      "three",
		What:      "connection refused",
		Databases: "Databases keep running.",
		RerunSafe: true,
		Next:      "openeverest-v1-to-v2 switch",
		Err:       fail["three"],
	}
	assert.Equal(t, want, f)
	assert.Equal(t, "switch/three: connection refused", err.Error())
	assert.Equal(t, f.ReportFailure(), report.FailureOf(fmt.Errorf("wrapped: %w", err)))

	p := load(t, e)
	ph := p.Phases["switch"]
	assert.Equal(t, state.StepFailed, ph.State)
	assert.Equal(t, f.ReportFailure(), ph.Failure)
	assert.Equal(t, state.StepFailed, ph.Step("three").State)
	assert.Equal(t, "connection refused", ph.Step("three").Error)
	assert.Equal(t, state.StepPending, ph.Step("four").State)
	assert.Equal(t, "failed", p.History[len(p.History)-1].Result)

	out.Reset()
	runs = nil
	delete(fail, "three")
	require.NoError(t, e.Run(t.Context(), "switch", steps))
	assert.Equal(t, []string{"three", "four"}, runs)
	assert.Regexp(t, `^Resuming switch at step 3/4 \(three\); steps 1-2 done at \d\d:\d\d-\d\d:\d\d UTC by host-a/1\n`, out.String())
	ph = load(t, e).Phases["switch"]
	assert.Equal(t, state.StepDone, ph.State)
	assert.Nil(t, ph.Failure)
	assert.Equal(t, 2, ph.Step("three").Attempts)
}

func TestEngineVerification(t *testing.T) {
	t.Parallel()
	e, _ := testEngine(t, "")

	steps := []Step{{
		ID:    "verify",
		Title: "Verify",
		Run:   func(context.Context, *Context) error { return nil },
		Verify: func(context.Context, *Context) error {
			return fmt.Errorf("%w: pod db-a/x-0 restarted", report.ErrVerification)
		},
	}}
	err := e.Run(t.Context(), "switch", steps)
	require.ErrorIs(t, err, report.ErrVerification)
	f := report.FailureOf(err)
	require.NotNil(t, f)
	assert.False(t, f.RerunSafe)
	assert.Contains(t, f.Next, "collect /work")
}

func TestEngineStepFailure(t *testing.T) {
	t.Parallel()
	e, _ := testEngine(t, "")

	own := &Failure{What: "pod restarted", Databases: "db-a/orders restarted once", Next: "openeverest-v1-to-v2 rollback"}
	steps := []Step{{ID: "x", Title: "X", Impact: "generic", Run: func(context.Context, *Context) error { return own }}}
	err := e.Run(t.Context(), "adopt/db-a/orders", steps)
	f := report.FailureOf(err)
	require.NotNil(t, f)
	assert.Equal(t, "adopt/db-a/orders", f.Phase)
	assert.Equal(t, "x", f.Step)
	assert.Equal(t, "db-a/orders restarted once", f.Databases, "the step's own Failure wins")
	assert.Equal(t, "openeverest-v1-to-v2 rollback", f.Next)
}

func TestEngineTimeout(t *testing.T) {
	t.Parallel()
	e, _ := testEngine(t, "")

	steps := []Step{{
		ID: "slow", Title: "Slow", Timeout: 50 * time.Millisecond,
		Run: func(ctx context.Context, _ *Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}}
	err := e.Run(t.Context(), "switch", steps)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "step timed out after 50ms")
}

func TestEngineFailBefore(t *testing.T) {
	t.Parallel()
	e, _ := testEngine(t, "fail-before:switch/two")

	var runs []string
	err := e.Run(t.Context(), "switch", recorder(&runs, nil, "one", "two", "three"))
	require.ErrorIs(t, err, ErrInjected)
	assert.Equal(t, []string{"one"}, runs)
	ph := load(t, e).Phases["switch"]
	assert.Equal(t, state.StepFailed, ph.Step("two").State)
	assert.Equal(t, 0, ph.Step("two").Attempts, "the step never ran")
}

func TestEngineCrashAfterInProcess(t *testing.T) {
	t.Parallel()
	e, out := testEngine(t, "crash-after:switch/two")

	var runs []string
	steps := recorder(&runs, nil, "one", "two", "three")
	require.PanicsWithValue(t, errExit(ExitCrash), func() {
		_ = e.Run(t.Context(), "switch", steps)
	})
	assert.Contains(t, out.String(), "fault injection: crash after switch/two")
	ph := load(t, e).Phases["switch"]
	assert.Equal(t, state.StepRunning, ph.State)
	assert.Equal(t, state.StepDone, ph.Step("two").State, "the crash comes after the step is recorded done")

	e.Faults = nil
	runs = nil
	out.Reset()
	require.NoError(t, e.Run(t.Context(), "switch", steps))
	assert.Equal(t, []string{"three"}, runs)
	assert.True(t, strings.HasPrefix(out.String(), "Resuming switch at step 3/3 (three)"), out.String())
}

func TestNextCommand(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "openeverest-v1-to-v2 switch", NextCommand("switch"))
	assert.Equal(t, "openeverest-v1-to-v2 adopt db-a/orders", NextCommand("adopt/db-a/orders"))
}

func TestPrintFailure(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	f := &report.Failure{
		Phase: "switch", Step: "remove-olm", What: "delete Subscription db-a/pxc: connection refused",
		Databases: "The databases keep running without an operator until switch completes.",
		RerunSafe: true, Next: "openeverest-v1-to-v2 switch",
	}
	PrintFailure(&b, f)
	const want = `Failed          switch/remove-olm: delete Subscription db-a/pxc: connection refused
Databases       The databases keep running without an operator until switch completes.
Safe to re-run  yes
Next            openeverest-v1-to-v2 switch
`
	assert.Equal(t, want, b.String())
}

func TestEngineStepFailureDefaults(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		own      *Failure
		wantWhat string
		wantSafe bool
		wantNext string
	}{
		{
			name: "safe by default", own: &Failure{Err: errors.New("connection refused")},
			wantWhat: "connection refused", wantSafe: true, wantNext: "openeverest-v1-to-v2 switch",
		},
		{
			name: "what without error", own: &Failure{What: "the operator is gone"},
			wantWhat: "the operator is gone", wantSafe: true, wantNext: "openeverest-v1-to-v2 switch",
		},
		{
			name: "unsafe", own: &Failure{What: "half removed", Unsafe: true},
			wantWhat: "half removed", wantNext: "keep the cluster as it is, collect /work",
		},
		{
			name: "verification", own: &Failure{What: "restarted", Err: report.ErrVerification},
			wantWhat: "restarted", wantNext: "keep the cluster as it is, collect /work",
		},
		{name: "empty", own: &Failure{}, wantWhat: "the step failed without saying why", wantSafe: true, wantNext: "openeverest-v1-to-v2 switch"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _ := testEngine(t, "")
			steps := []Step{{ID: "x", Title: "X", Run: func(context.Context, *Context) error { return tc.own }}}
			f, ok := errors.AsType[*Failure](e.Run(t.Context(), "switch", steps))
			require.True(t, ok)
			assert.Equal(t, tc.wantWhat, f.What)
			assert.Equal(t, tc.wantSafe, f.RerunSafe)
			assert.Contains(t, f.Next, tc.wantNext)
			require.Error(t, f.Err)
		})
	}
}

func TestEngineRecordsFailureAfterCancel(t *testing.T) {
	t.Parallel()
	e, _ := testEngine(t, "")

	ctx, cancel := context.WithCancel(t.Context())
	steps := []Step{{ID: "x", Title: "X", Run: func(ctx context.Context, _ *Context) error {
		cancel() // as on interrupt, or when the lock is lost
		<-ctx.Done()
		return ctx.Err()
	}}}
	require.Error(t, e.Run(ctx, "switch", steps))
	ph := load(t, e).Phases["switch"]
	assert.Equal(t, state.StepFailed, ph.State, "the failure is recorded with a context of its own")
	assert.Equal(t, state.StepFailed, ph.Step("x").State)
}

func TestEngineReadErrorsFail(t *testing.T) {
	t.Parallel()
	e, _ := testEngine(t, "")
	var broken atomic.Bool
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if broken.Load() {
				return errors.New("etcdserver: leader changed")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
	e.Context.Client, e.Context.Progress = c, state.NewStore(c, "everest-system")

	var runs []string
	steps := []Step{
		{ID: "one", Title: "One", Run: func(context.Context, *Context) error {
			runs = append(runs, "one")
			broken.Store(true)
			return nil
		}},
		{ID: "two", Title: "Two", Run: func(context.Context, *Context) error {
			runs = append(runs, "two")
			return nil
		}},
	}
	err := e.Run(t.Context(), "switch", steps)
	require.ErrorContains(t, err, "leader changed")
	assert.Equal(t, []string{"one"}, runs, "a step whose record can't be read doesn't run")
}

func TestEngineNothingChanged(t *testing.T) {
	t.Parallel()
	e, _ := testEngine(t, "")
	e.Transport = NewTransport(nil, nil, func(int) {}, &bytes.Buffer{})

	steps := []Step{{ID: "check", Title: "Check", Run: func(context.Context, *Context) error {
		return fmt.Errorf("%w: the operator is upgrading", report.ErrPrecondition)
	}}}
	f, ok := errors.AsType[*Failure](e.Run(t.Context(), "switch", steps))
	require.True(t, ok)
	assert.True(t, f.NothingChanged, "the step wrote nothing through the transport")
}

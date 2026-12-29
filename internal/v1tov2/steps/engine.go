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

// Package steps runs the phases of openeverest-v1-to-v2 that change the
// cluster as numbered steps with stable IDs, recorded in the progress
// record, so that a phase interrupted anywhere resumes where it stopped.
//
// It also holds what every such phase shares: the transport that logs the
// requests and injects faults, the output for people, the debug log, the
// error contract (Failure) and bounded waits.
package steps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// DefaultTimeout is the timeout of a step that sets none.
const DefaultTimeout = 10 * time.Minute

// Step is one step of a phase.
type Step struct {
	// ID is stable and kebab-case, unique in its scope, e.g. remove-olm.
	// The progress record and the fault injection name steps by it.
	ID string
	// Title is what the step does, e.g. "Remove the v1 OLM operators".
	Title string
	// Timeout bounds the step, waits included; DefaultTimeout when 0.
	Timeout time.Duration
	// AlwaysRun has the step run on every invocation, even when recorded
	// done: for read-only checks such as adopt's admission dry run.
	AlwaysRun bool
	// Impact is the situation of the databases if the step fails, e.g.
	// "Databases keep running without an operator until switch
	// completes."
	Impact string
	// Run does the step. It must converge: compute the desired end state
	// from the cluster and write only the difference, so that running a
	// done step again changes nothing and running an interrupted one
	// completes it.
	Run func(ctx context.Context, sc *Context) error
	// Verify checks the step's postcondition, after Run; nil for none.
	Verify func(ctx context.Context, sc *Context) error
}

// Context is what a step works with.
type Context struct {
	// Client is a client of the cluster, over the Transport.
	Client client.Client
	// REST is the configuration of Client, for the Helm SDK.
	REST *rest.Config
	// Ledger is the ledger, for the write-ahead records.
	Ledger   *state.LedgerStore
	Progress *state.Store
	// Plan and Lock are the plan and the lockfile of the work directory,
	// nil when the phase doesn't read them.
	Plan    *planfile.Plan
	Lock    *planfile.Lock
	Workdir string
	Out     *Printer
	// Scope is the scope of the steps running: switch, or
	// adopt/db-a/orders.
	Scope string
}

// Engine runs steps and records their progress.
type Engine struct {
	// Context is what the steps get; Run sets its Scope.
	Context *Context
	// Faults are the faults to inject.
	Faults Faults
	// Transport is the transport of Context.Client, nil if it has none.
	Transport *Transport
	// Host names this run in the progress record.
	Host string
	// Now and Exit are time.Now and os.Exit but in tests.
	Now  func() time.Time
	Exit func(int)
	// Stderr is where a crash is announced, os.Stderr but in tests.
	Stderr io.Writer
}

// Run runs steps in scope, in order, skipping those recorded done but for
// AlwaysRun ones, and recording each step's progress. It returns a
// *Failure when a step fails.
func (e *Engine) Run(ctx context.Context, scope string, steps []Step) error {
	sc := *e.Context
	sc.Scope = scope
	if err := e.start(ctx, &sc, steps); err != nil {
		return err
	}
	for k, s := range steps {
		id := scope + "/" + s.ID
		done, ok, err := e.doneAt(ctx, &sc, s.ID)
		if err != nil {
			return err
		}
		if ok && !s.AlwaysRun {
			sc.Out.Printf("[%s %d/%d] %s: done earlier (%s)", scope, k+1, len(steps), s.Title, done.UTC().Format("15:04:05 UTC"))
			continue
		}
		if err := e.runStep(ctx, &sc, s, id, k+1, len(steps)); err != nil {
			return err
		}
		if e.Faults.CrashAfter(id) {
			e.crash(sc.Out, "fault injection: crash after "+id)
		}
	}
	end := e.now()
	return e.update(ctx, &sc, func(p *state.Progress) {
		ph := p.Phase(scope)
		ph.State, ph.EndedAt, ph.Failure = state.StepDone, state.Now(end), nil
		p.Record(state.Event{At: *state.Now(end), Host: e.Host, Phase: scope, Result: "done"})
	})
}

// start records that the scope of sc starts, after saying where it
// resumes, if it does.
func (e *Engine) start(ctx context.Context, sc *Context, steps []Step) error {
	p, err := sc.Progress.Load(ctx)
	if err != nil && !errors.Is(err, state.ErrNoProgress) {
		return e.failure(sc, "", "", err)
	}
	if p != nil {
		if ph, ok := p.Phases[sc.Scope]; ok && (ph.State == state.StepRunning || ph.State == state.StepFailed) {
			if msg := resumeMessage(sc.Scope, ph, steps); msg != "" {
				sc.Out.Printf("%s", msg)
			}
		}
	}
	start := e.now()
	return e.update(ctx, sc, func(p *state.Progress) {
		ph := p.Phase(sc.Scope)
		if ph.State == state.StepDone || ph.State == state.StepPending || ph.StartedAt == nil {
			ph.StartedAt = state.Now(start)
		}
		ph.State, ph.EndedAt, ph.Failure = state.StepRunning, nil, nil
		ph.Attempts++
		p.Record(state.Event{At: *state.Now(start), Host: e.Host, Phase: sc.Scope, Result: "started"})
	})
}

// crash ends the process as SIGKILL would, after saying why.
func (e *Engine) crash(out *Printer, msg string) {
	out.Log().Printf("%s", msg)
	_ = out.Log().Close()
	fmt.Fprintln(e.stderr(), msg)
	e.exit(ExitCrash)
}

func (e *Engine) now() time.Time {
	if e.Now == nil {
		return time.Now()
	}
	return e.Now()
}

func (e *Engine) exit(code int) {
	if e.Exit == nil {
		os.Exit(code)
	}
	e.Exit(code)
}

func (e *Engine) stderr() io.Writer {
	if e.Stderr == nil {
		return os.Stderr
	}
	return e.Stderr
}

func (e *Engine) runStep(ctx context.Context, sc *Context, s Step, id string, k, n int) error {
	out := sc.Out
	started := e.now()
	var err error
	unchanged := true
	if e.Faults.FailBefore(id) {
		out.Step(sc.Scope, k, n, s.Title)
		err = fmt.Errorf("%w before %s", ErrInjected, id)
	} else {
		if err := e.update(ctx, sc, func(p *state.Progress) {
			sp := p.Phase(sc.Scope).Step(s.ID)
			sp.State, sp.StartedAt, sp.EndedAt, sp.Error, sp.Host = state.StepRunning, state.Now(started), nil, "", e.Host
			sp.Attempts++
		}); err != nil {
			return err
		}
		out.Step(sc.Scope, k, n, s.Title)
		unchanged, err = e.call(ctx, sc, s, id)
	}
	if err != nil {
		f := e.failure(sc, s.ID, s.Impact, err)
		f.NothingChanged = unchanged
		ended := e.now()
		// The failure is recorded even when the phase's context ended, as
		// it does on a timeout or on interrupt.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
		defer cancel()
		uerr := e.update(rctx, sc, func(p *state.Progress) {
			ph := p.Phase(sc.Scope)
			sp := ph.Step(s.ID)
			sp.State, sp.EndedAt, sp.Error = state.StepFailed, state.Now(ended), f.What
			ph.State, ph.EndedAt, ph.Failure = state.StepFailed, state.Now(ended), f.ReportFailure()
			p.Record(state.Event{At: *state.Now(ended), Host: e.Host, Phase: sc.Scope, Step: s.ID, Result: "failed"})
		})
		if uerr != nil {
			out.Printf("  could not record the failure: %v", uerr)
		}
		return f
	}
	ended := e.now()
	if err := e.update(ctx, sc, func(p *state.Progress) {
		sp := p.Phase(sc.Scope).Step(s.ID)
		sp.State, sp.EndedAt, sp.Error = state.StepDone, state.Now(ended), ""
		p.Record(state.Event{At: *state.Now(ended), Host: e.Host, Phase: sc.Scope, Step: s.ID, Result: "done"})
	}); err != nil {
		return err
	}
	out.Printf("  done in %s", FormatDuration(ended.Sub(started)))
	return nil
}

// recordTimeout bounds the write of a failure to the progress record.
const recordTimeout = 30 * time.Second

// call runs the step with its timeout, through the transport, and reports
// whether the step wrote nothing, as far as the transport tells.
func (e *Engine) call(ctx context.Context, sc *Context, s Step, id string) (bool, error) {
	timeout := s.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	sctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("step timed out after %s", timeout))
	defer cancel()
	unchanged := false
	if e.Transport != nil {
		e.Transport.SetStep(id)
		defer func() { e.Transport.SetStep("") }()
	}
	err := s.Run(sctx, sc)
	if err == nil && s.Verify != nil {
		err = s.Verify(sctx, sc)
	}
	if err != nil && sctx.Err() != nil {
		if cause := context.Cause(sctx); cause != nil && !errors.Is(err, cause) {
			err = fmt.Errorf("%w (%w)", err, cause)
		}
	}
	if e.Transport != nil {
		unchanged = e.Transport.Mutations() == 0
	}
	return unchanged, err
}

// doneAt returns when the step id of the scope was recorded done, and
// whether it was.
func (e *Engine) doneAt(ctx context.Context, sc *Context, id string) (time.Time, bool, error) {
	p, err := sc.Progress.Load(ctx)
	if errors.Is(err, state.ErrNoProgress) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, e.failure(sc, id, "", err)
	}
	ph, ok := p.Phases[sc.Scope]
	if !ok {
		return time.Time{}, false, nil
	}
	for _, s := range ph.Steps {
		if s.ID == id && s.State == state.StepDone {
			if s.EndedAt != nil {
				return s.EndedAt.Time, true, nil
			}
			return time.Time{}, true, nil
		}
	}
	return time.Time{}, false, nil
}

// update writes the progress record, as a Failure when it can't.
func (e *Engine) update(ctx context.Context, sc *Context, mutate func(*state.Progress)) error {
	if _, err := sc.Progress.Update(ctx, func(p *state.Progress) error {
		mutate(p)
		return nil
	}); err != nil {
		return &Failure{
			Phase:     sc.Scope,
			What:      err.Error(),
			RerunSafe: true,
			Next:      NextCommand(sc.Scope),
			Err:       err,
		}
	}
	return nil
}

// failure returns the Failure of the step id, filling in what the step's
// own Failure, if any, leaves out.
func (e *Engine) failure(sc *Context, id, impact string, err error) *Failure {
	f := &Failure{}
	if own, ok := errors.AsType[*Failure](err); ok {
		*f = *own
		switch {
		case f.What == "" && f.Err != nil:
			f.What = f.Err.Error()
		case f.What == "":
			f.What = "the step failed without saying why"
		}
		if f.Err == nil {
			f.Err = errors.New(f.What)
		}
		f.RerunSafe = f.RerunSafe || (!f.Unsafe && !errors.Is(f.Err, report.ErrVerification))
	} else {
		f.What, f.Err = err.Error(), err
		f.RerunSafe = !errors.Is(err, report.ErrVerification)
	}
	if f.Phase == "" {
		f.Phase = sc.Scope
	}
	if f.Step == "" {
		f.Step = id
	}
	if f.Databases == "" {
		f.Databases = impact
	}
	if f.Next == "" {
		if f.RerunSafe {
			f.Next = NextCommand(sc.Scope)
		} else {
			f.Next = collect(sc.Workdir)
		}
	}
	return f
}

// resumeMessage says where a phase resumes: "Resuming switch at step 5/13
// (remove-olm); steps 1-4 done at 14:02-14:03 UTC by host-a".
func resumeMessage(scope string, ph *state.PhaseProgress, steps []Step) string {
	done := make(map[string]state.StepProgress)
	for _, s := range ph.Steps {
		if s.State == state.StepDone {
			done[s.ID] = s
		}
	}
	k := slices.IndexFunc(steps, func(s Step) bool {
		_, ok := done[s.ID]
		return !ok || s.AlwaysRun
	})
	if k < 0 {
		return ""
	}
	msg := fmt.Sprintf("Resuming %s at step %d/%d (%s)", scope, k+1, len(steps), steps[k].ID)
	if k == 0 {
		return msg
	}
	if k == 1 {
		msg += "; step 1 done"
	} else {
		msg += fmt.Sprintf("; steps 1-%d done", k)
	}
	return msg + doneSummary(steps[:k], done)
}

// doneSummary says when, and by which runs, steps were done.
func doneSummary(steps []Step, done map[string]state.StepProgress) string {
	var first, last time.Time
	var hosts []string
	for _, s := range steps {
		sp := done[s.ID]
		if sp.EndedAt == nil {
			continue
		}
		at := sp.EndedAt.UTC()
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
		if sp.Host != "" && !slices.Contains(hosts, sp.Host) {
			hosts = append(hosts, sp.Host)
		}
	}
	var msg string
	if !first.IsZero() {
		msg += fmt.Sprintf(" at %s-%s UTC", first.Format("15:04"), last.Format("15:04"))
	}
	if len(hosts) > 0 {
		msg += " by " + strings.Join(hosts, ", ")
	}
	return msg
}

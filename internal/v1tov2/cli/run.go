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
	"bufio"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// The phases run chains, in order.
const (
	phaseAssess = "assess"
	phasePlan   = "plan"
)

// runOrder is the order run runs the phases in.
//
//nolint:gochecknoglobals // a constant list.
var runOrder = []string{phaseAssess, phasePlan, state.PhasePrepare, state.PhaseSwitch, state.PhaseAdopt, state.PhaseFinalize}

// runOptions are the flags of run.
type runOptions struct {
	until    string
	finalize bool
}

// runChain is the phases run chains, with their flags.
type runChain struct {
	phases map[string]phase
	// flags are the flags of each phase, which run has too.
	flags map[string]*pflag.FlagSet
	// runFlags are run's own flags, set once its command is built.
	runFlags *pflag.FlagSet
}

func runAllPhase() phase {
	return runPhaseOf([]phase{assessPhase(), planPhase(), preparePhase(), switchPhase(), adoptPhase(), finalizePhase()})
}

// runPhaseOf returns run, chaining phases, which are those of runOrder.
func runPhaseOf(phases []phase) phase {
	o := &runOptions{}
	chain := &runChain{phases: make(map[string]phase), flags: make(map[string]*pflag.FlagSet)}
	for _, p := range phases {
		chain.phases[p.name] = p
	}
	return phase{
		name:  "run",
		short: "Run every phase in order, up to finalize",
		long: `run runs assess, plan, prepare, switch and adopt --all in order, and stops at
the first phase that fails, or before finalize, which it prints; --finalize
runs finalize too, and --until <phase> stops after that phase. Run again,
it resumes where it stopped: it skips the phases that are done, and doesn't
plan again once prepare ran, as the choice of providers is frozen then.

It asks to type the name of the kubeconfig context before switch, before
the first adoption, the point of no return, and before finalize. --yes
confirms them all; without a terminal to ask on and without --yes, run
refuses to start, unless --until stops it before switch.

It takes every flag of the phases it runs.`,
		mutating: true,
		// assess and plan change nothing in the cluster.
		lockFree: func() bool {
			return o.until == phaseAssess || o.until == phasePlan
		},
		flags: func(fs *pflag.FlagSet) {
			fs.StringVar(&o.until, "until", "",
				"stop after this phase: "+strings.Join(runOrder, ", "),
			)
			fs.BoolVar(&o.finalize, "finalize", false,
				"run finalize too, after adopt: it removes v1 for good",
			)
			chain.addFlags(fs)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return chain.run(ctx, env, o)
		},
		issue: 3921,
	}
}

// addFlags gives run, whose flags are fs, the flags of every phase it
// chains. A flag two phases have, such as --backup-timeout, is set on
// both.
func (c *runChain) addFlags(fs *pflag.FlagSet) {
	c.runFlags = fs
	for _, name := range runOrder {
		p := c.phases[name]
		if p.flags == nil {
			continue
		}
		pfs := pflag.NewFlagSet(name, pflag.ContinueOnError)
		p.flags(pfs)
		c.flags[name] = pfs
		pfs.VisitAll(func(f *pflag.Flag) {
			if fs.Lookup(f.Name) == nil {
				fs.AddFlag(f)
			}
		})
	}
	// run adopts every database.
	if f := fs.Lookup("all"); f != nil {
		f.Hidden = true
	}
}

// syncFlags sets the flags of each phase that run was given, when run's
// flag of that name is another phase's, and adopt's --all.
func (c *runChain) syncFlags() error {
	if fs, ok := c.flags[state.PhaseAdopt]; ok {
		if err := fs.Set("all", "true"); err != nil {
			return err
		}
	}
	for _, pfs := range c.flags {
		var err error
		pfs.VisitAll(func(f *pflag.Flag) {
			rf := c.runFlags.Lookup(f.Name)
			if err != nil || rf == nil || rf == f || !rf.Changed {
				return
			}
			if sv, ok := rf.Value.(pflag.SliceValue); ok {
				if dst, ok := f.Value.(pflag.SliceValue); ok {
					err = dst.Replace(sv.GetSlice())
					return
				}
			}
			err = f.Value.Set(rf.Value.String())
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// RunResult is the payload of run's report.
type RunResult struct {
	Phases []RunPhase `json:"phases"`
	Next   string     `json:"next,omitempty"`
}

// RunPhase is what run did with a phase.
type RunPhase struct {
	Name string `json:"name"`
	// Result is done, skipped (done before), or failed.
	Result string `json:"result"`
	Report string `json:"report,omitempty"`
}

// Results of a phase run ran.
const (
	runDone    = "done"
	runSkipped = "skipped: done before"
	runFailed  = "failed"
)

func (c *runChain) run(ctx context.Context, env *Env, o *runOptions) (any, error) {
	last, err := stopPhase(o)
	if err != nil {
		return nil, err
	}
	stop := slices.Index(runOrder, last)
	if stop >= slices.Index(runOrder, state.PhaseSwitch) && !env.Options.Yes && !env.terminal {
		return nil, fmt.Errorf("%w: run asks to confirm switch, the first adoption and finalize, and there is no terminal to confirm them on: "+
			"pass --yes to confirm them, or --until plan to stop before changing anything", ErrNotConfirmed,
		)
	}
	if err := c.syncFlags(); err != nil {
		return nil, err
	}
	// One reader for every confirmation, so that none reads ahead of the
	// others' answers.
	env.in = bufio.NewReader(env.in)

	res := &RunResult{Phases: []RunPhase{}}
	for _, name := range runOrder[:stop+1] {
		p, err := loadProgress(ctx, env)
		if err != nil {
			return res, err
		}
		if skipPhase(name, p) {
			env.Printer.Printf("[run] %s: done before", name)
			res.Phases = append(res.Phases, RunPhase{Name: name, Result: runSkipped})
			continue
		}
		sub := *env
		sub.Args = nil
		if name == state.PhaseSwitch {
			if err := c.confirmSwitch(ctx, &sub); err != nil {
				return res, err
			}
			sub.Options.Yes = true
		}
		rp, err := c.runPhase(ctx, &sub, name)
		res.Phases = append(res.Phases, rp)
		if err != nil {
			return res, err
		}
	}
	if last == state.PhaseAdopt {
		res.Next = steps.Tool + " finalize"
		env.Printer.Printf("Every database is adopted. Next: %s, which removes v1 for good, or run --finalize.", res.Next)
	}
	return res, nil
}

// loadProgress returns the progress record, or nil when no migration
// started.
func loadProgress(ctx context.Context, env *Env) (*state.Progress, error) {
	p, err := env.Progress.Load(ctx)
	if errors.Is(err, state.ErrNoProgress) {
		return nil, nil //nolint:nilnil // no migration started.
	}
	return p, err
}

// stopPhase returns the phase run stops after.
func stopPhase(o *runOptions) (string, error) {
	switch {
	case o.until == "" && o.finalize:
		return state.PhaseFinalize, nil
	case o.until == "":
		return state.PhaseAdopt, nil
	case !slices.Contains(runOrder, o.until):
		return "", fmt.Errorf("%w: --until %s: not a phase; the phases are %s", report.ErrPrecondition, o.until, strings.Join(runOrder, ", "))
	case o.finalize && o.until != state.PhaseFinalize:
		return "", fmt.Errorf("%w: --finalize and --until %s contradict each other", report.ErrPrecondition, o.until)
	default:
		return o.until, nil
	}
}

// skipPhase reports whether the phase name is done, given the progress
// record p, nil when no migration started. Once prepare ran, assess and
// plan don't run again: the choice of providers is frozen.
func skipPhase(name string, p *state.Progress) bool {
	if p == nil {
		return false
	}
	switch name {
	case phaseAssess, phasePlan, state.PhasePrepare:
		return p.PhaseDone(state.PhasePrepare)
	case state.PhaseSwitch:
		return p.PhaseDone(state.PhaseSwitch)
	case state.PhaseFinalize:
		return p.State == state.StateDone
	default:
		return false
	}
}

// confirmSwitch asks to confirm switch, unless --yes.
func (c *runChain) confirmSwitch(ctx context.Context, env *Env) error {
	p, err := env.Progress.Load(ctx)
	if err == nil && resuming(p, state.PhaseSwitch) {
		// Confirmed when it started.
		return nil
	}
	if lock, sha, err := planfile.ReadLock(env.Options.Workdir); err == nil {
		if err := env.Header(ctx, lock, sha); err != nil {
			return err
		}
	}
	env.Printer.Printf("switch removes the v1 control plane and installs v2. The databases keep running; " +
		"rollback to v1 stays available until the first database is adopted. Every user logs in to v2 once more, with their v1 password.")
	return env.Confirm("Switch to v2")
}

// runPhase runs the phase name as its own command would, and writes its
// report.
func (c *runChain) runPhase(ctx context.Context, env *Env, name string) (RunPhase, error) {
	p := c.phases[name]
	rp := RunPhase{Name: name, Result: runFailed}
	if p.run == nil {
		return rp, &notImplementedError{phase: p.name, issue: p.issue}
	}
	env.Printer.Printf("")
	env.Printer.Printf("== %s ==", name)
	r := report.New(toolVersion(), name, env.Cluster, env.app.now())
	payload, runErr := p.run(ctx, env)
	r.Finish(env.app.now(), payload, runErr)
	path, err := report.Write(env.Options.Workdir, r)
	if err != nil {
		return rp, errors.Join(runErr, err)
	}
	rp.Report = path
	fmt.Fprintf(env.stderr, "Wrote the %s report to %s\n", name, path)
	if runErr != nil {
		return rp, runErr
	}
	rp.Result = runDone
	return rp, nil
}

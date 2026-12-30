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
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

const (
	phaseGroup = "phases"
	otherGroup = "other"
	issueURL   = "https://github.com/openeverest/openeverest/issues/%d"
)

// runFunc runs a phase. The payload it returns, with or without an error,
// goes into the phase's report.
type runFunc func(ctx context.Context, env *Env) (any, error)

type phase struct {
	name  string
	short string
	long  string
	// use is the command's usage line, the name by default.
	use string
	// args checks the positional arguments; none by default.
	args cobra.PositionalArgs
	// group is the help group of the command, phaseGroup by default.
	group string
	// mutating marks a phase that changes the cluster: it holds the
	// migration lock while it runs, opens a debug log, and has --yes and
	// --break-lock.
	mutating bool
	// lockFree, when set, reports whether this run of a mutating phase
	// changes nothing, so that it doesn't take the migration lock: run
	// --until assess or plan.
	lockFree func() bool
	// flags adds the phase's own flags, if any.
	flags func(fs *pflag.FlagSet)
	// run runs the phase; nil until the phase is implemented.
	run runFunc
	// issue is the issue that implements the phase, while run is nil.
	issue int
}

// phases returns the phases, in the order they run. Each is defined in its
// own file.
func phases() []phase {
	return []phase{
		assessPhase(),
		planPhase(),
		preparePhase(),
		switchPhase(),
		adoptPhase(),
		finalizePhase(),
		runAllPhase(),
		rollbackPhase(),
	}
}

// notImplementedError is the error of a phase that isn't implemented yet.
type notImplementedError struct {
	phase string
	issue int
}

func (e *notImplementedError) Error() string {
	return fmt.Sprintf("%s is not implemented yet: see "+issueURL, e.phase, e.issue)
}

func (a *app) phaseCommand(p phase) *cobra.Command {
	cmd := &cobra.Command{
		Use:     p.name,
		Short:   p.short,
		Long:    p.long,
		Args:    cobra.NoArgs,
		GroupID: phaseGroup,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runPhase(cmd, p, args)
		},
	}
	if p.use != "" {
		cmd.Use = p.use
	}
	if p.args != nil {
		cmd.Args = p.args
	}
	if p.group != "" {
		cmd.GroupID = p.group
	}
	if p.flags != nil {
		p.flags(cmd.Flags())
	}
	if p.mutating {
		cmd.Flags().BoolVarP(&a.opts.Yes, "yes", "y", false,
			"confirm the changes without typing the name of the kubeconfig context",
		)
		cmd.Flags().BoolVar(&a.opts.BreakLock, "break-lock", false,
			"take the migration lock over from another run, when that run is dead",
		)
	}
	if p.run == nil {
		cmd.Short += " (not implemented yet)"
		cmd.Long += "\n\nNot implemented yet: see " + fmt.Sprintf(issueURL, p.issue) + "."
	}
	return cmd
}

// runPhase runs p and writes its report to the work directory. A phase
// that changes the cluster holds the migration lock while it runs.
func (a *app) runPhase(cmd *cobra.Command, p phase, args []string) error {
	if p.run == nil {
		return &notImplementedError{phase: p.name, issue: p.issue}
	}
	env, err := a.env(cmd, p, args)
	if err != nil {
		return err
	}
	defer env.close()
	ctx := cmd.Context()
	if p.mutating && (p.lockFree == nil || !p.lockFree()) {
		var release func()
		if ctx, release, err = env.lock(ctx, p.name); err != nil {
			return err
		}
		defer release()
	}
	r := report.New(toolVersion(), p.name, env.Cluster, a.now())
	payload, runErr := p.run(ctx, env)
	r.Finish(a.now(), payload, runErr)
	path, err := report.Write(env.Options.Workdir, r)
	if err != nil {
		return errors.Join(runErr, err)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Wrote the %s report to %s\n", p.name, path)
	return runErr
}

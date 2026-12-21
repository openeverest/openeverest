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
	"io"
	"io/fs"
	"slices"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Env is what a phase works with.
type Env struct {
	// Options are the global flags, with the work directory resolved, and
	// the release found when --release isn't given.
	Options Options
	// Args are the positional arguments of the phase.
	Args []string
	// Client is a client of the cluster. For a phase that changes the
	// cluster, its requests go through Transport.
	Client client.Client
	// Cluster is the cluster and the v1 installation the phase runs
	// against, as its report records them. A phase that reads the report of
	// an earlier one passes it to report.Read.
	Cluster report.Cluster
	// Out is where the phase writes its result: tables for people or, with
	// --json, the JSON of its payload.
	Out io.Writer
	// Printer writes the phase's progress: to Out, or to stderr with
	// --json, and to the debug log.
	Printer *steps.Printer
	// IgnoreBlockers are the blockers --ignore-blocker ignores.
	IgnoreBlockers []assess.Code

	// What follows is set for the phases that change the cluster only.

	// REST is the configuration of Client, for the Helm SDK.
	REST *rest.Config
	// Transport carries every request of Client and of the Helm SDK; it
	// logs them, and injects crash-mid faults.
	Transport *steps.Transport
	Faults    steps.Faults
	// Log is the debug log, in the work directory.
	Log *steps.DebugLog
	// Progress is the progress record of the migration.
	Progress *state.Store
	// Lease is the migration lock this run holds.
	Lease *state.Lease

	in       io.Reader
	answers  *bufio.Reader
	stderr   io.Writer
	terminal bool
	app      *app
	// Selection holds the defaults of provider selection, which tests
	// replace.
	Selection providers.Options
}

func (a *app) env(cmd *cobra.Command, p phase, args []string) (*Env, error) {
	opts := a.opts
	ignore, err := assess.ParseIgnored(opts.IgnoreBlockers)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", report.ErrPrecondition, err)
	}
	endpoint, err := a.endpoint(opts.kube())
	if err != nil {
		return nil, err
	}
	if opts.Workdir == "" {
		opts.Workdir = defaultWorkdir(endpoint.Context)
	}
	env := &Env{
		Options:        opts,
		Args:           args,
		Out:            cmd.OutOrStdout(),
		IgnoreBlockers: ignore,
		in:             cmd.InOrStdin(),
		Selection:      a.selection,
		stderr:         cmd.ErrOrStderr(),
		terminal:       a.terminal(cmd.InOrStdin()),
		app:            a,
	}
	progress := cmd.OutOrStdout()
	if opts.JSON {
		progress = cmd.ErrOrStderr()
	}
	if p.mutating {
		if err := a.mutatingEnv(cmd, p, env); err != nil {
			env.close()
			return nil, err
		}
	} else if env.Client, err = a.newClient(opts.kube()); err != nil {
		return nil, err
	}
	env.Printer = steps.NewPrinter(progress, a.terminal(progress), env.Log)

	uid, err := kube.ClusterUID(cmd.Context(), env.Client)
	if err != nil {
		env.close()
		return nil, err
	}
	if env.Options.Release == "" {
		env.Options.Release = findRelease(cmd.Context(), env.Client, opts.Namespace, opts.Workdir)
	}
	env.Cluster = report.Cluster{
		Context:   endpoint.Context,
		Server:    endpoint.Server,
		UID:       uid,
		Namespace: opts.Namespace,
		Release:   env.Options.Release,
	}
	return env, nil
}

// mutatingEnv sets env up for p, a phase that changes the cluster: the
// fault injection, the debug log and the client over the transport.
func (a *app) mutatingEnv(cmd *cobra.Command, p phase, env *Env) error {
	faults, err := a.faults()
	if err != nil {
		return err
	}
	if len(faults) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "fault injection active: %s\n", faults)
	}
	env.Faults = faults
	if env.Log, err = steps.OpenDebugLog(env.Options.Workdir, p.name, a.now()); err != nil {
		return err
	}
	cfg, err := a.restConfig(env.Options.kube())
	if err != nil {
		return err
	}
	env.Transport = steps.NewTransport(faults, env.Log, a.exit, cmd.ErrOrStderr())
	env.REST = env.Transport.Wrap(cfg)
	if env.Client, err = a.clientFor(env.REST); err != nil {
		return err
	}
	env.Progress = state.NewStore(env.Client, env.Options.Namespace)
	return nil
}

// findRelease returns the name of the only v1 release in namespace, or,
// once switch replaced it, the release the migration recorded, in the
// cluster or else in the lockfile of workdir; "" when there is none or
// several: assess reports which.
func findRelease(ctx context.Context, c client.Client, namespace, workdir string) string {
	if rel, _, err := inventory.FindRelease(ctx, c, namespace); err == nil && rel.Name != "" {
		return rel.Name
	}
	if p, err := state.NewStore(c, namespace).Load(ctx); err == nil && p.Cluster.Release != "" {
		return p.Cluster.Release
	}
	if l, _, err := planfile.ReadLock(workdir); err == nil && l.Cluster.Namespace == namespace {
		return l.Cluster.Release
	}
	return ""
}

// Begin checks that phase may run, and returns the progress record, nil
// when no migration has started. It refuses, with an error that wraps
// report.ErrPrecondition, a migration of another cluster or installation,
// of another minor version of the tool, or a phase out of order.
// dropUnadopted is finalize's --drop-unadopted.
//
//nolint:unparam // the phases read the record Begin returns.
func (e *Env) Begin(ctx context.Context, phase string, dropUnadopted bool) (*state.Progress, error) {
	p, err := e.Progress.Load(ctx)
	switch {
	case errors.Is(err, state.ErrNoProgress):
		p = nil
	case err != nil:
		return nil, err
	default:
		if err := p.CheckCluster(e.Cluster); err != nil {
			return nil, err
		}
		warning, err := p.CheckTool(toolVersion())
		if err != nil {
			return nil, err
		}
		if warning != "" {
			e.Printer.Printf("warning: %s", warning)
		}
	}
	if l, _, err := planfile.ReadLock(e.Options.Workdir); err == nil {
		if err := l.CheckCluster(e.Cluster); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := state.CheckOrder(p, phase, dropUnadopted); err != nil {
		return nil, err
	}
	return p, nil
}

// RecordIgnored records in the progress record that phase proceeds
// despite the blockers of codes.
func (e *Env) RecordIgnored(ctx context.Context, phase string, codes []assess.Code) error {
	if len(codes) == 0 {
		return nil
	}
	_, err := e.Progress.Update(ctx, func(p *state.Progress) error {
		for _, c := range codes {
			if slices.ContainsFunc(p.IgnoredBlockers, func(b state.IgnoredBlocker) bool { return b.Code == string(c) && b.Phase == phase }) {
				continue // recorded by an earlier run of the phase
			}
			p.IgnoredBlockers = append(p.IgnoredBlockers, state.IgnoredBlocker{
				Code: string(c), Phase: phase, At: *state.Now(e.app.now()), Host: state.Host(),
			})
		}
		return nil
	})
	return err
}

// Steps returns the context of the steps of the phase, without a plan or a
// lockfile, which the phase sets if it reads them.
func (e *Env) Steps() *steps.Context {
	return &steps.Context{
		Client:   e.Client,
		REST:     e.REST,
		Ledger:   state.NewLedgerStore(state.NewBlobStore(e.Client, e.Options.Namespace), e.Progress, e.Options.Workdir),
		Progress: e.Progress,
		Workdir:  e.Options.Workdir,
		Out:      e.Printer,
	}
}

// Engine returns the step engine of the phase, over sc.
func (e *Env) Engine(sc *steps.Context) *steps.Engine {
	return &steps.Engine{
		Context:   sc,
		Faults:    e.Faults,
		Transport: e.Transport,
		Host:      state.Host(),
		Now:       e.app.now,
		Exit:      e.app.exit,
		Stderr:    e.stderr,
	}
}

func (e *Env) close() {
	if e.Log != nil {
		_ = e.Log.Close()
	}
}

// lock takes the migration lock for phase, or over from another run with
// --break-lock, which it records in the progress history. It returns the
// context the phase runs with, cancelled if the lock is lost, and the
// function that gives the lock up.
func (e *Env) lock(ctx context.Context, phase string) (context.Context, func(), error) {
	l, lctx, err := state.AcquireLease(ctx, e.Client, e.Options.Namespace, state.LeaseOptions{
		Break: e.Options.BreakLock,
		Now:   e.app.now,
		OnWait: func(holder string, wait time.Duration) {
			e.Printer.Printf("The migration lock of %s seems expired; making sure it is (up to %s).", holder, wait)
		},
	})
	if err != nil {
		return nil, nil, err
	}
	e.Lease = l
	if e.Transport != nil {
		e.Transport.SetFence(l.Valid)
	}
	release := func() {
		if e.Transport != nil {
			e.Transport.SetFence(nil)
		}
		// The phase's context may be cancelled already.
		if err := l.Release(context.WithoutCancel(ctx)); err != nil {
			e.Printer.Printf("warning: %v", err)
		}
	}
	if l.Broken != "" {
		e.Printer.Printf("Took the migration lock over from %s (--break-lock).", l.Broken)
		if err := e.recordEvent(lctx, phase, "lock taken over from "+l.Broken); err != nil {
			release()
			return nil, nil, err
		}
	}
	return lctx, release, nil
}

// recordEvent adds an event to the progress history, if a migration has
// started.
func (e *Env) recordEvent(ctx context.Context, phase, result string) error {
	if _, err := e.Progress.Load(ctx); errors.Is(err, state.ErrNoProgress) {
		return nil
	} else if err != nil {
		return err
	}
	_, err := e.Progress.Update(ctx, func(p *state.Progress) error {
		p.Record(state.Event{At: *state.Now(e.app.now()), Host: state.Host(), Phase: phase, Result: result})
		return nil
	})
	return err
}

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

// Package cli is the command line of openeverest-v1-to-v2, the tool that
// upgrades an OpenEverest v1 installation to v2 in place.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Name is the name of the tool's binary.
const Name = "openeverest-v1-to-v2"

const defaultNamespace = "everest-system"

const rootLong = Name + ` upgrades an OpenEverest v1 installation to v2 in place.
The databases keep running and keep their data: the tool removes the v1
control plane, installs v2, and has the v2 providers adopt the database
clusters v1 created.

To move databases into OpenEverest, use the Migrations plugin instead.

Run the phases in order, or all of them with run. Each phase writes a JSON
report, <phase>.json, to the work directory.

Exit statuses:
  0  done
  1  failed; running the phase again is safe, and status says what changed
  2  blocked, refused or not confirmed, before changing anything
  3  a change was made, then a check of the databases failed: a person must
     look before anything runs again`

// Exit statuses of the tool, besides 0.
const (
	// ExitFailed is the exit status of a phase that failed. Running it
	// again is safe.
	ExitFailed = 1
	// ExitBlocked is the exit status of a phase that found what blocks the
	// upgrade, refused to start, or wasn't confirmed: before it changed
	// anything. A refusal a step finds after earlier steps of the same run
	// wrote something still exits 2 when that failed step itself changed
	// nothing (steps.Failure.NothingChanged): what changes is per step.
	ExitBlocked = 2
	// ExitVerification is the exit status of a phase that made a change and
	// then found a database not as it must be.
	ExitVerification = 3
)

// ErrNotConfirmed is the error of a phase the user didn't confirm.
var ErrNotConfirmed = errors.New("not confirmed")

// ExitStatus returns the exit status of err, an error Execute returned:
// 0 for nil.
func ExitStatus(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, report.ErrVerification):
		return ExitVerification
	case errors.Is(err, state.ErrLockLost), changedSomething(err):
		// A phase that may have changed the cluster failed, even if why
		// is that something blocks it now.
		return ExitFailed
	case errors.Is(err, report.ErrBlocked), errors.Is(err, ErrNotConfirmed),
		errors.Is(err, state.ErrLocked), errors.Is(err, report.ErrPrecondition):
		return ExitBlocked
	default:
		return ExitFailed
	}
}

// changedSomething reports whether err is the Failure of a step that may
// have written to the cluster.
func changedSomething(err error) bool {
	f, ok := errors.AsType[*steps.Failure](err)
	return ok && !f.NothingChanged
}

// Options are the global flags.
type Options struct {
	// Kubeconfig and Context select the cluster.
	Kubeconfig string
	Context    string
	// Namespace is the namespace v1 is installed in.
	Namespace string
	// Release is the name of the v1 Helm release; "" to find it.
	Release string
	// Workdir is the work directory. Until a phase resolves it, "" stands
	// for the default, which depends on the kubeconfig context.
	Workdir string
	// IgnoreBlockers are the codes of the blockers the phases proceed
	// despite, of those that may be ignored.
	IgnoreBlockers []string
	// JSON has a phase print its payload as JSON on stdout, and its
	// progress on stderr.
	JSON bool
	// Yes confirms the changes without asking.
	Yes bool
	// BreakLock takes the migration lock over from another run.
	BreakLock bool
}

func (o Options) kube() kube.Options {
	return kube.Options{Kubeconfig: o.Kubeconfig, Context: o.Context}
}

// app is the tool, with what tests replace.
type app struct {
	opts   Options
	phases []phase
	// newClient returns the client of the read-only commands.
	newClient func(kube.Options) (client.Client, error)
	// restConfig and clientFor return the client of the phases that change
	// the cluster, whose configuration the tool wraps in between.
	restConfig func(kube.Options) (*rest.Config, error)
	clientFor  func(*rest.Config) (client.Client, error)
	endpoint   func(kube.Options) (kube.Endpoint, error)
	now        func() time.Time
	// terminal reports whether f, stdin or stdout, is a terminal.
	terminal func(f any) bool
	// faults returns the faults to inject.
	faults func() (steps.Faults, error)
	// exit exits the process, for crash faults.
	exit func(int)
	// selection holds the defaults of provider selection.
	selection providers.Options
	// pull pulls a chart of the lockfile into the work directory again.
	pull func(ctx context.Context, workdir string, c planfile.ChartLock) error
	// pmmVersion asks a PMM server its version.
	pmmVersion func(context.Context, pmm.Server) (string, error)
	// portForward forwards a local port to a Service of the cluster.
	portForward func(context.Context, *rest.Config, client.Reader, service) (*tunnel, error)
	// resolves reports whether a host name resolves.
	resolves func(context.Context, string) bool
	// discover returns what discovers every API group of a cluster.
	discover func(*rest.Config) (func() error, error)
}

func newApp() *app {
	return &app{
		phases:      phases(),
		newClient:   kube.NewClient,
		restConfig:  kube.RESTConfig,
		clientFor:   kube.NewClientFor,
		endpoint:    kube.EndpointOf,
		now:         time.Now,
		terminal:    isTerminal,
		faults:      steps.FaultsFromEnv,
		exit:        os.Exit,
		pull:        pullChart,
		pmmVersion:  pmm.Version,
		portForward: portForward,
		resolves:    resolves,
		discover:    discover,
	}
}

// isTerminal reports whether f is a file that is a terminal.
func isTerminal(f any) bool {
	file, ok := f.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// PrintError writes err, an error Execute returned, to w: a failure of a
// step as the error contract's four lines, blockers as they are, and
// anything else as an error.
func PrintError(w io.Writer, err error) {
	if f := report.FailureOf(err); f != nil {
		steps.PrintFailure(w, f)
		return
	}
	if ExitStatus(err) == ExitBlocked {
		// Not an error: the phase did its job, and refused.
		fmt.Fprintln(w, err)
		return
	}
	fmt.Fprintln(w, "Error:", err)
}

// Execute runs the tool with the command line arguments.
func Execute() error {
	// The tool reports through its own output; controller-runtime would
	// otherwise warn, with a stack trace, that it has no logger.
	ctrllog.SetLogger(logr.Discard())
	// List the phases in the order they run, not alphabetically.
	cobra.EnableCommandSorting = false

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return NewRootCommand().ExecuteContext(ctx)
}

// NewRootCommand returns the tool's root command.
func NewRootCommand() *cobra.Command {
	return newApp().rootCommand()
}

func (a *app) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           Name,
		Short:         "Upgrade an OpenEverest v1 installation to v2 in place",
		Long:          rootLong,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.CompletionOptions.DisableDefaultCmd = true

	f := root.PersistentFlags()
	f.StringVar(&a.opts.Kubeconfig, "kubeconfig", "",
		"path to the kubeconfig file; by default $KUBECONFIG, or ~/.kube/config",
	)
	f.StringVar(&a.opts.Context, "context", "",
		"kubeconfig context to use instead of the current one",
	)
	f.StringVar(&a.opts.Namespace, "namespace", defaultNamespace,
		"namespace OpenEverest v1 is installed in",
	)
	f.StringVar(&a.opts.Release, "release", "",
		"name of the OpenEverest v1 Helm release; by default the release of chart openeverest 1.x in --namespace",
	)
	f.StringVar(&a.opts.Workdir, "workdir", "",
		"directory for the reports and the files the phases write; by default ./"+Name+"-<context>, after the kubeconfig context",
	)
	f.StringArrayVar(&a.opts.IgnoreBlockers, "ignore-blocker", nil,
		"proceed despite the blocker of this code, if it may be ignored; repeat for several",
	)
	f.BoolVar(&a.opts.JSON, "json", false,
		"print the payload of the phase's report as JSON, and the progress on stderr",
	)

	root.AddGroup(&cobra.Group{ID: phaseGroup, Title: "Phases, in order:"})
	for _, p := range a.phases {
		root.AddCommand(a.phaseCommand(p))
	}
	root.AddGroup(&cobra.Group{ID: otherGroup, Title: "Other commands:"})
	root.AddCommand(a.statusCommand())
	root.AddCommand(versionCommand())
	return root
}

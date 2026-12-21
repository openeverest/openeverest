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

// Package cli is the command line of everest-v1-to-v2, the tool that
// upgrades an OpenEverest v1 installation to v2 in place.
package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

// Name is the name of the tool's binary.
const Name = "everest-v1-to-v2"

const (
	defaultNamespace = "everest-system"
	defaultRelease   = "everest"
)

const rootLong = Name + ` upgrades an OpenEverest v1 installation to v2 in place.
The databases keep running and keep their data: the tool removes the v1
control plane, installs v2, and has the v2 providers adopt the database
clusters v1 created.

To move databases into OpenEverest, use the Migrations plugin instead.

Run the phases in order, or all of them with run. Each phase writes a JSON
report, <phase>.json, to the work directory.

A phase exits with status 1 when it fails, and 2 when it finds what blocks
the upgrade.`

// Exit statuses of the tool, besides 0.
const (
	// ExitFailed is the exit status of a phase that failed.
	ExitFailed = 1
	// ExitBlocked is the exit status of a phase that found what blocks the
	// upgrade.
	ExitBlocked = 2
)

// ExitStatus returns the exit status of err, an error Execute returned.
func ExitStatus(err error) int {
	if errors.Is(err, report.ErrBlocked) {
		return ExitBlocked
	}
	return ExitFailed
}

// Options are the global flags.
type Options struct {
	// Kubeconfig and Context select the cluster.
	Kubeconfig string
	Context    string
	// Namespace is the namespace v1 is installed in.
	Namespace string
	// Release is the name of the v1 Helm release.
	Release string
	// Workdir is the work directory. Until a phase resolves it, "" stands
	// for the default, which depends on the kubeconfig context.
	Workdir string
	// Force has the phases proceed despite blockers.
	Force bool
}

func (o Options) kube() kube.Options {
	return kube.Options{Kubeconfig: o.Kubeconfig, Context: o.Context}
}

// app is the tool, with what tests replace.
type app struct {
	opts      Options
	phases    []phase
	newClient func(kube.Options) (client.Client, error)
	endpoint  func(kube.Options) (kube.Endpoint, error)
	now       func() time.Time
	// selection holds the defaults of provider selection.
	selection providers.Options
}

func newApp() *app {
	return &app{phases: phases(), newClient: kube.NewClient, endpoint: kube.EndpointOf, now: time.Now}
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
	f.StringVar(&a.opts.Release, "release", defaultRelease,
		"name of the OpenEverest v1 Helm release",
	)
	f.StringVar(&a.opts.Workdir, "workdir", "",
		"directory for the reports and the files the phases write; by default ./"+Name+"-<context>, after the kubeconfig context",
	)
	f.BoolVar(&a.opts.Force, "force", false,
		"proceed despite blockers",
	)

	root.AddGroup(&cobra.Group{ID: phaseGroup, Title: "Phases, in order:"})
	for _, p := range a.phases {
		root.AddCommand(a.phaseCommand(p))
	}
	root.AddCommand(versionCommand())
	return root
}

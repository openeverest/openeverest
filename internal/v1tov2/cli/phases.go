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
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

const (
	phaseGroup = "phases"
	issueURL   = "https://github.com/openeverest/openeverest/issues/%d"
)

// Env is what a phase works with.
type Env struct {
	// Options are the global flags, with the work directory resolved.
	Options Options
	// Client is a client of the cluster.
	Client client.Client
	// Cluster is the cluster and the v1 installation the phase runs
	// against, as its report records them. A phase that reads the report of
	// an earlier one passes it to report.Read.
	Cluster report.Cluster
	// Out is where the phase writes its output for people.
	Out io.Writer
	// Selection holds the defaults of provider selection, which tests
	// replace.
	Selection providers.Options
}

// runFunc runs a phase. The payload it returns, with or without an error,
// goes into the phase's report.
type runFunc func(ctx context.Context, env *Env) (any, error)

type phase struct {
	name  string
	short string
	long  string
	// flags adds the phase's own flags, if any.
	flags func(fs *pflag.FlagSet)
	// run runs the phase; nil until the phase is implemented.
	run runFunc
	// issue is the issue that implements the phase, while run is nil.
	issue int
}

func phases() []phase {
	return []phase{
		assessPhase(),
		planPhase(),
		{
			name:  "prepare",
			short: "Export the v1 state the upgrade and a rollback need",
			long: `prepare checks that nothing blocks the upgrade, then exports the v1 state to
the work directory: what switch carries over to v2, and what a rollback
restores.`,
			issue: 3917,
		},
		{
			name:  "switch",
			short: "Replace the v1 control plane with v2; databases keep running",
			long: `switch removes the v1 control plane without deleting any database, then
installs OpenEverest v2 and the providers that take over the engines in use.
The databases keep running, unmanaged, until adopt hands them over.`,
			issue: 3918,
		},
		{
			name:  "adopt",
			short: "Hand each database over to its v2 provider",
			long: `adopt creates the v2 Instance of each database, waits for its provider to
take over the existing Percona cluster, and checks that the cluster, its
volumes and its credentials were kept.`,
			issue: 3920,
		},
		{
			name:  "finalize",
			short: "Remove what is left of v1",
			long: `finalize deletes what is left of v1 once every database is adopted: its
custom resources, CRDs and OLM objects.`,
			issue: 3921,
		},
		{
			name:  "run",
			short: "Run every phase in order",
			long: `run runs assess, plan, prepare, switch, adopt and finalize in order, and
stops at the first phase that fails.`,
			issue: 3921,
		},
	}
}

func planPhase() phase {
	// plan chooses the provider releases as assess does, with the same
	// flags, to convert the databases for them.
	o := &providerOptions{}
	return phase{
		name:  "plan",
		short: "Write the v2 objects the upgrade will create, for review",
		long: `plan converts the DatabaseClusters, their backups and monitoring, and the
v1 accounts, settings and RBAC into the v2 objects the upgrade will create,
for the provider releases it chooses as assess does, and writes them to
the work directory for review. It changes nothing.`,
		flags: o.addFlags,
		issue: 3907,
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
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runPhase(cmd, p)
		},
	}
	if p.flags != nil {
		p.flags(cmd.Flags())
	}
	if p.run == nil {
		cmd.Short += " (not implemented yet)"
		cmd.Long += "\n\nNot implemented yet: see " + fmt.Sprintf(issueURL, p.issue) + "."
	}
	return cmd
}

// runPhase runs p and writes its report to the work directory.
func (a *app) runPhase(cmd *cobra.Command, p phase) error {
	if p.run == nil {
		return &notImplementedError{phase: p.name, issue: p.issue}
	}
	env, err := a.env(cmd)
	if err != nil {
		return err
	}
	r := report.New(toolVersion(), p.name, env.Cluster, a.now())
	payload, runErr := p.run(cmd.Context(), env)
	r.Finish(a.now(), payload, runErr)
	path, err := report.Write(env.Options.Workdir, r)
	if err != nil {
		return errors.Join(runErr, err)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Wrote the %s report to %s\n", p.name, path)
	return runErr
}

func (a *app) env(cmd *cobra.Command) (*Env, error) {
	opts := a.opts
	endpoint, err := a.endpoint(opts.kube())
	if err != nil {
		return nil, err
	}
	if opts.Workdir == "" {
		opts.Workdir = defaultWorkdir(endpoint.Context)
	}
	c, err := a.newClient(opts.kube())
	if err != nil {
		return nil, err
	}
	uid, err := kube.ClusterUID(cmd.Context(), c)
	if err != nil {
		return nil, err
	}
	cluster := report.Cluster{
		Context:   endpoint.Context,
		Server:    endpoint.Server,
		UID:       uid,
		Namespace: opts.Namespace,
		Release:   opts.Release,
	}
	return &Env{Options: opts, Client: c, Cluster: cluster, Out: cmd.OutOrStdout(), Selection: a.selection}, nil
}

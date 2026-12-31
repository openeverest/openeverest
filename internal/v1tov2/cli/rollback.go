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
	"time"

	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/rollback"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// rollbackFlags are the flags of rollback.
type rollbackFlags struct {
	readyTimeout   time.Duration
	installTimeout time.Duration
}

func rollbackPhase() phase {
	f := &rollbackFlags{}
	return phase{
		name:  "rollback",
		short: "Restore v1 after switch, until the first adoption",
		long: `rollback undoes switch: it removes what v2 installed and restores the v1
control plane from the export prepare made. It is available from any step of
switch, and until adopt creates the first Instance.

It deletes the v2 objects the migration created, uninstalls the v2 providers
and OpenEverest v2, restores v1's accounts, settings and RBAC, the owner
references and finalizers switch removed and the init images it pinned,
reinstalls the v1 Helm releases as they were, has OLM install v1's operators
at the versions v1 ran, and checks that every database is ready under v1,
with no pod restarted. The databases keep running throughout.

The export is read from the cluster, where prepare stored it, so rollback
needs no work directory; when the work directory has one too, the two must be
the same. Once rollback is done, migrating again starts with prepare.`,
		group:    otherGroup,
		mutating: true,
		flags: func(fs *pflag.FlagSet) {
			fs.DurationVar(&f.readyTimeout, "ready-timeout", rollback.DefaultReadyTimeout,
				"how long to wait for v1 and every database to be ready again",
			)
			fs.DurationVar(&f.installTimeout, "install-timeout", rollback.DefaultInstallTimeout,
				"how long each Helm uninstall and install may take",
			)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return runRollback(ctx, env, f)
		},
		issue: 3919,
	}
}

// RollbackResult is the payload of the rollback report.
type RollbackResult struct {
	// State is the state of the migration afterwards.
	State state.MigrationState `json:"state"`
	// V1 is the version of v1 restored.
	V1 string `json:"v1,omitempty"`
	// Export is where the export was read from.
	Export string `json:"export,omitempty"`
	// Next is the command to run next.
	Next string `json:"next,omitempty"`
}

func runRollback(ctx context.Context, env *Env, f *rollbackFlags) (any, error) {
	res := &RollbackResult{}
	b, err := beginRollback(ctx, env, res)
	if err != nil {
		return res, err
	}
	if _, err := env.Progress.Update(ctx, func(p *state.Progress) error {
		p.State = state.StateRollingBack
		return nil
	}); err != nil {
		return res, err
	}
	res.State = state.StateRollingBack
	err = env.Engine(env.Steps()).Run(ctx, state.PhaseRollback, rollback.Steps(rollback.Options{
		SystemNamespace: env.Options.Namespace,
		Export:          b.exp,
		SwitchStarted:   rollback.SwitchStarted(b.p, b.l),
		OLMNamespaces:   len(b.l.OLM),
		ReadyTimeout:    f.readyTimeout,
		InstallTimeout:  f.installTimeout,
	}))
	if err != nil {
		return res, err
	}
	host := state.Host()
	if _, err := env.Progress.Update(ctx, func(p *state.Progress) error {
		rollback.Archive(p, env.app.now(), host)
		return nil
	}); err != nil {
		return res, err
	}
	res.State = state.StateRolledBack
	blobs := state.NewBlobStore(env.Client, env.Options.Namespace)
	for _, name := range []string{state.ExportBlob, state.LedgerBlob} {
		if err := blobs.Delete(ctx, name); err != nil {
			env.Printer.Printf("Warning: delete the migration's %s from the cluster: %v; delete the Secrets openeverest-v1-to-v2-%s-* of %s", name, err, name, env.Options.Namespace)
		}
	}
	env.Printer.Printf("%s.", rollback.LeftInPlace)
	res.Next = steps.Tool + " prepare"
	env.Printer.Printf("OpenEverest v1 is back, with every database. To migrate again, start with: %s", res.Next)
	return res, nil
}

// begun is what rollback read before its first change.
type begun struct {
	p   *state.Progress
	l   *state.Ledger
	exp *rollback.Export
}

// beginRollback checks, before any change, that rollback may run: the
// phase order, the ledger and the export are there, no database was
// adopted, and v2 holds nothing the migration didn't create. Then it asks to confirm.
func beginRollback(ctx context.Context, env *Env, res *RollbackResult) (*begun, error) {
	p, err := env.Begin(ctx, state.PhaseRollback, false)
	if err != nil {
		return nil, err
	}
	res.State = p.State
	l, err := env.Steps().Ledger.Load(ctx)
	if errors.Is(err, state.ErrNoLedger) {
		return nil, fmt.Errorf("%w: %w", report.ErrPrecondition, err)
	}
	if err != nil {
		return nil, err
	}
	exp, from, err := rollback.LoadExport(ctx, state.NewBlobStore(env.Client, env.Options.Namespace), env.Progress, p, env.Options.Workdir)
	if err != nil {
		return nil, err
	}
	res.Export = from
	if err := rollback.CheckNotAdopted(ctx, env.Client, l); err != nil {
		return nil, err
	}
	if err := rollback.CheckNoUserV2Objects(ctx, env.Client, l); err != nil {
		return nil, err
	}
	if len(l.V1Releases) > 0 {
		res.V1 = l.V1Releases[0].Version
	}
	lock, lockSHA, err := planfile.ReadLock(env.Options.Workdir)
	if err != nil {
		lock = nil // rollback needs no work directory.
	}
	if err := env.Header(ctx, lock, lockSHA); err != nil {
		return nil, err
	}
	env.Printer.Printf("Export    read from %s", from)
	what := "rollback uninstalls OpenEverest v2 and the providers switch installed, and reinstalls OpenEverest v1"
	if res.V1 != "" {
		what += " " + res.V1
	}
	if err := env.Confirm(what + " as it was; the databases keep running"); err != nil {
		return nil, err
	}
	return &begun{p: p, l: l, exp: exp}, nil
}

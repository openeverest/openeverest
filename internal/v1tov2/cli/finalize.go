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
	"io/fs"

	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/finalize"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// finalizeOptions are the flags of finalize.
type finalizeOptions struct {
	dropUnadopted bool
	removeOLMCRDs bool
	keepExport    bool
}

func finalizePhase() phase {
	o := &finalizeOptions{}
	return phase{
		name:  "finalize",
		short: "Remove what is left of v1",
		long: `finalize deletes what is left of v1 once every database is adopted: its
custom resources, deleted with orphan propagation so that nothing they own
is deleted with them, and its CRDs. With --remove-olm-crds it also deletes
OLM's CRDs, when v1 installed OLM and nothing else uses it. Then it checks
that every database is as adopt left it, and deletes the copy of v1's
state the tool kept in the cluster, unless --keep-export is given.

It refuses while a DatabaseCluster has no Instance that controls its
Percona cluster and is Ready. --drop-unadopted deletes the DatabaseClusters
that have no Instance, and leaves their clusters running without
OpenEverest. finalize can't be undone: it asks to type the name of the
kubeconfig context first, unless --yes is given.`,
		mutating: true,
		flags: func(fs *pflag.FlagSet) {
			fs.BoolVar(&o.dropUnadopted, "drop-unadopted", false,
				"delete the DatabaseClusters that have no Instance, and leave their clusters running without OpenEverest",
			)
			fs.BoolVar(&o.removeOLMCRDs, "remove-olm-crds", false,
				"also delete OLM's CRDs, when v1 installed OLM and nothing else uses it",
			)
			fs.BoolVar(&o.keepExport, "keep-export", false,
				"keep the export of v1 and the ledger the tool kept in the cluster",
			)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return runFinalize(ctx, env, o)
		},
	}
}

// FinalizeResult is the payload of finalize's report.
type FinalizeResult struct {
	Readiness *finalize.Readiness `json:"readiness,omitempty"`
	Result    *finalize.Result    `json:"result,omitempty"`
}

func runFinalize(ctx context.Context, env *Env, o *finalizeOptions) (any, error) {
	p, err := env.Begin(ctx, state.PhaseFinalize, o.dropUnadopted)
	if err != nil {
		return nil, err
	}
	lock, lockSHA, err := planfile.ReadLock(env.Options.Workdir)
	switch {
	case errors.Is(err, fs.ErrNotExist) && o.removeOLMCRDs:
		return nil, fmt.Errorf("%w: --remove-olm-crds needs the %s of the migration, to tell whether v1 installed OLM: pass the --workdir plan ran with",
			report.ErrPrecondition, planfile.LockFile,
		)
	case errors.Is(err, fs.ErrNotExist):
		lock = nil
	case err != nil:
		return nil, err
	}
	if err := env.Header(ctx, lock, lockSHA); err != nil {
		return nil, err
	}
	opts, err := o.options(ctx, env, lock)
	if err != nil {
		return nil, err
	}
	res := &FinalizeResult{}
	if res.Readiness, err = finalize.Check(ctx, env.Client, opts); err != nil {
		return res, err
	}
	if !resuming(p, state.PhaseFinalize) {
		env.Printer.Printf("finalize deletes v1's objects and CRDs; the databases keep running under v2. It can't be undone.")
		if n := len(res.Readiness.Unadopted); n > 0 {
			env.Printer.Printf("%s have no Instance, and keep running without OpenEverest (--drop-unadopted).", plural(n, "database"))
		}
		if err := env.Confirm("Remove v1"); err != nil {
			return res, err
		}
	}
	if _, err := env.Progress.Update(ctx, func(p *state.Progress) error {
		p.State = state.StateFinalizing
		return nil
	}); err != nil {
		return res, err
	}
	res.Result = &finalize.Result{}
	sc := env.Steps()
	sc.Lock = lock
	if err := env.Engine(sc).Run(ctx, state.PhaseFinalize, finalize.Steps(opts, res.Readiness, res.Result)); err != nil {
		return res, err
	}
	env.Printer.Printf("v1 is gone: the upgrade is done. The work directory %s holds v1's credentials: keep it safe, or delete it.", env.Options.Workdir)
	return res, nil
}

// resuming reports whether scope started before and didn't finish.
func resuming(p *state.Progress, scope string) bool {
	if p == nil {
		return false
	}
	ph, ok := p.Phases[scope]
	return ok && (ph.State == state.StepRunning || ph.State == state.StepFailed)
}

// options returns the options of finalize, by its flags, the lockfile, nil
// when there is none, and the ledger.
func (o *finalizeOptions) options(ctx context.Context, env *Env, lock *planfile.Lock) (finalize.Options, error) {
	opts := finalize.Options{
		SystemNamespace: env.Options.Namespace,
		DropUnadopted:   o.dropUnadopted,
		RemoveOLMCRDs:   o.removeOLMCRDs,
		KeepExport:      o.keepExport,
	}
	if lock != nil {
		opts.OLMInstalledByV1 = lock.V1.OLMInstalledByV1
	}
	if o.removeOLMCRDs {
		var err error
		if opts.OLMOperators, err = olmOperators(ctx, env); err != nil {
			return opts, err
		}
	}
	return opts, nil
}

// olmOperators returns the OLM Operator objects the ledger records for
// v1's Subscriptions, which --remove-olm-crds deletes.
func olmOperators(ctx context.Context, env *Env) ([]kube.ObjRef, error) {
	l, err := env.Steps().Ledger.Load(ctx)
	if errors.Is(err, state.ErrNoLedger) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []kube.ObjRef
	for _, rec := range l.OLM {
		out = append(out, rec.Operators...)
	}
	return out, nil
}

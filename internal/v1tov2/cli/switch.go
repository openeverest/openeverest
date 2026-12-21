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
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/switchover"
)

// switchFlags are the flags of switch.
type switchFlags struct {
	installTimeout     time.Duration
	readyTimeout       time.Duration
	providersNamespace string
}

func switchPhase() phase {
	f := &switchFlags{}
	return phase{
		name:  "switch",
		short: "Replace the v1 control plane with v2; databases keep running",
		long: `switch removes the v1 control plane without deleting any database, then
installs OpenEverest v2 and the providers that take over the engines in use.
The databases keep running, unmanaged, until adopt hands them over. Until
the first adoption, rollback restores v1.

It runs the steps below, each recorded in the cluster as it completes, so
that switch run again after an interruption resumes where it stopped.
Between remove-olm and install-providers no operator manages the
databases: no failover, no backup. It installs the charts prepare pulled
into the work directory, and fetches none.

  1  snapshot           record the pods of the databases
  2  freeze-v1          delete v1's admission webhooks; stop its operator and server
  3  owner-audit        remove owner references to v1 objects; relabel backup credentials
  4  detach             remove v1's finalizers, and those that delete backup data
  5  pin-init-images    pin each PXC and PSMDB cluster's init image
  6  remove-olm         remove the v1 Percona operators
  7  apply-crds         apply the CRDs of the providers' operators
  8  remove-v1-release  remove the v1 Helm releases, object by object
  9  create-platform    hand accounts, JWT key, settings and RBAC policy over to v2
  10 check-overlap      check that nothing v2 installs exists already
  11 install-core       install OpenEverest v2
  12 install-providers  install the providers
  13 create-storages    create the v2 backup storages and monitoring destinations
  14 verify             check the databases are ready, and no pod restarted

It exits with status 0 when done, 1 when a step failed and re-running is
safe, 2 when it refused to start, and 3 when it changed the cluster but a
check of the databases failed: someone must look.`,
		mutating: true,
		flags: func(fs *pflag.FlagSet) {
			fs.DurationVar(&f.installTimeout, "install-timeout", switchover.DefaultInstallTimeout,
				"how long to wait for each Helm release to be ready",
			)
			fs.DurationVar(&f.readyTimeout, "ready-timeout", switchover.DefaultReadyTimeout,
				"how long to wait for the databases to be ready under the v2 operators",
			)
			fs.StringVar(&f.providersNamespace, "providers-namespace", "",
				"namespace to install the providers in (default: the namespace of v1)",
			)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return runSwitch(ctx, env, f)
		},
	}
}

// SwitchResult is the payload of switch's report.
type SwitchResult struct {
	// Steps are the steps, with their state.
	Steps []state.StepProgress `json:"steps"`
	// Pods are the database pods switch must not disturb.
	Pods int `json:"pods"`
	// Releases are the v2 Helm releases switch installed.
	Releases []state.ReleaseRecord `json:"releases,omitempty"`
}

func runSwitch(ctx context.Context, env *Env, f *switchFlags) (any, error) {
	p, err := env.Begin(ctx, state.PhaseSwitch, false)
	if err != nil {
		return nil, err
	}
	lock, lockSHA, plan, err := readPrepared(env, p)
	if err != nil {
		return nil, err
	}
	if err := env.Header(ctx, lock, lockSHA); err != nil {
		return nil, err
	}
	resuming := p.Phases[state.PhaseSwitch] != nil && p.Phases[state.PhaseSwitch].State != state.StepPending
	if !resuming {
		if err := checkCurrent(ctx, env); err != nil {
			return nil, err
		}
		if err := recheck(ctx, env, plan); err != nil {
			return nil, err
		}
	}
	if err := env.Confirm("switch removes the v1 control plane and installs v2; the databases keep running," +
		" and rollback stays available until the first adoption"); err != nil {
		return nil, err
	}
	if _, err := env.Progress.Update(ctx, func(p *state.Progress) error {
		if p.LockSHA256 == "" {
			p.LockSHA256 = lockSHA
		}
		p.State = state.StateSwitching
		return nil
	}); err != nil {
		return nil, err
	}

	sc := env.Steps()
	sc.Plan, sc.Lock = plan, lock
	runErr := env.Engine(sc).Run(ctx, state.PhaseSwitch, switchover.Steps(switchover.Options{
		SystemNamespace:    env.Options.Namespace,
		ProvidersNamespace: f.providersNamespace,
		InstallTimeout:     f.installTimeout,
		ReadyTimeout:       f.readyTimeout,
	}))
	if runErr == nil {
		if _, err := env.Progress.Update(ctx, func(p *state.Progress) error {
			p.State = state.StateSwitched
			return nil
		}); err != nil {
			return nil, err
		}
	}
	res := switchResult(ctx, env, sc)
	if runErr != nil {
		return res, runErr
	}
	env.Printer.Printf("Switched to OpenEverest v2. The databases run under the v2 operators, not yet adopted:")
	env.Printer.Printf("rollback to v1 stays available until the first database is adopted.")
	env.Printer.Printf("Next: %s adopt --all", steps.Tool)
	return res, nil
}

// readPrepared reads the lockfile and plan prepare left in the work
// directory, and checks them and the charts against the cluster and each
// other.
func readPrepared(env *Env, p *state.Progress) (*planfile.Lock, string, *planfile.Plan, error) {
	workdir := env.Options.Workdir
	lock, lockSHA, err := planfile.ReadLock(workdir)
	if err != nil {
		return nil, "", nil, fmt.Errorf("%w: %w (run plan and prepare first, with this work directory)", report.ErrPrecondition, err)
	}
	if err := checkPreparedLock(env, p, lock, lockSHA); err != nil {
		return nil, "", nil, err
	}
	plan, planSHA, err := planfile.ReadPlan(workdir)
	if err != nil {
		return nil, "", nil, fmt.Errorf("%w: %w", report.ErrPrecondition, err)
	}
	if lock.PlanSHA256 != "" && lock.PlanSHA256 != planSHA {
		return nil, "", nil, fmt.Errorf("%w: the plan in %s changed since plan wrote the lockfile: run plan again", report.ErrPrecondition, workdir)
	}
	for _, c := range lock.Charts() {
		if err := planfile.VerifyChart(workdir, c); err != nil {
			return nil, "", nil, fmt.Errorf("%w: %w (run prepare again to pull it)", report.ErrPrecondition, err)
		}
	}
	return lock, lockSHA, plan, nil
}

// checkPreparedLock refuses a lockfile of another cluster, or other than the one
// the migration started with.
func checkPreparedLock(env *Env, p *state.Progress, lock *planfile.Lock, lockSHA string) error {
	if lock.Cluster.UID != "" && lock.Cluster.UID != env.Cluster.UID {
		return fmt.Errorf("%w: the lockfile in %s is of the cluster with kube-system UID %s, not this one (%s)",
			report.ErrPrecondition, env.Options.Workdir, lock.Cluster.UID, env.Cluster.UID,
		)
	}
	if p != nil && p.LockSHA256 != "" && p.LockSHA256 != lockSHA {
		return fmt.Errorf("%w: the lockfile in %s isn't the one prepare used (sha256 %s, recorded %s)",
			report.ErrPrecondition, env.Options.Workdir, short(lockSHA), short(p.LockSHA256),
		)
	}
	return nil
}

// checkCurrent refuses to start when v1 changed since prepare recorded the
// ledger: a helm upgrade of a v1 release, a new release or DB namespace, a
// Percona cluster added or replaced. switch acts on the ledger's objects
// only, rollback reinstalls v1 from the revisions it records, and the
// operator gate counts the operators of the namespaces it lists.
func checkCurrent(ctx context.Context, env *Env) error {
	l, err := env.Steps().Ledger.Load(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w (run prepare first)", report.ErrPrecondition, err)
	}
	if err := ledger.CheckCurrent(ctx, env.Client, l); err != nil {
		return fmt.Errorf("%w: %w", report.ErrPrecondition, err)
	}
	return nil
}

// recheck assesses the installation again before switch starts: a
// database added or removed since plan, or a new blocker, refuses it.
func recheck(ctx context.Context, env *Env, plan *planfile.Plan) error {
	inv, err := inventory.Discover(ctx, env.Client, env.Options.Namespace, env.Options.Release)
	if err != nil {
		return err
	}
	a := assess.Assess(&assess.Input{Inventory: inv, ReleaseName: env.Options.Release, Ignore: env.IgnoreBlockers})
	if a.Blocked {
		return fmt.Errorf("%w: assess finds blockers now: %s (run assess for details)", report.ErrBlocked, strings.Join(blockers(a), ", "))
	}
	if err := env.RecordIgnored(ctx, state.PhaseSwitch, a.Ignored()); err != nil {
		return err
	}
	planned := make([]string, 0, len(plan.Databases))
	for _, db := range plan.Databases {
		planned = append(planned, db.Key())
	}
	live := make([]string, 0, len(inv.Databases))
	for _, db := range inv.Databases {
		live = append(live, db.Namespace+"/"+db.Name)
	}
	slices.Sort(planned)
	slices.Sort(live)
	if !slices.Equal(planned, live) {
		return fmt.Errorf("%w: the databases changed since plan (planned: %s; now: %s): run plan and prepare again",
			report.ErrBlocked, strings.Join(planned, ", "), strings.Join(live, ", "),
		)
	}
	return nil
}

// switchResult reads what switch did from the progress record and the
// ledger, for the report.
func switchResult(ctx context.Context, env *Env, sc *steps.Context) *SwitchResult {
	res := &SwitchResult{}
	if p, err := env.Progress.Load(ctx); err == nil {
		if ph := p.Phases[state.PhaseSwitch]; ph != nil {
			res.Steps = ph.Steps
		}
	}
	if l, err := sc.Ledger.Load(ctx); err == nil {
		if l.SwitchSnapshot != nil {
			res.Pods = len(l.SwitchSnapshot.Pods)
		}
		res.Releases = l.V2Releases
	}
	return res
}

// blockers returns the codes of a's blockers that aren't ignored.
func blockers(a *assess.Assessment) []string {
	var out []string
	add := func(fs []assess.Finding) {
		for _, f := range fs {
			if f.Severity == assess.Blocker && !f.Ignored && !slices.Contains(out, string(f.Code)) {
				out = append(out, string(f.Code))
			}
		}
	}
	add(a.Findings)
	for _, e := range a.Engines {
		add(e.Findings)
	}
	for _, d := range a.Databases {
		add(d.Findings)
	}
	slices.Sort(out)
	return out
}

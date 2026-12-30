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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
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
	acceptRestarts     []string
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
  14 verify             check the databases settle under the v2 operators, and no pod restarted

Until remove-v1-release starts, each run checks again that v1 is still what
prepare recorded, and assesses it again. Each run until freeze-v1 is done
records the database pods again: verify fails if switch replaced or
restarted one. If one restarted for another reason, such as an OOM kill or
a node drain, --accept-restarts=<namespace>/<pod> accepts it, by exact name.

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
			fs.StringSliceVar(&f.acceptRestarts, "accept-restarts", nil,
				"database pods, <namespace>/<pod>, that verify accepts replaced or restarted, when switch didn't cause it; "+
					"exact names, recorded for the next runs",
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
	accept, err := parseAcceptRestarts(f.acceptRestarts)
	if err != nil {
		return nil, err
	}
	if err := checkBeforeSwitch(ctx, env, p, lock, plan); err != nil {
		return nil, err
	}
	if err := env.Confirm("switch removes the v1 control plane and installs v2, where every user logs in once more;" +
		" the databases keep running, and rollback stays available until the first adoption"); err != nil {
		return nil, err
	}
	accepted, err := startSwitch(ctx, env, lockSHA, accept)
	if err != nil {
		return nil, err
	}

	sc := env.Steps()
	sc.Plan, sc.Lock = plan, lock
	runErr := env.Engine(sc).Run(ctx, state.PhaseSwitch, switchover.Steps(switchover.Options{
		SystemNamespace:    env.Options.Namespace,
		ProvidersNamespace: f.providersNamespace,
		InstallTimeout:     f.installTimeout,
		ReadyTimeout:       f.readyTimeout,
		AcceptedRestarts:   accepted,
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
	env.Printer.Printf("v2 signs sessions with a key of its own: every user, admin included, logs in once more, with their v1 password.")
	env.Printer.Printf("v2 keeps its accounts in the Secret %s/%s: v1's everestctl accounts still writes to %s until finalize, which v2 doesn't read.",
		env.Options.Namespace, names.V2(names.Accounts), names.V1(names.Accounts),
	)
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

// startSwitch records that switch runs, with the pods accepted, and has it
// record the database pods again if v1 still runs them. It returns every
// pod accepted, by this run or an earlier one.
func startSwitch(ctx context.Context, env *Env, lockSHA string, accept []string) ([]string, error) {
	p, err := env.Progress.Update(ctx, func(p *state.Progress) error {
		if p.LockSHA256 == "" {
			p.LockSHA256 = lockSHA
		}
		p.State = state.StateSwitching
		recordAcceptedRestarts(p, accept, *state.Now(env.app.now()))
		retakeSnapshot(p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	accepted := make([]string, 0, len(p.AcceptedRestarts))
	for _, a := range p.AcceptedRestarts {
		accepted = append(accepted, a.Pod)
	}
	return accepted, nil
}

// checkBeforeSwitch refuses to run switch on a v1 other than prepare
// recorded. Until remove-v1-release starts, v1's release and its databases
// are whole, so each run, a resumed one too, checks v1 is still what the
// ledger records, and assesses it again; from then on, what is left to
// check is that the databases are still those planned. Once switch started,
// the way back is rollback.
func checkBeforeSwitch(ctx context.Context, env *Env, p *state.Progress, lock *planfile.Lock, plan *planfile.Plan) error {
	started := stepStarted(p, ledger.StepSnapshot)
	again := func(err error) error {
		if err == nil || !started {
			return err
		}
		return fmt.Errorf("%w; switch started already: run rollback first", err)
	}
	if stepStarted(p, ledger.StepRemoveV1Release) {
		return again(databasesUnchanged(ctx, env, lock, plan))
	}
	if err := again(checkCurrent(ctx, env)); err != nil {
		return err
	}
	if err := again(switchover.CheckPlannedOwners(ctx, env.Client, plan)); err != nil {
		return err
	}
	if err := again(recheck(ctx, env, plan, stepStarted(p, ledger.StepFreezeV1))); err != nil {
		return err
	}
	broken, err := switchover.BrokenAPI(ctx, env.Client, env.REST)
	switch {
	case err != nil:
		// Only a warning: switch checks the API again as it runs.
		env.Printer.Printf("Warning: couldn't check the cluster's API: %v", err)
	case !broken.Empty():
		env.Printer.Printf("Warning: part of the cluster's API is broken: %s. switch leaves it so, and fails only on what "+
			"breaks while it runs; fix it first if you can.", broken,
		)
	}
	return nil
}

// stepStarted reports whether switch's step id ever started.
func stepStarted(p *state.Progress, id string) bool {
	ph := p.Phases[state.PhaseSwitch]
	if ph == nil {
		return false
	}
	return slices.ContainsFunc(ph.Steps, func(s state.StepProgress) bool {
		return s.ID == id && s.State != "" && s.State != state.StepPending
	})
}

// databasesUnchanged checks the DB namespaces hold the databases the plan
// converts, and no other: switch has no v1 release to assess any more, but
// the DatabaseClusters stay until finalize.
func databasesUnchanged(ctx context.Context, env *Env, lock *planfile.Lock, plan *planfile.Plan) error {
	gvk := schema.GroupVersionKind{Group: ledger.V1Group, Version: "v1alpha1", Kind: "DatabaseCluster"}
	live := []string{}
	for _, ns := range lock.V1.DBNamespaces {
		items, err := kube.List(ctx, env.Client, gvk, ns)
		if err != nil {
			return fmt.Errorf("list the databases of %s: %w", ns, err)
		}
		for _, u := range items {
			live = append(live, u.GetNamespace()+"/"+u.GetName())
		}
	}
	planned := make([]string, 0, len(plan.Databases))
	for _, db := range plan.Databases {
		planned = append(planned, db.Key())
	}
	slices.Sort(planned)
	slices.Sort(live)
	if !slices.Equal(planned, live) {
		return fmt.Errorf("%w: the databases changed since plan (planned: %s; now: %s)",
			report.ErrPrecondition, strings.Join(planned, ", "), strings.Join(live, ", "),
		)
	}
	return nil
}

// parseAcceptRestarts checks each pod of --accept-restarts is an exact
// namespace/name: accepting a disturbed pod by pattern could hide one
// switch disturbed.
func parseAcceptRestarts(pods []string) ([]string, error) {
	out := make([]string, 0, len(pods))
	for _, p := range pods {
		ns, name, ok := strings.Cut(strings.TrimSpace(p), "/")
		if !ok || len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
			return nil, fmt.Errorf("%w: --accept-restarts=%s: give each pod as <namespace>/<pod>, by its exact name", report.ErrPrecondition, p)
		}
		out = append(out, ns+"/"+name)
	}
	return out, nil
}

// recordAcceptedRestarts records the pods accepted, once each.
func recordAcceptedRestarts(p *state.Progress, pods []string, at metav1.Time) {
	for _, pod := range pods {
		if !slices.ContainsFunc(p.AcceptedRestarts, func(a state.AcceptedRestart) bool { return a.Pod == pod }) {
			p.AcceptedRestarts = append(p.AcceptedRestarts, state.AcceptedRestart{Pod: pod, At: at, Host: state.Host()})
		}
	}
}

// retakeSnapshot has switch record the database pods again, until
// freeze-v1 is done: until then, v1 runs the databases, and a pod that
// restarted since an earlier run did so under v1.
func retakeSnapshot(p *state.Progress) {
	ph := p.Phases[state.PhaseSwitch]
	if ph == nil || switchStepDone(ph, ledger.StepFreezeV1) {
		return
	}
	for i := range ph.Steps {
		if ph.Steps[i].ID == ledger.StepSnapshot && ph.Steps[i].State == state.StepDone {
			ph.Steps[i].State = state.StepPending
		}
	}
}

// switchStepDone reports whether switch's step id is done.
func switchStepDone(ph *state.PhaseProgress, id string) bool {
	return slices.ContainsFunc(ph.Steps, func(s state.StepProgress) bool { return s.ID == id && s.State == state.StepDone })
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
func recheck(ctx context.Context, env *Env, plan *planfile.Plan, frozen bool) error {
	inv, err := inventory.Discover(ctx, env.Client, env.Options.Namespace, env.Options.Release)
	if err != nil {
		return err
	}
	a := assess.Assess(&assess.Input{Inventory: inv, ReleaseName: env.Options.Release, Ignore: env.IgnoreBlockers})
	if found := blockers(a, frozen); len(found) > 0 {
		return fmt.Errorf("%w: assess finds blockers now: %s (run assess for details)", report.ErrBlocked, strings.Join(found, ", "))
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
// frozenStatus are the blockers that come from what an operator reports:
// once freeze-v1 has started, no v1 operator runs to update it, so what
// they say is what they said at the freeze, or that the operators are
// gone. A resume doesn't refuse on them.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var frozenStatus = []assess.Code{
	assess.NotReady, assess.BackupInProgress, assess.RestoreInProgress, assess.DataImportInProgress,
	assess.OperatorNotReady, assess.OperatorNotFound, assess.OperatorUpgradeInProgress, assess.NoRecentBackup,
}

// blockers returns the codes of the blockers of a that aren't ignored, but
// those of frozenStatus when frozen.
func blockers(a *assess.Assessment, frozen bool) []string {
	var out []string
	add := func(fs []assess.Finding) {
		for _, f := range fs {
			if frozen && slices.Contains(frozenStatus, f.Code) {
				continue
			}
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

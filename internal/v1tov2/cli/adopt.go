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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/adopt"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// adoptOptions are the flags of adopt.
type adoptOptions struct {
	all             bool
	continueOnError bool
	timeout         time.Duration
	backupTimeout   time.Duration
}

func adoptPhase() phase {
	o := &adoptOptions{}
	return phase{
		name:  "adopt",
		use:   "adopt [<namespace>/<name>...]",
		short: "Hand each database over to its v2 provider",
		long: `adopt creates the v2 Instance of each database given, or of every database
with --all, waits for its provider to take over the existing Percona
cluster, and checks that the cluster, its volumes and its credentials were
kept. Then it takes a backup of the database under v2. First, it converts
each v1 backup of the database that succeeded to a v2 Backup of the same
data, so that it is listed and restorable; nothing else in the storage is
brought over.

Before adopting any database, it submits every Instance to admission as a
dry run, so that a provider refuses a conversion before anything changes.
It adopts the databases one by one, smallest first, and stops at the
first that fails unless --continue-on-error is given. Even then it stops
at a failed verification, which a person must look at first.

Adoption rolls the pods of each database once, as the providers add labels
and settings to them: a brief outage for a database with one replica. Once
a database is adopted, rollback to v1 is no longer available: adopt asks to
type the name of the kubeconfig context first, unless --yes is given.`,
		args:     cobra.ArbitraryArgs,
		mutating: true,
		flags: func(fs *pflag.FlagSet) {
			fs.BoolVar(&o.all, "all", false, "adopt every database of the plan")
			fs.BoolVar(&o.continueOnError, "continue-on-error", false,
				"adopt the next database when one fails in a way that is safe to run again, instead of stopping",
			)
			fs.DurationVar(&o.timeout, "adopt-timeout", adopt.DefaultTimeout,
				"how long to wait for the provider to take each database over",
			)
			fs.DurationVar(&o.backupTimeout, "backup-timeout", adopt.DefaultBackupTimeout,
				"how long to wait for each backup, and each v1 backup converted to succeed",
			)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return runAdopt(ctx, env, o)
		},
	}
}

// AdoptResult is the payload of adopt's report.
type AdoptResult struct {
	Databases []adopt.Result `json:"databases"`
	// NotAttempted are the databases adopt didn't get to, after a failure.
	NotAttempted []string `json:"notAttempted,omitempty"`
	Next         string   `json:"next,omitempty"`
}

func runAdopt(ctx context.Context, env *Env, o *adoptOptions) (any, error) {
	p, err := env.Begin(ctx, state.PhaseAdopt, false)
	if err != nil {
		return nil, err
	}
	plan, lock, lockSHA, err := readPlan(env.Options.Workdir, p)
	if err != nil {
		return nil, err
	}
	all, err := adopt.Databases(plan)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", report.ErrPrecondition, err)
	}
	dbs, err := selectDatabases(all, env.Args, o.all)
	if err != nil {
		return nil, err
	}
	if err := env.Header(ctx, lock, lockSHA); err != nil {
		return nil, err
	}
	sc := env.Steps()
	sc.Plan, sc.Lock = plan, lock
	eng := env.Engine(sc)

	todo := slices.DeleteFunc(slices.Clone(dbs), func(d *adopt.Database) bool { return p.PhaseDone(d.Scope()) })
	res := &AdoptResult{Databases: []adopt.Result{}}
	if len(todo) == 0 {
		env.Printer.Printf("Every database given is adopted already.")
		res.Next = nextAfterAdopt(p, all)
		return res, nil
	}
	if err := eng.Run(ctx, state.PhaseAdopt, []steps.Step{adopt.AdmissionStep(todo, p.MigrationID)}); err != nil {
		return res, err
	}
	if fresh := freshDatabases(p, todo); len(fresh) > 0 {
		writeImpact(env.Printer, fresh)
		if err := env.Confirm(fmt.Sprintf("Adopting %s restarts their pods, and rollback to v1 is no longer available once one is adopted",
			plural(len(fresh), "database"),
		)); err != nil {
			return res, err
		}
	}

	opts := adopt.Options{
		MigrationID:     p.MigrationID,
		SystemNamespace: env.Options.Namespace,
		Timeout:         o.timeout,
		BackupTimeout:   o.backupTimeout,
	}
	errs := adoptEach(ctx, eng, todo, opts, o.continueOnError, res)
	if p, err = env.Progress.Load(ctx); err == nil {
		res.Next = nextAfterAdopt(p, all)
	}
	if len(errs) > 0 {
		return res, errors.Join(errs...)
	}
	env.Printer.Printf("Next: %s", res.Next)
	return res, nil
}

// adoptEach adopts the databases todo in order, and stops at the first
// failure. With continueOnError, it goes on past the failures that are
// safe to run again, but still stops at one that isn't, such as a failed
// verification: a person must look before anything else runs. It records
// what it did in res.
func adoptEach(ctx context.Context, eng *steps.Engine, todo []*adopt.Database, opts adopt.Options, continueOnError bool, res *AdoptResult) []error {
	var errs []error
	for i, d := range todo {
		r := adopt.Result{Database: d.Key()}
		err := eng.Run(ctx, d.Scope(), adopt.Steps(d, opts, &r))
		if err != nil {
			r.Error = err.Error()
			errs = append(errs, err)
		}
		res.Databases = append(res.Databases, r)
		if err != nil && (!continueOnError || !safeToGoOn(ctx, err)) {
			for _, rest := range todo[i+1:] {
				res.NotAttempted = append(res.NotAttempted, rest.Key())
			}
			break
		}
	}
	return errs
}

// safeToGoOn reports whether adopt may go on to the next database after
// the failure err: the failure is safe to run again, and isn't a failed
// verification.
func safeToGoOn(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, report.ErrVerification) {
		return false
	}
	f := report.FailureOf(err)
	return f == nil || f.RerunSafe
}

// readPlan reads the plan and the lockfile of workdir, and refuses them
// when they aren't those the migration, p, was prepared with.
func readPlan(workdir string, p *state.Progress) (*planfile.Plan, *planfile.Lock, string, error) {
	lock, lockSHA, err := planfile.ReadLock(workdir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, "", fmt.Errorf("%w: no %s in %s: pass the --workdir plan and prepare ran with",
			report.ErrPrecondition, planfile.LockFile, workdir,
		)
	}
	if err != nil {
		return nil, nil, "", err
	}
	if p != nil && p.LockSHA256 != "" && p.LockSHA256 != lockSHA {
		return nil, nil, "", fmt.Errorf("%w: %s changed since prepare (sha256 %s, prepared with %s)",
			report.ErrPrecondition, planfile.LockFile, short(lockSHA), short(p.LockSHA256),
		)
	}
	plan, planSHA, err := planfile.ReadPlan(workdir)
	if err != nil {
		return nil, nil, "", fmt.Errorf("%w: %w", report.ErrPrecondition, err)
	}
	if lock.PlanSHA256 != "" && lock.PlanSHA256 != planSHA {
		return nil, nil, "", fmt.Errorf("%w: the plan directory changed since plan wrote it (sha256 %s, %s says %s)",
			report.ErrPrecondition, short(planSHA), planfile.LockFile, short(lock.PlanSHA256),
		)
	}
	return plan, lock, lockSHA, nil
}

// selectDatabases returns the databases of all that args name, as
// <namespace>/<name>, or all of them with --all.
func selectDatabases(all []*adopt.Database, args []string, every bool) ([]*adopt.Database, error) {
	switch {
	case every && len(args) > 0:
		return nil, fmt.Errorf("%w: name databases, or pass --all, not both", report.ErrPrecondition)
	case every:
		return all, nil
	case len(args) == 0:
		return nil, fmt.Errorf("%w: name the databases to adopt, as <namespace>/<name>, or pass --all", report.ErrPrecondition)
	}
	var out []*adopt.Database
	var unknown []string
	for _, d := range all {
		if slices.Contains(args, d.Key()) {
			out = append(out, d)
		}
	}
	for _, a := range args {
		if !slices.ContainsFunc(all, func(d *adopt.Database) bool { return d.Key() == a }) {
			unknown = append(unknown, a)
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("%w: not databases of the plan: %s (as <namespace>/<name>)", report.ErrPrecondition, strings.Join(unknown, ", "))
	}
	return out, nil
}

// freshDatabases returns the databases of dbs whose adoption hasn't
// reached the creation of their Instance: adopting them is the point of
// no return.
func freshDatabases(p *state.Progress, dbs []*adopt.Database) []*adopt.Database {
	past := make(map[string]bool)
	if p != nil {
		for _, k := range p.PastPointOfNoReturn() {
			past[k] = true
		}
	}
	var out []*adopt.Database
	for _, d := range dbs {
		if !past[d.Key()] {
			out = append(out, d)
		}
	}
	return out
}

// writeImpact writes, for each database, the pods its adoption rolls and
// why.
func writeImpact(pr *steps.Printer, dbs []*adopt.Database) {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DATABASE\tENGINE\tREPLICAS\tPODS THAT ROLL\tWHY")
	for _, d := range dbs {
		r := d.Plan.Restarts
		why := strings.Join(r.Reasons, "; ")
		if r.SingleReplica {
			why = strings.TrimPrefix(why+"; single replica: brief outage", "; ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\n", d.Key(), d.Plan.Engine, r.Replicas, r.Pods, why)
	}
	_ = tw.Flush()
	for line := range strings.SplitSeq(strings.TrimRight(buf.String(), "\n"), "\n") {
		pr.Printf("%s", line)
	}
	for _, d := range dbs {
		if p := d.Plan.PITR; p != nil {
			pr.Printf("%s: point-in-time recovery reaches no point before the handover, and none %s. %s",
				d.Key(), p.Window(), gapRestore(d.Plan.Engine),
			)
		}
	}
}

// nextAfterAdopt says what to run once adopt has run, given the
// databases of the plan.
func nextAfterAdopt(p *state.Progress, all []*adopt.Database) string {
	for _, d := range all {
		if dp := p.Database(d.Plan.Namespace, d.Plan.Name); dp == nil || dp.State != state.DBAdopted {
			return steps.Tool + " adopt --all"
		}
	}
	return steps.Tool + " finalize"
}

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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/prepare"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// prepareOptions are the flags of prepare.
type prepareOptions struct {
	maxBackupAge  time.Duration
	takeBackups   bool
	backupTimeout time.Duration
}

// PrepareResult is the payload of prepare's report.
type PrepareResult struct {
	MigrationID string                   `json:"migrationId"`
	Backups     []prepare.BackupCheck    `json:"backups"`
	Charts      []planfile.ChartLock     `json:"charts"`
	Export      state.BlobRef            `json:"export"`
	Ledger      state.BlobRef            `json:"ledger"`
	Ignored     []assess.Code            `json:"ignored,omitempty"`
	Steps       []state.StepProgress     `json:"steps,omitempty"`
	State       state.MigrationState     `json:"state"`
	Workdir     string                   `json:"workdir"`
	Lock        string                   `json:"lockSha256"`
	Databases   []state.DatabaseProgress `json:"databases"`
}

func preparePhase() phase {
	o := &prepareOptions{}
	return phase{
		name:  "prepare",
		short: "Export the v1 state the upgrade and a rollback need",
		long: `prepare checks that nothing blocks the upgrade and that each database has a
recent backup, then exports the v1 state to the cluster and the work
directory: what switch carries over to v2, and what a rollback restores.
It changes nothing v1 runs on.

It needs the plan and lock.json of plan in the work directory, and:
  - checks the cluster against them: the same cluster and databases, and
    nothing new blocking the upgrade;
  - checks that each database has a successful backup newer than
    --max-backup-age, or with --take-backups takes one through v1 and waits
    for it. A database without a storage to back up to blocks
    (NoRecentBackup), unless --ignore-blocker=NoRecentBackup;
  - pulls the charts lock.json pins into charts/, checking their digests,
    so that switch fetches none;
  - records the v1 objects the migration acts on, by UID, in the cluster
    and in ledger.json;
  - exports the v1 Helm releases, platform Secrets and ConfigMaps,
    namespaces, and v1, Percona and OLM objects, Secrets included, to
    export/, and keeps a copy in Secrets openeverest-v1-to-v2-export-* of the
    system namespace.

The work directory and the export hold credentials. Running prepare again
completes an interrupted run and redoes nothing done; once plan runs
again, it starts over. It can't run once switch has started.`,
		mutating: true,
		flags: func(fs *pflag.FlagSet) {
			fs.DurationVar(&o.maxBackupAge, "max-backup-age", prepare.DefaultMaxBackupAge,
				"how old the latest successful backup of each database may be",
			)
			fs.BoolVar(&o.takeBackups, "take-backups", false,
				"take a backup of each database whose latest one is older than --max-backup-age, and wait for it",
			)
			fs.DurationVar(&o.backupTimeout, "backup-timeout", prepare.DefaultBackupTimeout,
				"how long to wait for the backups --take-backups takes",
			)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return runPrepare(ctx, env, o)
		},
	}
}

// prepareInput is what prepare reads before it changes anything.
type prepareInput struct {
	lock     *planfile.Lock
	lockSHA  string
	plan     *planfile.Plan
	inv      *inventory.Inventory
	releases *helmx.V1Releases
}

// readPrepareInput reads the lockfile and plan of the work directory, and
// checks the cluster against them, and its backups.
func readPrepareInput(ctx context.Context, env *Env, o *prepareOptions, before *state.Progress) (*prepareInput, error) {
	opts := env.Options
	in := &prepareInput{}
	var err error
	in.lock, in.lockSHA, err = planfile.ReadLock(opts.Workdir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s has no lockfile: run plan first", report.ErrPrecondition, opts.Workdir)
	}
	if err != nil {
		return nil, err
	}
	pl, planSHA, err := planfile.ReadPlan(opts.Workdir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w; run plan again", report.ErrPrecondition, err)
	}
	in.plan = pl
	if err := checkLock(env, in.lock, planSHA); err != nil {
		return nil, err
	}
	if in.inv, err = inventory.Discover(ctx, env.Client, opts.Namespace, opts.Release); err != nil {
		return nil, err
	}
	cont := continued(before, in.lockSHA)
	var id string
	if cont != nil {
		id = cont.MigrationID
	}
	taken, err := prepare.TakenBackups(ctx, env.Client, in.inv.DBNamespaces, id)
	if err != nil {
		return nil, err
	}
	if err := checkSamePlan(ctx, env, withoutBackups(in.inv, taken), pl); err != nil {
		return nil, err
	}
	// Once check-backups is done, the backups were recent enough then:
	// a re-run doesn't ask again.
	if !stepDone(cont, prepare.StepCheckBackups) {
		checks, err := prepare.CheckBackups(ctx, env.Client, in.inv, pl, o.maxBackupAge, env.app.now())
		if err != nil {
			return nil, err
		}
		if err := checkBackupsBlock(env, o, checks); err != nil {
			return nil, err
		}
	}
	in.releases, err = helmx.DiscoverV1Releases(ctx, env.Client, opts.Namespace, opts.Release, in.inv.DBNamespaces)
	return in, err
}

// continued returns the progress of the migration a run of prepare
// continues, nil when it starts one: there is none, it was rolled back,
// or the lockfile changed.
func continued(before *state.Progress, lockSHA string) *state.Progress {
	if before == nil || before.MigrationID == "" || before.State == state.StateRolledBack || before.LockSHA256 != lockSHA {
		return nil
	}
	return before
}

// stepDone reports whether the step id of prepare is done in p, nil for
// none.
func stepDone(p *state.Progress, id string) bool {
	if p == nil || p.Phases[state.PhasePrepare] == nil {
		return false
	}
	return slices.ContainsFunc(p.Phases[state.PhasePrepare].Steps, func(s state.StepProgress) bool {
		return s.ID == id && s.State == state.StepDone
	})
}

// withoutBackups returns inv without the backups taken that v1 is still
// taking: the backups prepare took in this migration, which it waits for
// rather than blocking on them.
func withoutBackups(inv *inventory.Inventory, taken map[string]bool) *inventory.Inventory {
	if len(taken) == 0 {
		return inv
	}
	out := *inv
	out.Backups = slices.DeleteFunc(slices.Clone(inv.Backups), func(b inventory.DatabaseClusterBackup) bool {
		return taken[b.Key()] && b.InProgress()
	})
	return &out
}

func runPrepare(ctx context.Context, env *Env, o *prepareOptions) (any, error) {
	opts := env.Options
	before, err := env.Begin(ctx, state.PhasePrepare, false)
	if err != nil {
		return nil, err
	}
	in, err := readPrepareInput(ctx, env, o, before)
	if err != nil {
		return nil, err
	}
	lock, lockSHA, inv, releases := in.lock, in.lockSHA, in.inv, in.releases
	if err := env.Header(ctx, lock, lockSHA); err != nil {
		return nil, err
	}
	progress, err := startPrepare(ctx, env, before, lockSHA, in.plan.Databases)
	if err != nil {
		return nil, err
	}
	if err := env.RecordIgnored(ctx, state.PhasePrepare, env.IgnoreBlockers); err != nil {
		return nil, err
	}

	popts := &prepare.Options{
		MigrationID: progress.MigrationID, Cluster: env.Cluster, SystemNamespace: opts.Namespace, Inventory: inv,
		Releases: releases, MaxBackupAge: o.maxBackupAge, TakeBackups: o.takeBackups, BackupTimeout: o.backupTimeout,
		Pull: env.app.pull, Blobs: state.NewBlobStore(env.Client, opts.Namespace), Now: env.app.now,
	}
	sc := env.Steps()
	sc.Plan, sc.Lock = in.plan, lock
	runErr := env.Engine(sc).Run(ctx, state.PhasePrepare, prepare.Steps(popts))
	if runErr == nil {
		if progress, err = env.Progress.Update(ctx, func(p *state.Progress) error {
			p.State = state.StatePrepared
			return nil
		}); err != nil {
			return nil, err
		}
		env.Printer.Printf("Prepared. The work directory %s holds credentials and is your rollback material; a copy is in the "+
			"cluster (Secrets %s-%s-*). Don't change v1 before switch: if it changes, run plan and prepare again. Next: %s switch",
			opts.Workdir, state.ManagedBy, state.ExportBlob, Name,
		)
	} else if p, err := env.Progress.Load(ctx); err == nil {
		progress = p
	}
	res := &PrepareResult{
		MigrationID: progress.MigrationID, Backups: popts.Backups, Charts: lock.Charts(), Export: progress.Export,
		Ledger: progress.Ledger, Ignored: env.IgnoreBlockers, State: progress.State, Workdir: opts.Workdir, Lock: lockSHA,
		Databases: progress.Databases,
	}
	if ph := progress.Phases[state.PhasePrepare]; ph != nil {
		res.Steps = ph.Steps
	}
	if opts.JSON {
		if err := writeJSON(env.Out, res); err != nil {
			return res, errors.Join(runErr, err)
		}
	}
	return res, runErr
}

// checkLock refuses a lockfile or plan of another cluster, or a plan
// changed since plan wrote it.
func checkLock(env *Env, lock *planfile.Lock, planSHA string) error {
	if lock.Cluster.UID != env.Cluster.UID || lock.Cluster.Namespace != env.Cluster.Namespace {
		return fmt.Errorf("%w: the lockfile of %s is of the cluster with kube-system UID %s and namespace %s, not this one; "+
			"use the work directory of this cluster, or run plan", report.ErrPrecondition, env.Options.Workdir,
			lock.Cluster.UID, lock.Cluster.Namespace,
		)
	}
	if lock.PlanSHA256 != planSHA {
		return fmt.Errorf("%w: %s changed since plan wrote it; run plan again", report.ErrPrecondition,
			filepath.Join(env.Options.Workdir, planfile.PlanDir),
		)
	}
	return nil
}

// checkSamePlan refuses to prepare when the databases aren't those of the
// plan, or something new blocks the upgrade.
func checkSamePlan(ctx context.Context, env *Env, inv *inventory.Inventory, pl *planfile.Plan) error {
	planned := make([]string, 0, len(pl.Databases))
	for _, d := range pl.Databases {
		planned = append(planned, d.Key())
	}
	live := make([]string, 0, len(inv.Databases))
	for i := range inv.Databases {
		live = append(live, inv.Databases[i].Key())
	}
	slices.Sort(planned)
	slices.Sort(live)
	if !slices.Equal(planned, live) {
		var added, removed []string
		for _, k := range live {
			if !slices.Contains(planned, k) {
				added = append(added, k)
			}
		}
		for _, k := range planned {
			if !slices.Contains(live, k) {
				removed = append(removed, k)
			}
		}
		return fmt.Errorf("%w: the databases changed since plan (added: %s; removed: %s); run plan again",
			report.ErrBlocked, listOrNone(added), listOrNone(removed),
		)
	}
	a := assess.Assess(env.assessInput(ctx, env.Client, inv, nil))
	if a.Blocked {
		if !env.Options.JSON {
			if err := a.WriteTable(env.Out); err != nil {
				return err
			}
		}
		return fmt.Errorf("%w (%s)", report.ErrBlocked, a.Counts())
	}
	return nil
}

func listOrNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

// checkBackupsBlock refuses, before anything is written, databases without
// a recent backup that prepare won't take, unless NoRecentBackup is
// ignored.
func checkBackupsBlock(env *Env, o *prepareOptions, checks []prepare.BackupCheck) error {
	if slices.Contains(env.IgnoreBlockers, assess.NoRecentBackup) {
		return nil
	}
	var missing []string
	for _, c := range checks {
		if c.Recent || (o.takeBackups && c.Storage != "") {
			continue
		}
		why := "no storage to take one to: " + c.NoStorage
		if c.Storage != "" {
			why = "pass --take-backups to take one to " + c.Storage
		}
		missing = append(missing, fmt.Sprintf("%s (%s)", c.Key(), why))
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s: no successful backup newer than %s: %s. Take one in v1, or pass "+
		"--ignore-blocker=%s to upgrade without one", report.ErrBlocked, assess.NoRecentBackup, o.maxBackupAge,
		strings.Join(missing, "; "), assess.NoRecentBackup,
	)
}

// startPrepare starts the migration's progress record, or a new migration
// after a rollback, and starts prepare over when the lockfile changed
// since it last ran. The record holds the lockfile's hash, which adopt
// checks, and every planned database, in v1 until adopt moves it.
func startPrepare(ctx context.Context, env *Env, before *state.Progress, lockSHA string, planned []planfile.DatabasePlan,
) (*state.Progress, error) {
	now := env.app.now()
	if before != nil && before.MigrationID != "" && before.State != state.StateRolledBack {
		env.Printer.Printf("Resuming migration %s.", before.MigrationID)
	}
	return env.Progress.Update(ctx, func(p *state.Progress) error {
		fresh := p.MigrationID == "" || p.State == state.StateRolledBack
		if fresh {
			id, err := newMigrationID()
			if err != nil {
				return err
			}
			if p.MigrationID != "" {
				p.Record(state.Event{
					At: *state.Now(now), Host: state.Host(), Phase: state.PhasePrepare,
					Result: "new migration " + id + " after the rollback of " + p.MigrationID,
				})
			}
			p.MigrationID, p.State = id, ""
			p.Phases = nil
		}
		if !fresh && p.LockSHA256 != "" && p.LockSHA256 != lockSHA {
			delete(p.Phases, state.PhasePrepare)
			p.State = ""
			p.Record(state.Event{
				At: *state.Now(now), Host: state.Host(), Phase: state.PhasePrepare,
				Result: "the plan changed: prepare starts over",
			})
		}
		p.Cluster, p.Tool, p.LockSHA256 = env.Cluster, toolVersion(), lockSHA
		dbs := make([]state.DatabaseProgress, 0, len(planned))
		for _, db := range planned {
			d := state.DatabaseProgress{Namespace: db.Namespace, Name: db.Name, Engine: db.Engine, State: state.DBv1}
			if old := p.Database(db.Namespace, db.Name); old != nil && !fresh {
				d = *old
			}
			dbs = append(dbs, d)
		}
		p.Databases = dbs
		return nil
	})
}

func newMigrationID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make the migration ID: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// pullChart fetches the chart c of the lockfile into the work directory,
// where prepare checks its digest: from its OCI repository, by the
// manifest digest plan recorded, for the core chart as for the
// extensions. A pull whose manifest has another digest fails.
func pullChart(ctx context.Context, workdir string, c planfile.ChartLock) error {
	if path, ok := strings.CutPrefix(c.Chart, "file://"); ok {
		return fmt.Errorf("the chart of --core-chart, %s, is missing from %s, or changed: run plan again with --core-chart", path,
			filepath.Join(workdir, planfile.ChartsDir),
		)
	}
	oci, err := newOCICharts(workdir)
	if err != nil {
		return err
	}
	return pullOCIChart(ctx, oci, workdir, c)
}

// pullOCIChart pulls the chart c of the lockfile with oci, whose CacheDir
// is the work directory's charts.
func pullOCIChart(ctx context.Context, oci *providers.OCICharts, workdir string, c planfile.ChartLock) error {
	if c.Extension != "" {
		_, err := oci.Chart(ctx, c.Chart, c.Version, c.IndexDigest)
		return err
	}
	data, _, err := oci.Pull(ctx, c.Chart, c.Version, c.IndexDigest)
	if errors.Is(err, providers.ErrDigest) {
		return fmt.Errorf("%w: %w", planfile.ErrChartDigest, err)
	}
	if err != nil {
		return err
	}
	return state.WriteFile(c.Path(workdir), data)
}

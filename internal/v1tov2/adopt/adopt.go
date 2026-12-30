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

// Package adopt hands each database over to its v2 provider: it creates the
// database's Instance, makes the Instance the controller of the Percona
// custom resource v1 rendered, waits for the provider to take the cluster
// over, and checks that the cluster, its volumes and its credentials were
// kept. Then it backs the database up under v2. Before all that, it
// converts each v1 backup of the database that succeeded to a v2 Backup.
//
// Creating the Instance is the point of no return: once a database's
// Instance exists, rollback to v1 is no longer available.
package adopt

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Step IDs, in each database's scope adopt/<namespace>/<name>.
const (
	StepCopySecrets    = "copy-secrets"
	StepSnapshot       = "snapshot"
	StepCreateInstance = state.CreateInstanceStep
	StepHandover       = "handover"
	StepWaitReady      = "wait-ready"
	StepVerify         = "verify"
	StepBackup         = "backup"
	StepConvertBackups = "convert-backups"
	StepUnmarkBackups  = "unmark-operator-backups"
	// StepAdmission is the step of the scope adopt that checks every
	// database's Instance before any is adopted.
	StepAdmission = "admission-dry-run"
)

// Defaults of Options.
const (
	DefaultTimeout            = 20 * time.Minute
	DefaultBackupTimeout      = 60 * time.Minute
	DefaultPoll               = 5 * time.Second
	DefaultStablePolls        = 5
	DefaultNotControlledGrace = 90 * time.Second
	DefaultConnectionTimeout  = 2 * time.Minute
	DefaultIdleGrace          = 2 * time.Minute
)

// Options are how adopt runs.
type Options struct {
	// MigrationID marks the objects adopt creates.
	MigrationID string
	// SystemNamespace is where the snapshots are kept.
	SystemNamespace string
	// Timeout bounds the wait for the provider to take a database over,
	// --adopt-timeout.
	Timeout time.Duration
	// BackupTimeout bounds the wait for each backup, and for the backups
	// converted to each storage, --backup-timeout.
	BackupTimeout time.Duration
	// Poll is the interval of the waits.
	Poll time.Duration
	// StablePolls is how many polls in a row the database must be ready.
	StablePolls int
	// NotControlledGrace is how long the Instance may report that it
	// doesn't control an object it applies before adopt fails.
	NotControlledGrace time.Duration
	// ConnectionTimeout bounds the wait for the Instance's connection
	// details.
	ConnectionTimeout time.Duration
	// IdleGrace bounds the wait for the point-in-time recovery window of
	// the storage whose operator takes v2's first full backup on its own,
	// after the Instance is ready. A window that hasn't opened by then
	// doesn't fail adopt, which notes it instead: it opens with the first
	// transaction committed after the backup, which an idle database
	// doesn't make.
	IdleGrace time.Duration
}

func (o Options) withDefaults() Options {
	o.Timeout = cmp.Or(o.Timeout, DefaultTimeout)
	o.BackupTimeout = cmp.Or(o.BackupTimeout, DefaultBackupTimeout)
	o.Poll = cmp.Or(o.Poll, DefaultPoll)
	o.StablePolls = cmp.Or(o.StablePolls, DefaultStablePolls)
	o.NotControlledGrace = cmp.Or(o.NotControlledGrace, DefaultNotControlledGrace)
	o.ConnectionTimeout = cmp.Or(o.ConnectionTimeout, DefaultConnectionTimeout)
	o.IdleGrace = cmp.Or(o.IdleGrace, DefaultIdleGrace)
	return o
}

// Database is a database of the plan, with its Instance and the Secrets
// adopt copies for it.
type Database struct {
	Plan     planfile.DatabasePlan
	Instance *unstructured.Unstructured
	Copies   []planfile.SecretCopy
}

// Key returns namespace/name.
func (d *Database) Key() string { return d.Plan.Key() }

// Engine returns the database's engine.
func (d *Database) Engine() inventory.Engine { return inventory.Engine(d.Plan.Engine) }

// Scope returns the scope of the database's steps.
func (d *Database) Scope() string { return state.AdoptScope(d.Plan.Namespace, d.Plan.Name) }

// Databases returns the databases of p, smallest first: those whose
// adoption replaces the fewest pods, then by name.
func Databases(p *planfile.Plan) ([]*Database, error) {
	instances := make(map[string]*unstructured.Unstructured, len(p.Instances))
	for _, in := range p.Instances {
		instances[in.GetNamespace()+"/"+in.GetName()] = in
	}
	dbs := make([]*Database, 0, len(p.Databases))
	for _, dp := range p.Databases {
		in, ok := instances[dp.Key()]
		if !ok {
			return nil, fmt.Errorf("the plan has no Instance for %s: run plan again", dp.Key())
		}
		dbs = append(dbs, &Database{Plan: dp, Instance: in, Copies: dp.SecretCopies})
	}
	slices.SortStableFunc(dbs, func(a, b *Database) int {
		return cmp.Or(cmp.Compare(a.Plan.Restarts.Pods, b.Plan.Restarts.Pods), cmp.Compare(a.Key(), b.Key()))
	})
	return dbs, nil
}

// Result is what adopting a database did, for the report.
type Result struct {
	Database string        `json:"database"`
	State    state.DBState `json:"state"`
	// ReplacedPods are the pods the adoption replaced.
	ReplacedPods []string `json:"replacedPods,omitempty"`
	// RestartedPods are the pods whose containers restarted.
	RestartedPods []string `json:"restartedPods,omitempty"`
	// Backups are the backups taken after the adoption.
	Backups []string `json:"backups,omitempty"`
	// HandoverAt is when adopt handed the cluster over to the Instance,
	// and FirstV2BackupAt when v2's first full backup of it completed: v2
	// recovers to no point in time between the two, nor before.
	HandoverAt      *metav1.Time `json:"handoverAt,omitempty"`
	FirstV2BackupAt *metav1.Time `json:"firstV2BackupAt,omitempty"`
	// V1Backups are the conversions of v1's backups, by storage.
	V1Backups []ConvertResult `json:"v1Backups,omitempty"`
	Notes     []string        `json:"notes,omitempty"`
	Error     string          `json:"error,omitempty"`
}

// ConvertResult is the conversion of the v1 backups of a database in a
// storage.
type ConvertResult struct {
	Storage string `json:"storage"`
	// Succeeded is how many v1 backups of the database in the storage
	// succeeded, and Converted the Backups adopt converted them to.
	Succeeded int      `json:"succeeded"`
	Converted []string `json:"converted,omitempty"`
}

func (r *Result) notef(format string, args ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(format, args...))
}

// Steps returns the steps that adopt d, which record what they did in res.
func Steps(d *Database, o Options, res *Result) []steps.Step {
	o = o.withDefaults()
	a := &adoption{db: d, opts: o, res: res}
	list := []steps.Step{
		// Again on every run until the Instance exists, so that the
		// provider never reads a copy that went missing since.
		{
			ID: StepCopySecrets, Title: "Copy the Secrets the provider reads under other names",
			AlwaysRun: true,
			Impact:    "The database runs as before: nothing of it changed.",
			Run:       a.copySecrets, Verify: a.verifyCopies,
		},
		{
			ID: StepSnapshot, Title: "Record the cluster, its volumes and its credentials",
			Impact: "The database runs as before: nothing of it changed.",
			Run:    a.snapshot,
		},
		// The conversion comes before the Instance, while rollback is
		// available and before the provider changes the cluster's
		// backups: once the Instance exists, its provider takes the
		// cluster over as soon as it reconciles it (#3903), so the
		// handover must follow at once.
		{
			ID: StepConvertBackups, Title: "Convert v1's backups",
			Timeout: o.BackupTimeout*time.Duration(max(1, len(convertStorages(d)))) + time.Minute,
			Impact:  "The database runs as before; v1's backups are listed under v2.",
			Run:     a.convertBackups,
		},
		// Before the Instance, whose provider mirrors the operator's
		// backups it finds marked to Backups that delete their data.
		{
			ID: StepUnmarkBackups, Title: "Hide v1's backups of the operator from v2",
			Impact: "The database runs as before; v2's provider won't list v1's backups a second time, nor delete them.",
			Run:    a.unmarkOperatorBackups,
		},
		{
			ID: StepCreateInstance, Title: "Create the Instance",
			Impact: "The database runs as before, unmanaged until its adoption completes; rollback to v1 is no longer available for it.",
			Run:    a.createInstance,
		},
		{
			ID: StepHandover, Title: "Hand the cluster over to the Instance",
			Impact: "The database runs, unmanaged until its adoption completes.",
			Run:    a.handover, Verify: a.verifyHandover,
		},
		{
			ID: StepWaitReady, Title: "Wait for the provider to take the cluster over",
			Timeout: o.Timeout + time.Minute,
			Impact:  "The provider manages the database; its pods may be rolling.",
			Run:     a.waitReady,
		},
		{
			ID: StepBackup, Title: "Back the database up under v2",
			Timeout: o.BackupTimeout*time.Duration(max(1, len(backupStorages(d)))) + o.IdleGrace + time.Minute,
			Impact:  "The provider manages the database; v2 has no backup of it yet, so no point in time to recover to.",
			Run:     a.backup,
		},
		{
			ID: StepVerify, Title: "Check the cluster, its volumes and its credentials were kept",
			Timeout: o.ConnectionTimeout + 5*time.Minute,
			Impact:  "The provider manages the database and has backed it up.",
			Run:     a.verify,
		},
	}
	for i := range list {
		list[i].Run = a.tracking(list[i].ID, list[i].Run)
		list[i] = patient(list[i])
	}
	return list
}

// adoption is the adoption of one database.
type adoption struct {
	db   *Database
	opts Options
	res  *Result
}

// tracking records in the progress record that the database is at step id
// before run runs.
func (a *adoption) tracking(id string, run func(context.Context, *steps.Context) error) func(context.Context, *steps.Context) error {
	return func(ctx context.Context, sc *steps.Context) error {
		if err := updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, _ *state.Progress) {
			dp.Step = id
		}); err != nil {
			return err
		}
		return run(ctx, sc)
	}
}

// updateDatabase applies mutate to the progress of the database d, adding
// it when the record has none, and to the record.
func updateDatabase(ctx context.Context, sc *steps.Context, d *Database, mutate func(*state.DatabaseProgress, *state.Progress)) error {
	_, err := sc.Progress.Update(ctx, func(p *state.Progress) error {
		dp := p.Database(d.Plan.Namespace, d.Plan.Name)
		if dp == nil {
			p.Databases = append(p.Databases, state.DatabaseProgress{
				Namespace: d.Plan.Namespace, Name: d.Plan.Name, Engine: d.Plan.Engine, State: state.DBv1,
			})
			dp = &p.Databases[len(p.Databases)-1]
		}
		mutate(dp, p)
		return nil
	})
	return err
}

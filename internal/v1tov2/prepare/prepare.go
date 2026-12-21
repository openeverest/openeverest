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

// Package prepare is the phase that readies a migration without changing
// anything v1 runs on: it checks that each database has a recent backup,
// or takes one, pulls the charts the lockfile pins into the work
// directory, records the ledger of the v1 objects by UID, and exports what
// a rollback needs to the work directory and to the cluster.
package prepare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/export"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// The steps of prepare.
const (
	StepCheckBackups = "check-backups"
	StepPullCharts   = "pull-charts"
	StepRecordLedger = "record-ledger"
	StepExport       = "export"
	StepStoreExport  = "store-export"
)

// noImpact is the impact on the databases of a step of prepare failing.
const noImpact = "None: v1 runs as before."

// ActionsFile is where record-ledger writes the actions of switch and
// finalize it computes, in the work directory, next to plan's.
const ActionsFile = "actions.prepare.json"

// Defaults of prepare's flags.
const (
	DefaultMaxBackupAge  = 24 * time.Hour
	DefaultBackupTimeout = 60 * time.Minute
)

// Options are what prepare's steps need besides their context.
type Options struct {
	MigrationID     string
	Cluster         report.Cluster
	SystemNamespace string
	Inventory       *inventory.Inventory
	Releases        *helmx.V1Releases
	// MaxBackupAge is how old a database's latest backup may be.
	MaxBackupAge time.Duration
	// TakeBackups takes a backup of each database without a recent one.
	TakeBackups   bool
	BackupTimeout time.Duration
	// Pull fetches a chart of the lockfile that is missing from the work
	// directory into it.
	Pull func(ctx context.Context, workdir string, c planfile.ChartLock) error
	// Blobs keeps the export in the cluster.
	Blobs *state.BlobStore
	Now   func() time.Time
	// Poll is the interval of the waits, 5s by default.
	Poll time.Duration

	// Backups are what check-backups found and took, for the report.
	Backups []BackupCheck
}

func (o *Options) now() time.Time {
	if o.Now == nil {
		return time.Now()
	}
	return o.Now()
}

func (o *Options) poll() time.Duration {
	if o.Poll == 0 {
		return 5 * time.Second
	}
	return o.Poll
}

// Steps returns the steps of prepare.
func Steps(o *Options) []steps.Step {
	return []steps.Step{
		{
			ID: StepCheckBackups, Title: "Check that each database has a recent backup", Timeout: o.BackupTimeout + 5*time.Minute,
			Impact: noImpact, Run: o.checkBackups,
		},
		{ID: StepPullCharts, Title: "Pull the charts of the lockfile", Impact: noImpact, Run: o.pullCharts},
		{
			ID: StepRecordLedger, Title: "Record the v1 objects the migration acts on", Impact: noImpact,
			Run: o.recordLedger,
		},
		{
			ID: StepExport, Title: "Export the v1 state to the work directory", Impact: noImpact,
			Run: o.export, Verify: o.verifyExport,
		},
		{
			ID: StepStoreExport, Title: "Keep a copy of the export in the cluster", Impact: noImpact,
			Run: o.storeExport, Verify: o.verifyStored,
		},
	}
}

func (o *Options) checkBackups(ctx context.Context, sc *steps.Context) error {
	checks, err := CheckBackups(ctx, sc.Client, o.Inventory, sc.Plan, o.MaxBackupAge, o.now())
	if err != nil {
		return err
	}
	if o.TakeBackups {
		taken, err := takeBackups(ctx, sc, o, checks)
		if err != nil {
			return err
		}
		for _, t := range taken {
			i := slices.IndexFunc(checks, func(c BackupCheck) bool { return c.Key() == t.Key() })
			checks[i].Taken, checks[i].Recent = t.Taken, true
		}
	}
	for _, c := range checks {
		switch {
		case c.Taken != "":
			sc.Out.Actionf("%s: took backup %s", c.Key(), c.Taken)
		case c.Recent:
			sc.Out.Actionf("%s: backup %s, completed %s", c.Key(), c.Latest, c.CompletedAt.UTC().Format(time.RFC3339))
		default:
			sc.Out.Actionf("%s: no backup newer than %s (ignored)", c.Key(), o.MaxBackupAge)
		}
	}
	o.Backups = checks
	return nil
}

func (o *Options) pullCharts(ctx context.Context, sc *steps.Context) error {
	for _, c := range sc.Lock.Charts() {
		err := planfile.VerifyChart(sc.Workdir, c)
		if err != nil {
			// Missing, or not the archive plan pinned: pull it again, from
			// the source plan pinned, checked against its digests.
			if errors.Is(err, planfile.ErrChartDigest) {
				sc.Out.Actionf("warning: %v", err)
				for _, p := range []string{c.Path(sc.Workdir), c.Path(sc.Workdir) + ".digest"} {
					if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return fmt.Errorf("remove %s: %w", p, err)
					}
				}
			}
			sc.Out.Actionf("pull %s %s", c.Chart, c.Version)
			if err := o.Pull(ctx, sc.Workdir, c); err != nil {
				return fmt.Errorf("pull %s %s: %w", c.Chart, c.Version, err)
			}
			err = planfile.VerifyChart(sc.Workdir, c)
		}
		if err != nil {
			return fmt.Errorf("%w. The chart pulled again isn't the one plan pinned either: its source changed since plan. "+
				"Run plan again to review and pin the charts again", err,
			)
		}
		sc.Out.Actionf("%s %s: %s, sha256 %s", c.Chart, c.Version, c.File, c.ArchiveSHA256)
	}
	return nil
}

func (o *Options) recordLedger(ctx context.Context, sc *steps.Context) error {
	s, err := ledger.Build(ctx, sc.Client, ledger.Input{
		SystemNamespace: o.SystemNamespace, Releases: o.Releases, Inventory: o.Inventory,
	})
	if err != nil {
		return err
	}
	if err := sc.Ledger.Save(ctx, s.Ledger); err != nil {
		return err
	}
	l := s.Ledger
	sc.Out.Actionf("%d v1 releases, %d v1 objects, %d webhooks, %d APIServices, %d Percona clusters, %d DB namespaces with OLM",
		len(l.V1Releases), len(l.V1Objects), len(l.Webhooks), len(l.APIServices), len(l.PerconaCRs), len(l.OLM),
	)
	tls, err := ledger.ServerTLSSecret(ctx, sc.Client, o.Releases)
	if err != nil {
		return err
	}
	in := ledger.ActionsInput{
		Survey: s, Plan: sc.Plan, SystemNamespace: o.SystemNamespace, DBNamespaces: o.Inventory.DBNamespaces, ServerTLSSecret: tls,
	}
	if sc.Lock != nil {
		in.Core, in.Extensions = &sc.Lock.Core, sc.Lock.Extensions
	}
	actions := ledger.Actions(in)
	b, err := json.MarshalIndent(actions, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the actions: %w", err)
	}
	if err := state.WriteFile(filepath.Join(sc.Workdir, ActionsFile), append(b, '\n')); err != nil {
		return fmt.Errorf("write the actions: %w", err)
	}
	if diff := DiffActions(sc.Plan.Actions, actions); len(diff) > 0 {
		sc.Out.Printf("  warning: the cluster changed since plan: %d action(s) differ from plan's (%s); see %s. %s",
			len(diff), strings.Join(diff[:min(len(diff), 5)], "; "), ActionsFile,
			"switch acts on what prepare recorded. Run plan again to review them.",
		)
	}
	return nil
}

// DiffActions returns the actions of one list missing from the other, as
// "+ <action>" for those only in b and "- <action>" for those only in a.
// Actions are compared by phase, step, verb and object.
func DiffActions(a, b []planfile.Action) []string {
	key := func(x planfile.Action) string {
		return fmt.Sprintf("%s/%s %s %s", x.Phase, x.Step, x.Verb, x.Object)
	}
	in := func(list []planfile.Action) map[string]bool {
		m := make(map[string]bool, len(list))
		for _, x := range list {
			m[key(x)] = true
		}
		return m
	}
	ka, kb := in(a), in(b)
	var diff []string
	for _, x := range a {
		if !kb[key(x)] {
			diff = append(diff, "- "+key(x))
		}
	}
	for _, x := range b {
		if !ka[key(x)] {
			diff = append(diff, "+ "+key(x))
		}
	}
	return diff
}

func (o *Options) export(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	tls, err := ledger.ServerTLSSecret(ctx, sc.Client, o.Releases)
	if err != nil {
		return err
	}
	e, err := export.Write(ctx, sc.Client, filepath.Join(sc.Workdir, export.Dir), export.Input{
		Cluster: o.Cluster, V1Version: sc.Lock.V1.Version, SystemNamespace: o.SystemNamespace, ServerTLSSecret: tls,
		Ledger: l, DBNamespaces: o.Inventory.DBNamespaces, Now: o.now(),
	})
	if err != nil {
		return err
	}
	sc.Out.Actionf("wrote %d files to %s", len(e.Files), filepath.Join(sc.Workdir, export.Dir))
	return nil
}

func (o *Options) verifyExport(_ context.Context, sc *steps.Context) error {
	_, err := export.ReadDir(filepath.Join(sc.Workdir, export.Dir))
	return err
}

func (o *Options) storeExport(ctx context.Context, sc *steps.Context) error {
	e, err := export.ReadDir(filepath.Join(sc.Workdir, export.Dir))
	if err != nil {
		return err
	}
	ref, err := export.Store(ctx, o.Blobs, sc.Progress, e)
	if err != nil {
		return err
	}
	sc.Out.Actionf("stored %d bytes in %d Secret(s) %s…", ref.Size, ref.Chunks, strings.TrimSuffix(state.ChunkName(state.ExportBlob, ref.Generation, 0), "0"))
	return nil
}

func (o *Options) verifyStored(ctx context.Context, sc *steps.Context) error {
	local, err := export.ReadDir(filepath.Join(sc.Workdir, export.Dir))
	if err != nil {
		return err
	}
	stored, err := export.Load(ctx, o.Blobs, sc.Progress)
	if err != nil {
		return err
	}
	if !local.Equal(stored) {
		return fmt.Errorf("%w: the export kept in the cluster differs from the work directory's", export.ErrMismatch)
	}
	return nil
}

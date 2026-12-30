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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/plan"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// planOptions are the flags of plan.
type planOptions struct {
	providers providerOptions
	coreChart string
}

func planPhase() phase {
	o := &planOptions{}
	return phase{
		name:  "plan",
		short: "Write the v2 objects the upgrade will create, for review",
		long: `plan converts the DatabaseClusters, their backups and monitoring, and the
v1 accounts, settings and RBAC into the v2 objects the upgrade will create,
for the provider releases it chooses as assess does, and writes them to
the work directory for review: plan/ holds the objects, GitOps-ready, what
the upgrade does with each database, and actions.json, every object of v1
switch and finalize will delete or change. lock.json pins the v2 charts
the upgrade installs, which plan keeps in charts/. It changes nothing.

It refuses to run while anything blocks the upgrade, as assess reports it.
--ignore-blocker=NoMonitoringRelease plans the monitored databases without
their monitoring when no release of monitoring-pmm can take it over.

Once switch has started, the choice of releases is frozen, and plan
refuses to run again until a rollback.`,
		flags: func(fs *pflag.FlagSet) {
			o.providers.addFlags(fs)
			fs.StringVar(&o.coreChart, "core-chart", "",
				"install this OpenEverest chart, an archive or a directory, instead of the published one at the tool's version; "+
					"for development builds",
			)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return runPlan(ctx, env, o)
		},
	}
}

func runPlan(ctx context.Context, env *Env, o *planOptions) (any, error) {
	opts := env.Options
	if err := checkPlanAllowed(ctx, env); err != nil {
		return nil, err
	}
	pins, err := providers.ParsePins(o.providers.pins)
	if err != nil {
		return nil, err
	}
	inv, err := inventory.Discover(ctx, env.Client, opts.Namespace, opts.Release)
	if err != nil {
		return nil, err
	}
	var chosen *providers.Result
	var charts providers.ChartSource
	if inst := assess.ProviderInstallation(inv); len(inst.Engines) > 0 {
		if chosen, charts, err = selectProviders(ctx, inst, &o.providers, pins, opts.Workdir, env.Selection); err != nil {
			return nil, err
		}
	}
	a := assess.Assess(env.assessInput(ctx, env.Client, inv, chosen))
	if a.Blocked {
		var err error
		if opts.JSON {
			err = writeJSON(env.Out, a)
		} else {
			err = a.WriteTable(env.Out)
		}
		if err != nil {
			return a, err
		}
		return a, fmt.Errorf("%w (%s)", report.ErrBlocked, a.Counts())
	}
	printWarnings(env.Printer, a)
	releases, err := helmx.DiscoverV1Releases(ctx, env.Client, opts.Namespace, opts.Release, inv.DBNamespaces)
	if err != nil {
		return nil, err
	}
	core := plan.CoreChart{Path: o.coreChart, Version: toolVersion().Version}
	if core.Path == "" {
		if core.Puller, err = newOCICharts(opts.Workdir); err != nil {
			return nil, err
		}
	}
	res, err := plan.Build(ctx, env.Client, plan.Input{
		Cluster: env.Cluster, Tool: toolVersion(), Now: env.app.now(), Workdir: opts.Workdir,
		SystemNamespace: opts.Namespace, Inventory: inv, Releases: releases, Selection: chosen, Charts: charts,
		Core:   core,
		Ignore: env.IgnoreBlockers,
	})
	if err != nil {
		return nil, err
	}
	if err := plan.Write(opts.Workdir, res); err != nil {
		return nil, err
	}
	if opts.JSON {
		return res.Summary, writeJSON(env.Out, res.Summary)
	}
	return res.Summary, writePlan(env.Out, opts.Workdir, res)
}

// printWarnings writes the warnings of a, with their remedies, which don't
// block: plan goes on despite them, so that a pin below the adoption floor,
// say, is heard where the plan is made.
func printWarnings(p *steps.Printer, a *assess.Assessment) {
	show := func(scope string, fs []assess.Finding) {
		for _, f := range fs {
			if f.Severity != assess.Warning {
				continue
			}
			p.Printf("Warning, %s (%s): %s", scope, f.Code, f.Message)
			if f.Remedy != "" {
				p.Printf("  Remedy: %s", f.Remedy)
			}
		}
	}
	show("the installation", a.Findings)
	for _, e := range a.Engines {
		show("engine "+string(e.Engine), e.Findings)
	}
	for i := range a.Databases {
		show(a.Databases[i].Key(), a.Databases[i].Findings)
	}
}

// checkPlanAllowed refuses to plan again once switch has started: the
// releases chosen are frozen until a rollback.
func checkPlanAllowed(ctx context.Context, env *Env) error {
	p, err := state.NewStore(env.Client, env.Options.Namespace).Load(ctx)
	if errors.Is(err, state.ErrNoProgress) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.State == state.StateRolledBack {
		return nil
	}
	if ph, ok := p.Phases[state.PhaseSwitch]; ok && ph.State != state.StepPending {
		return fmt.Errorf("%w: switch has started, so the provider releases are frozen; run rollback first, "+
			"or finish the migration with the plan in %s", report.ErrPrecondition, env.Options.Workdir,
		)
	}
	if p.PhaseDone(state.PhasePrepare) {
		env.Printer.Printf("Note: prepare ran with the previous plan; run it again once this plan is reviewed.")
	}
	return nil
}

// writePlan writes what plan planned, for people.
func writePlan(w io.Writer, workdir string, res *plan.Result) error {
	l := res.Lock
	fmt.Fprintf(w, "OpenEverest v1 %s to v2 %s, from %s.\n", l.V1.Version, l.Core.Version, l.Core.File)
	if len(l.Extensions) > 0 {
		parts := make([]string, len(l.Extensions))
		for i, c := range l.Extensions {
			parts[i] = fmt.Sprintf("%s %s", c.Release, c.Version)
		}
		fmt.Fprintf(w, "Extensions: %s.\n", strings.Join(parts, ", "))
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DATABASE\tENGINE\tPODS ROLLED AT ADOPTION\tWHY")
	for _, d := range res.Plan.Databases {
		pods := fmt.Sprint(d.Restarts.Pods)
		if d.Restarts.SingleReplica {
			pods += " (single replica: brief outage)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.Key(), d.Engine, pods, strings.Join(d.Restarts.Reasons, "; "))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, d := range res.Plan.Databases {
		if d.PITR != nil {
			fmt.Fprintf(w, "\n%s: warning: %s", d.Key(), pitrWarning(d))
		}
		for _, n := range d.Dropped {
			fmt.Fprintf(w, "\n%s: dropped %s", d.Key(), noteText(n))
		}
		for _, n := range d.Changed {
			fmt.Fprintf(w, "\n%s: changed %s", d.Key(), noteText(n))
		}
	}
	for _, n := range res.Summary.Notes {
		fmt.Fprintf(w, "\n%s", noteText(n))
	}
	counts := make(map[planfile.Verb]int)
	for _, a := range res.Plan.Actions {
		counts[a.Verb]++
	}
	fmt.Fprintf(w, "\n\nswitch and finalize act on %d objects: %d deleted, %d changed, %d created, %d installed, %d kept. See %s.\n",
		len(res.Plan.Actions), counts[planfile.VerbDelete],
		counts[planfile.VerbPatch]+counts[planfile.VerbScale]+counts[planfile.VerbStrip], counts[planfile.VerbCreate],
		counts[planfile.VerbInstall], counts[planfile.VerbKeep], filepath.Join(workdir, planfile.PlanDir, planfile.ActionsFile),
	)
	fmt.Fprintf(w, "Wrote the plan to %s and the lockfile to %s. Next: %s prepare\n",
		filepath.Join(workdir, planfile.PlanDir), filepath.Join(workdir, planfile.LockFile), Name,
	)
	return nil
}

// pitrWarning says what adoption does to the point-in-time recovery of d:
// v2 streams to a path of its own from its first full backup on, and v1's
// backups and logs stay where v1 wrote them.
func pitrWarning(d planfile.DatabasePlan) string {
	return fmt.Sprintf("point-in-time recovery under v2 reaches no point before the handover, and none %s. %s "+
		"v1's backups and logs stay in %s, which the tool never prunes: keep them until v1's retention would have expired. %s",
		d.PITR.Window(), gapRestore(d.Engine), cmp.Or(d.PITR.Storage, "their storage"), snapshotRestore(d.Engine),
	)
}

// gapRestore says what a restore to a point in the gap does on engine.
func gapRestore(engine string) string {
	switch inventory.Engine(engine) {
	case inventory.EnginePSMDB:
		return "Don't restore to a point in that gap: v2 accepts the restore, which then never ends (provider-percona-server-mongodb#206)."
	case inventory.EnginePXC:
		return "Don't restore to a point in that gap: v2 accepts the restore, which then never ends (provider-percona-xtradb-cluster#99)."
	case inventory.EnginePostgreSQL:
	}
	return "v2 refuses a restore to a point in that gap."
}

// snapshotRestore says how v2 restores the v1 backups adopt converts of a
// database of engine: into a new database.
func snapshotRestore(engine string) string {
	switch inventory.Engine(engine) {
	case inventory.EnginePXC:
		return "Restore them, as snapshots, into a new database whose memory limit fits v1's buffer pool: 2G or more (provider-percona-xtradb-cluster#97)."
	case inventory.EnginePSMDB:
		return "Restore them, as snapshots, into a new database, with a user Secret (labelled openeverest.io/definition=user) " +
			"holding this database's credentials."
	case inventory.EnginePostgreSQL:
		return "Restore them, as snapshots, into a new database: a restore into this one hangs (provider-percona-postgresql#153)."
	}
	return "Restore them, as snapshots, into a new database."
}

func noteText(n planfile.Note) string {
	s := n.Object
	if n.Field != "" {
		s += " " + n.Field
	}
	return s + ": " + n.Message
}

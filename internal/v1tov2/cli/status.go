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
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// States status reports besides those of the progress record: none when
// no migration has started, preparing until prepare is done.
const (
	stateNone      = "none"
	statePreparing = "preparing"
)

// Status is what status reports, and prints with --json.
type Status struct {
	MigrationID string `json:"migrationId,omitempty"`
	// State is the state of the migration, or none.
	State string `json:"state"`
	// Phase is the phase that ran last.
	Phase *PhaseStatus `json:"phase,omitempty"`
	// Lock is who holds the migration lock.
	Lock      state.LeaseInfo  `json:"lock"`
	Databases []DatabaseStatus `json:"databases"`
	Rollback  RollbackStatus   `json:"rollback"`
	// Failure is why the last phase failed, if it did.
	Failure *report.Failure `json:"failure,omitempty"`
	// Warnings are about the progress record itself.
	Warnings []string `json:"warnings,omitempty"`
	// Notes are what the phases did that the user should know of.
	Notes []string `json:"notes,omitempty"`
	// Next is what to run next.
	Next string `json:"next"`
}

// PhaseStatus is where a phase is.
type PhaseStatus struct {
	Name  string          `json:"name"`
	State state.StepState `json:"state"`
	// Step is the step that failed or runs, if any.
	Step      string       `json:"step,omitempty"`
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	EndedAt   *metav1.Time `json:"endedAt,omitempty"`
}

// DatabaseStatus is where a database is, as recorded and as it is.
type DatabaseStatus struct {
	Namespace string        `json:"namespace"`
	Name      string        `json:"name"`
	Engine    string        `json:"engine"`
	State     state.DBState `json:"state"`
	Step      string        `json:"step,omitempty"`
	Error     string        `json:"error,omitempty"`
	// HandoverAt is when adopt handed the database over to its Instance.
	HandoverAt *metav1.Time `json:"handoverAt,omitempty"`
	// FirstV2BackupAt is when v2's first full backup of the database
	// completed: v2 recovers it to no point in time between the handover
	// and then.
	FirstV2BackupAt *metav1.Time `json:"firstV2BackupAt,omitempty"`
	// Instance is the v2 Instance of the database as it is, checked for
	// the databases whose adoption started.
	Instance *InstanceStatus `json:"instance,omitempty"`
}

// Key returns namespace/name.
func (d DatabaseStatus) Key() string { return d.Namespace + "/" + d.Name }

// InstanceStatus is the v2 Instance of a database, as it is.
type InstanceStatus struct {
	Exists bool `json:"exists"`
	// ControlsCluster reports whether the Instance controls the database's
	// Percona custom resource.
	ControlsCluster bool `json:"controlsCluster"`
	Ready           bool `json:"ready"`
}

// RollbackStatus is whether rollback to v1 is available.
type RollbackStatus struct {
	Available bool `json:"available"`
	// PastPointOfNoReturn are the databases whose adoption started.
	PastPointOfNoReturn []string `json:"pastPointOfNoReturn,omitempty"`
}

func (a *app) statusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show where the migration is, and what to run next",
		Long: `status shows where the migration is, from the progress record in the cluster:
its state, who holds the migration lock, each database, whether rollback to
v1 is available, and what to run next. It checks each database whose
adoption started: that its Instance exists, controls its Percona cluster,
and is ready. It changes nothing and needs no work directory.

It exits with status 0 when it could read the state, and 1 when it
couldn't.`,
		Args:    cobra.NoArgs,
		GroupID: otherGroup,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.newClient(a.opts.kube())
			if err != nil {
				return err
			}
			s, err := readStatus(cmd.Context(), c, a.opts.Namespace, a.now())
			if err != nil {
				// status refuses nothing: whatever the error, it exits 1.
				return errors.New(err.Error()) //nolint:err113 // drops what the error wraps, for its exit status.
			}
			if a.opts.JSON {
				return writeJSON(cmd.OutOrStdout(), s)
			}
			s.write(cmd.OutOrStdout())
			return nil
		},
	}
}

// readStatus reads the status of the migration of the installation in
// namespace.
func readStatus(ctx context.Context, c client.Client, namespace string, now time.Time) (*Status, error) {
	lock, err := state.ReadLease(ctx, c, namespace, now)
	if err != nil {
		return nil, err
	}
	s := &Status{State: stateNone, Lock: lock, Databases: []DatabaseStatus{}, Rollback: RollbackStatus{Available: true}}
	p, err := state.NewStore(c, namespace).Load(ctx)
	if errors.Is(err, state.ErrNoProgress) {
		s.Rollback.Available = false
		s.Next = next(nil)
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	s.MigrationID, s.State, s.Notes = p.MigrationID, string(p.State), p.Notes
	if s.State == "" {
		s.State = statePreparing
	}
	if uid, err := kube.ClusterUID(ctx, c); err == nil {
		if err := p.CheckCluster(report.Cluster{UID: uid, Namespace: namespace}); err != nil {
			s.Warnings = append(s.Warnings, strings.TrimPrefix(err.Error(), report.ErrPrecondition.Error()+": "))
		}
	}
	if name, ph := lastPhase(p); ph != nil {
		s.Phase = phaseStatus(name, ph)
		s.Failure = ph.Failure
	}
	if err := s.readDatabases(ctx, c, p); err != nil {
		return nil, err
	}
	s.Rollback.PastPointOfNoReturn = p.PastPointOfNoReturn()
	s.Rollback.Available = state.CheckOrder(p, state.PhaseRollback, false) == nil
	s.Next = next(p)
	return s, nil
}

// readDatabases reads the databases of p, and checks the Instance of each
// whose adoption started.
func (s *Status) readDatabases(ctx context.Context, c client.Reader, p *state.Progress) error {
	for _, d := range p.Databases {
		ds := DatabaseStatus{
			Namespace: d.Namespace, Name: d.Name, Engine: d.Engine, State: d.State, Step: d.Step, Error: d.Error,
			HandoverAt: d.HandoverAt, FirstV2BackupAt: d.FirstV2BackupAt,
		}
		if d.State != state.DBv1 && d.State != state.DBDropped && d.State != "" {
			var err error
			if ds.Instance, err = checkInstance(ctx, c, d); err != nil {
				return err
			}
		}
		if d.State == state.DBVerificationFailed && s.Failure == nil {
			if ph, ok := p.Phases[state.AdoptScope(d.Namespace, d.Name)]; ok {
				s.Failure = ph.Failure
			}
		}
		s.Databases = append(s.Databases, ds)
	}
	return nil
}

// lastPhase returns the phase, not a per-database scope, that started last.
func lastPhase(p *state.Progress) (string, *state.PhaseProgress) {
	var name string
	var last *state.PhaseProgress
	for n, ph := range p.Phases {
		if strings.Contains(n, "/") || ph.StartedAt == nil {
			continue
		}
		if last == nil || ph.StartedAt.After(last.StartedAt.Time) || (ph.StartedAt.Equal(last.StartedAt) && n > name) {
			name, last = n, ph
		}
	}
	return name, last
}

func phaseStatus(name string, ph *state.PhaseProgress) *PhaseStatus {
	ps := &PhaseStatus{Name: name, State: ph.State, StartedAt: ph.StartedAt, EndedAt: ph.EndedAt}
	if ph.State == state.StepDone {
		return ps
	}
	for _, st := range ph.Steps {
		if st.State == state.StepFailed || st.State == state.StepRunning {
			ps.Step = st.ID
		}
	}
	return ps
}

// checkInstance checks the Instance of the database d.
func checkInstance(ctx context.Context, c client.Reader, d state.DatabaseProgress) (*InstanceStatus, error) {
	inst, err := kube.Get(ctx, c, corev1alpha1.GroupVersion.WithKind("Instance"), d.Namespace, d.Name)
	if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
		return &InstanceStatus{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the Instance %s: %w", d.Key(), err)
	}
	is := &InstanceStatus{Exists: true, Ready: instanceReady(inst)}
	gvk, ok := inventory.Engine(d.Engine).PerconaGVK()
	if !ok {
		return is, nil
	}
	cr, err := kube.Get(ctx, c, gvk, d.Namespace, d.Name)
	if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
		return is, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the %s %s: %w", gvk.Kind, d.Key(), err)
	}
	owner := metav1.GetControllerOf(cr)
	is.ControlsCluster = owner != nil && owner.UID == inst.GetUID()
	return is, nil
}

func instanceReady(inst *unstructured.Unstructured) bool {
	var status corev1alpha1.InstanceStatus
	raw, _, _ := unstructured.NestedMap(inst.Object, "status")
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &status); err != nil {
		return false
	}
	return meta.IsStatusConditionTrue(status.Conditions, corev1alpha1.ConditionReady)
}

// next says what to run next, given the progress record p, nil when no
// migration has started.
func next(p *state.Progress) string {
	tool := steps.Tool + " "
	if p == nil {
		return tool + "assess, then " + tool + "plan and " + tool + "prepare"
	}
	if n := nextAfterFailure(p); n != "" {
		return n
	}
	switch p.State {
	case state.StateRolledBack:
		return tool + "prepare, to start again"
	case state.StateRollingBack:
		return tool + "rollback, to finish the rollback"
	case state.StatePrepared:
		return tool + "switch"
	case state.StateSwitching:
		return tool + "switch, to resume it, or " + tool + "rollback"
	case state.StateSwitched, state.StateAdopting:
		if allAdopted(p) {
			return tool + "finalize"
		}
		return tool + "adopt --all, or " + tool + "adopt <namespace>/<name>"
	case state.StateAdopted:
		return tool + "finalize"
	case state.StateFinalizing:
		return tool + "finalize, to resume it"
	case state.StateDone:
		return "nothing: the upgrade is done"
	default:
		return tool + "prepare"
	}
}

// nextAfterFailure returns what to do after a failure that makes running
// its phase again unsafe, "" when there is none.
func nextAfterFailure(p *state.Progress) string {
	for _, d := range p.Databases {
		if d.State == state.DBVerificationFailed {
			return "keep the cluster as it is and look at the failure of " + d.Key() + " first; " +
				steps.Tool + " adopt " + d.Key() + " checks it again"
		}
	}
	if _, ph := lastPhase(p); ph != nil && ph.State == state.StepFailed && ph.Failure != nil &&
		!ph.Failure.RerunSafe && ph.Failure.Next != "" {
		return ph.Failure.Next
	}
	return ""
}

func allAdopted(p *state.Progress) bool {
	return !slices.ContainsFunc(p.Databases, func(d state.DatabaseProgress) bool {
		return d.State != state.DBAdopted && d.State != state.DBDropped
	})
}

// write writes s for people.
func (s *Status) write(w io.Writer) {
	id := stateNone
	if s.MigrationID != "" {
		id = short(s.MigrationID)
	}
	line := fmt.Sprintf("Migration %s  state: %s", id, s.State)
	if s.Phase != nil {
		line += "  (" + s.Phase.summary() + ")"
	}
	fmt.Fprintln(w, line)
	for _, warning := range s.Warnings {
		fmt.Fprintf(w, "Warning   %s\n", warning)
	}
	for _, note := range s.Notes {
		fmt.Fprintf(w, "Note      %s\n", note)
	}
	fmt.Fprintf(w, "Lock      %s\n", lockSummary(s.Lock))
	fmt.Fprintf(w, "Databases %s\n", s.databasesSummary())
	for _, d := range s.Databases {
		if problem := d.problem(); problem != "" {
			fmt.Fprintf(w, "          %s: %s\n", d.Key(), problem)
		}
		if d.State == state.DBAdopting && d.HandoverAt != nil && d.FirstV2BackupAt == nil {
			fmt.Fprintf(w, "          %s: handed over at %s, and no point in time to recover to until v2's first full backup\n",
				d.Key(), d.HandoverAt.UTC().Format(time.RFC3339),
			)
		}
	}
	fmt.Fprintf(w, "Rollback to v1: %s\n", s.rollbackSummary())
	if s.Failure != nil {
		// Next, below, says what to run next.
		f := *s.Failure
		f.Next = ""
		steps.PrintFailure(w, &f)
	}
	fmt.Fprintf(w, "Next:     %s\n", s.Next)
}

func (ps *PhaseStatus) summary() string {
	switch ps.State {
	case state.StepDone:
		s := ps.Name + " done"
		if ps.EndedAt != nil {
			s += " " + clock(ps.EndedAt.Time)
			if ps.StartedAt != nil {
				s += ", " + steps.FormatDuration(ps.EndedAt.Sub(ps.StartedAt.Time))
			}
		}
		return s
	case state.StepFailed:
		s := ps.Name + " failed"
		if ps.Step != "" {
			s += " at " + ps.Step
		}
		if ps.EndedAt != nil {
			s += ", " + clock(ps.EndedAt.Time)
		}
		return s
	case state.StepRunning, state.StepPending:
		s := ps.Name + " running"
		if ps.Step != "" {
			s += " at " + ps.Step
		}
		if ps.StartedAt != nil {
			s += " since " + clock(ps.StartedAt.Time)
		}
		return s + ", or interrupted"
	default:
		return ps.Name + " " + string(ps.State)
	}
}

func clock(t time.Time) string {
	return t.UTC().Format("15:04 UTC")
}

func lockSummary(l state.LeaseInfo) string {
	switch {
	case l.Holder == "":
		return "free"
	case l.Live:
		return fmt.Sprintf("held by %s since %s", l.Holder, clock(l.Since))
	default:
		return fmt.Sprintf("free (%s held it until %s, and is gone)", l.Holder, clock(l.Renewed))
	}
}

// databasesSummary is e.g. "7: 5 v1, 1 adopting (db-a/orders: wait-ready),
// 1 adopted+verified".
func (s *Status) databasesSummary() string {
	if len(s.Databases) == 0 {
		return "none recorded"
	}
	labels := []struct {
		state state.DBState
		label string
	}{
		{state.DBv1, "v1"},
		{state.DBAdopting, "adopting"},
		{state.DBAdopted, "adopted+verified"},
		{state.DBVerificationFailed, "verification failed"},
		{state.DBDropped, "dropped"},
	}
	parts := []string{}
	for _, l := range labels {
		var keys []string
		for _, d := range s.Databases {
			if d.State == l.state || (l.state == state.DBv1 && d.State == "") {
				keys = append(keys, d.Key()+stepSuffix(d))
			}
		}
		if len(keys) == 0 {
			continue
		}
		part := fmt.Sprintf("%d %s", len(keys), l.label)
		if l.state == state.DBAdopting || l.state == state.DBVerificationFailed {
			part += " (" + strings.Join(keys, ", ") + ")"
		}
		parts = append(parts, part)
	}
	return fmt.Sprintf("%d: %s", len(s.Databases), strings.Join(parts, ", "))
}

func stepSuffix(d DatabaseStatus) string {
	if d.Step == "" {
		return ""
	}
	return ": " + d.Step
}

// problem says how the database's Instance disagrees with its recorded
// state, "" when it doesn't.
func (d DatabaseStatus) problem() string {
	if d.Instance == nil {
		return ""
	}
	switch {
	case !d.Instance.Exists && d.State == state.DBAdopted:
		return "adopted, but its Instance doesn't exist"
	case !d.Instance.Exists:
		return ""
	case !d.Instance.ControlsCluster:
		return "its Instance doesn't control its Percona cluster"
	case !d.Instance.Ready:
		return "its Instance isn't ready"
	default:
		return ""
	}
}

func (s *Status) rollbackSummary() string {
	if s.Rollback.Available {
		return "available"
	}
	if past := s.Rollback.PastPointOfNoReturn; len(past) > 0 {
		return fmt.Sprintf("NOT available (adoption started for %s)", strings.Join(past, ", "))
	}
	switch state.MigrationState(s.State) { //nolint:exhaustive // the other states can't roll back.
	case state.StateFinalizing, state.StateDone:
		return "NOT available (finalize removed v1)"
	case state.StateRolledBack:
		return "done: v1 is back"
	case state.StatePrepared, stateNone, statePreparing:
		return "not needed (switch hasn't started: v1 is unchanged)"
	default:
		return "NOT available"
	}
}

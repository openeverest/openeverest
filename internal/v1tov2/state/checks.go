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

package state

import (
	"fmt"
	"slices"
	"strings"

	goversion "github.com/hashicorp/go-version"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// CheckCluster returns an error that wraps report.ErrPrecondition unless
// the progress record is of cluster c: the same kube-system UID, and the
// same v1 installation.
func (p *Progress) CheckCluster(c report.Cluster) error {
	return CheckSameCluster("the migration recorded in the cluster", p.Cluster, c)
}

// CheckSameCluster returns an error that wraps report.ErrPrecondition
// unless what, which records recorded, is of cluster c: the same
// kube-system UID, namespace, and release name when both are known.
func CheckSameCluster(what string, recorded, c report.Cluster) error {
	if recorded.UID != c.UID {
		return fmt.Errorf("%w: %s is of the cluster with kube-system UID %s, not %s (context %q): the cluster was replaced or restored, or this is another cluster",
			report.ErrPrecondition, what, recorded.UID, c.UID, c.Context,
		)
	}
	if recorded.Namespace != c.Namespace {
		return fmt.Errorf("%w: %s is of the installation in namespace %s, not %s",
			report.ErrPrecondition, what, recorded.Namespace, c.Namespace,
		)
	}
	if recorded.Release != "" && c.Release != "" && recorded.Release != c.Release {
		return fmt.Errorf("%w: %s is of the release %s, not %s",
			report.ErrPrecondition, what, recorded.Release, c.Release,
		)
	}
	return nil
}

// CheckTool returns an error that wraps report.ErrPrecondition when the
// migration was started by another minor version of the tool, since the
// steps and records may differ. When only the patch version differs, or a
// version isn't one, as for development builds, it returns a warning.
func (p *Progress) CheckTool(v version.Info) (string, error) {
	started, cur := p.Tool.Version, v.Version
	if started == cur || started == "" || cur == "" {
		return "", nil
	}
	warning := fmt.Sprintf("this migration was started by %s %s, this is %s", v.ProjectName, started, cur)
	if version.IsDev(cur) {
		return warning, nil
	}
	ss, serr := segments(started)
	cs, cerr := segments(cur)
	if serr != nil || cerr != nil {
		return warning, nil //nolint:nilerr // a version that isn't one only warns.
	}
	if ss[0] != cs[0] || ss[1] != cs[1] {
		return "", fmt.Errorf("%w: this migration was started by %s %s; finish or roll it back with that version, not %s",
			report.ErrPrecondition, v.ProjectName, started, cur,
		)
	}
	return warning, nil
}

func segments(v string) ([]int, error) {
	gv, err := goversion.NewVersion(v)
	if err != nil {
		return nil, err
	}
	return gv.Segments(), nil
}

// Phase order. A phase may run only once those it needs are done.
const (
	PhasePrepare  = "prepare"
	PhaseSwitch   = "switch"
	PhaseAdopt    = "adopt"
	PhaseFinalize = "finalize"
	PhaseRollback = "rollback"
)

// AdoptScope returns the scope of the adoption of the database
// namespace/name, e.g. adopt/db-a/orders.
func AdoptScope(namespace, name string) string {
	return PhaseAdopt + "/" + namespace + "/" + name
}

// CreateInstanceStep is the step of adopt past which a database can't go
// back to v1.
const CreateInstanceStep = "create-instance"

// CheckOrder returns an error that wraps report.ErrPrecondition when phase
// can't run yet, or anymore, given the progress record p, which is nil
// when no migration started. dropUnadopted is finalize's
// --drop-unadopted.
func CheckOrder(p *Progress, phase string, dropUnadopted bool) error {
	if err := checkRollingBack(p, phase); err != nil {
		return err
	}
	switch phase {
	case PhasePrepare:
		if p != nil && p.State != StateRolledBack {
			if ph, ok := p.Phases[PhaseSwitch]; ok && ph.State != StepPending {
				return fmt.Errorf("%w: switch has started; prepare can't run again until a rollback", report.ErrPrecondition)
			}
		}
		return nil
	case PhaseSwitch:
		return needDone(p, phase, PhasePrepare)
	case PhaseAdopt:
		return needDone(p, phase, PhaseSwitch)
	case PhaseFinalize:
		return checkFinalize(p, dropUnadopted)
	case PhaseRollback:
		return checkRollback(p)
	default:
		return nil
	}
}

// checkRollingBack refuses every phase but prepare once the migration was
// rolled back, and every phase but rollback while it is rolling back.
func checkRollingBack(p *Progress, phase string) error {
	switch {
	case p == nil:
		return nil
	case p.State == StateRolledBack && phase != PhasePrepare:
		return fmt.Errorf("%w: the migration was rolled back; run prepare to start again", report.ErrPrecondition)
	case p.State == StateRollingBack && phase != PhaseRollback:
		return fmt.Errorf("%w: a rollback to v1 is under way; run rollback again to finish it", report.ErrPrecondition)
	default:
		return nil
	}
}

func needDone(p *Progress, phase, prev string) error {
	if p == nil || !p.PhaseDone(prev) {
		return fmt.Errorf("%w: %s needs %s done first", report.ErrPrecondition, phase, prev)
	}
	return nil
}

// checkFinalize refuses finalize until every database is adopted or
// dropped. dropUnadopted lets the databases adopt never started through,
// but never one whose adoption is under way or failed verification: a
// person must look at those before v1 goes.
func checkFinalize(p *Progress, dropUnadopted bool) error {
	if err := needDone(p, PhaseFinalize, PhaseSwitch); err != nil {
		return err
	}
	past := make(map[string]bool)
	for _, k := range p.PastPointOfNoReturn() {
		past[k] = true
	}
	var left, unsafe []string
	for _, d := range p.Databases {
		switch d.State {
		case DBAdopted, DBDropped:
		case DBv1:
			if past[d.Key()] {
				// Its adoption's steps went past create-instance.
				unsafe = append(unsafe, d.Key()+" (adopting)")
				continue
			}
			left = append(left, d.Key())
		case DBAdopting, DBVerificationFailed:
			unsafe = append(unsafe, d.Key()+" ("+string(d.State)+")")
		default:
			// A state this release doesn't know.
			unsafe = append(unsafe, d.Key()+" ("+string(d.State)+")")
		}
	}
	if len(unsafe) > 0 {
		return fmt.Errorf("%w: finalize needs every adoption that started to be done and verified: %s "+
			"(run adopt for them again, or look at why verification failed; --drop-unadopted doesn't drop these)",
			report.ErrPrecondition, strings.Join(unsafe, ", "),
		)
	}
	if len(left) > 0 && !dropUnadopted {
		return fmt.Errorf("%w: finalize needs every database adopted; not adopted: %s (adopt them, or pass --drop-unadopted)",
			report.ErrPrecondition, strings.Join(left, ", "),
		)
	}
	return nil
}

func checkRollback(p *Progress) error {
	if p == nil {
		return fmt.Errorf("%w: no migration has started; there is nothing to roll back", report.ErrPrecondition)
	}
	if _, ok := p.Phases[PhaseSwitch]; !ok {
		return fmt.Errorf("%w: switch hasn't started; v1 is unchanged and there is nothing to roll back", report.ErrPrecondition)
	}
	if p.State == StateFinalizing || p.State == StateDone {
		return fmt.Errorf("%w: rollback to v1 is not available: finalize has removed v1", report.ErrPrecondition)
	}
	if past := p.PastPointOfNoReturn(); len(past) > 0 {
		at := make([]string, 0, len(past))
		for _, key := range past {
			at = append(at, key+p.adoptStepOf(key))
		}
		return fmt.Errorf("%w: rollback to v1 is not available: adoption started for %s. "+
			"Adopt creates the Instance of a database at its create-instance step, the point of no return. "+
			"Finish the adoption of each with adopt <namespace>/<name>, which resumes where it stopped; status shows where each is",
			report.ErrPrecondition, strings.Join(at, ", "),
		)
	}
	return nil
}

// adoptStepOf says at which step of adopt the database key, as
// <namespace>/<name>, is: " (at step <id>)", or "" when the record doesn't
// say.
func (p *Progress) adoptStepOf(key string) string {
	for _, d := range p.Databases {
		if d.Key() == key && d.Step != "" {
			return " (at step " + d.Step + ")"
		}
	}
	ph, ok := p.Phases[PhaseAdopt+"/"+key]
	if !ok {
		return ""
	}
	step := ""
	for _, s := range ph.Steps {
		if s.State != StepPending {
			step = s.ID
		}
	}
	if step == "" {
		return ""
	}
	return " (at step " + step + ")"
}

// PastPointOfNoReturn returns the databases that went past the creation of
// their Instance, after which rollback to v1 isn't available: by their
// state, or by the steps of their adoption, including adoptions of
// databases the record lists no more.
func (p *Progress) PastPointOfNoReturn() []string {
	var past []string
	seen := make(map[string]bool)
	for _, d := range p.Databases {
		switch d.State {
		case DBAdopting, DBAdopted, DBVerificationFailed:
			past = append(past, d.Key())
			seen[AdoptScope(d.Namespace, d.Name)] = true
		case DBv1, DBDropped:
		}
	}
	scopes := make([]string, 0, len(p.Phases))
	for scope := range p.Phases {
		scopes = append(scopes, scope)
	}
	slices.Sort(scopes)
	for _, scope := range scopes {
		key, ok := strings.CutPrefix(scope, PhaseAdopt+"/")
		if !ok || seen[scope] {
			continue
		}
		if slices.ContainsFunc(p.Phases[scope].Steps, func(s StepProgress) bool {
			return s.ID == CreateInstanceStep && s.State != StepPending
		}) {
			past = append(past, key)
		}
	}
	return past
}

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
	"strings"

	goversion "github.com/hashicorp/go-version"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/pkg/version"
)

// CheckCluster returns an error that wraps report.ErrPrecondition unless
// the progress record is of cluster c: the same kube-system UID, and the
// same v1 installation.
func (p *Progress) CheckCluster(c report.Cluster) error {
	if p.Cluster.UID != c.UID {
		return fmt.Errorf("%w: the migration recorded in the cluster is of the cluster with kube-system UID %s, not %s (context %q): the cluster was replaced or restored",
			report.ErrPrecondition, p.Cluster.UID, c.UID, c.Context,
		)
	}
	if p.Cluster.Namespace != c.Namespace {
		return fmt.Errorf("%w: the migration recorded in the cluster is of the installation in namespace %s, not %s",
			report.ErrPrecondition, p.Cluster.Namespace, c.Namespace,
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
	if p != nil && p.State == StateRolledBack && phase != PhasePrepare {
		return fmt.Errorf("%w: the migration was rolled back; run prepare to start again", report.ErrPrecondition)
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

func needDone(p *Progress, phase, prev string) error {
	if p == nil || !p.PhaseDone(prev) {
		return fmt.Errorf("%w: %s needs %s done first", report.ErrPrecondition, phase, prev)
	}
	return nil
}

func checkFinalize(p *Progress, dropUnadopted bool) error {
	if err := needDone(p, PhaseFinalize, PhaseSwitch); err != nil || dropUnadopted {
		return err
	}
	var left []string
	for _, d := range p.Databases {
		if d.State != DBAdopted && d.State != DBDropped {
			left = append(left, d.Key())
		}
	}
	if len(left) > 0 {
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
		return fmt.Errorf("%w: rollback to v1 is not available: adoption started for %s",
			report.ErrPrecondition, strings.Join(past, ", "),
		)
	}
	return nil
}

// PastPointOfNoReturn returns the databases that went past the creation of
// their Instance, after which rollback to v1 isn't available.
func (p *Progress) PastPointOfNoReturn() []string {
	var past []string
	for _, d := range p.Databases {
		switch d.State {
		case DBAdopting, DBAdopted, DBVerificationFailed:
			past = append(past, d.Key())
			continue
		case DBv1, DBDropped:
		}
		ph, ok := p.Phases[AdoptScope(d.Namespace, d.Name)]
		if !ok {
			continue
		}
		for _, s := range ph.Steps {
			if s.ID == CreateInstanceStep && s.State != StepPending {
				past = append(past, d.Key())
				break
			}
		}
	}
	return past
}

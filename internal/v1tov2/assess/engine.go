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

package assess

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	goversion "github.com/hashicorp/go-version"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// csvSucceeded is the phase of a ClusterServiceVersion whose operator runs.
const csvSucceeded = "Succeeded"

const (
	remedyOperatorNotFound          = "Check the operator in v1: OLM installs it in each DB namespace with databases of its engine."
	remedyOperatorUpgradeInProgress = "Wait until OLM is done, with one ClusterServiceVersion of the operator left and Succeeded, " +
		remedyRunAgain
	remedyOperatorNotReady       = "Fix the operator in v1, so that OLM reports it as Succeeded, " + remedyRunAgain
	remedyOperatorVersionsDiffer = "In v1, upgrade the operator in the namespaces that are behind, so that each DB namespace " +
		"with databases of the engine runs the same minor version, " + remedyRunAgain
)

// checkOperators checks the engine's operator in each DB namespace with
// databases of the engine: the provider that takes the engine over replaces
// them all with one operator, so they must have settled on one minor
// version.
func checkOperators(in *Input, e inventory.Engine) []Finding {
	inv := in.Inventory
	namespaces := namespacesWith(inv, e)
	var out []Finding
	// settled are the operators, one per namespace, that OLM isn't
	// upgrading.
	settled := make([]inventory.Operator, 0, len(namespaces))
	for _, ns := range namespaces {
		ops := operatorsIn(inv, e, ns)
		out = append(out, checkOperatorIn(e, ns, ops)...)
		if len(ops) == 1 {
			settled = append(settled, ops[0])
		}
	}
	return append(out, checkOperatorMinors(e, settled)...)
}

// checkOperatorIn checks ops, the ClusterServiceVersions of the operator of
// e in the namespace ns.
func checkOperatorIn(e inventory.Engine, ns string, ops []inventory.Operator) []Finding {
	switch {
	case len(ops) == 0:
		msg := fmt.Sprintf("%s has databases of %s but no ClusterServiceVersion of %s, so the tool can't tell which version of the operator runs them.",
			ns, e, e.OperatorName(),
		)
		return []Finding{warning(OperatorNotFound, msg, remedyOperatorNotFound)}
	case len(ops) > 1:
		csvs := make([]string, 0, len(ops))
		for _, o := range ops {
			csvs = append(csvs, fmt.Sprintf("%s (%s)", o.CSV, phase(o.Phase)))
		}
		msg := fmt.Sprintf("OLM is upgrading %s in %s: it has the ClusterServiceVersions %s.", e.OperatorName(), ns, strings.Join(csvs, ", "))
		return []Finding{blocker(OperatorUpgradeInProgress, msg, remedyOperatorUpgradeInProgress)}
	case ops[0].Phase != csvSucceeded:
		msg := fmt.Sprintf("The ClusterServiceVersion %s of %s in %s is %s, not Succeeded.", ops[0].CSV, e.OperatorName(), ns, phase(ops[0].Phase))
		return []Finding{blocker(OperatorNotReady, msg, remedyOperatorNotReady)}
	default:
		return nil
	}
}

// checkOperatorMinors blocks if the settled operators of e run different
// minor versions.
func checkOperatorMinors(e inventory.Engine, settled []inventory.Operator) []Finding {
	minors := make(map[string]bool)
	for _, o := range settled {
		minors[minorOf(o.Version)] = true
	}
	if len(minors) < 2 {
		return nil
	}
	settled = slices.Clone(settled)
	slices.SortStableFunc(settled, func(a, b inventory.Operator) int { return compareVersions(a.Version, b.Version) })
	versions := make([]string, 0, len(settled))
	for _, o := range settled {
		versions = append(versions, o.Version+" in "+o.Namespace)
	}
	msg := fmt.Sprintf("%s runs different minor versions in the DB namespaces: %s. v2 runs one operator per engine for the whole cluster.",
		e.OperatorName(), strings.Join(versions, ", "),
	)
	return []Finding{blocker(OperatorVersionsDiffer, msg, remedyOperatorVersionsDiffer)}
}

// operatorVersions returns the versions of the operator of e in the DB
// namespaces with databases of e, sorted.
func operatorVersions(inv *inventory.Inventory, e inventory.Engine) []string {
	versions := []string{}
	for _, ns := range namespacesWith(inv, e) {
		for _, o := range operatorsIn(inv, e, ns) {
			versions = append(versions, o.Version)
		}
	}
	slices.SortFunc(versions, compareVersions)
	return slices.Compact(versions)
}

// namespacesWith returns the namespaces with databases of e, sorted.
func namespacesWith(inv *inventory.Inventory, e inventory.Engine) []string {
	dbs := inv.DatabasesOf(e)
	out := make([]string, 0, len(dbs))
	for _, db := range dbs {
		out = append(out, db.Namespace)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func operatorsIn(inv *inventory.Inventory, e inventory.Engine, namespace string) []inventory.Operator {
	var out []inventory.Operator
	for _, o := range inv.OperatorsOf(e) {
		if o.Namespace == namespace {
			out = append(out, o)
		}
	}
	return out
}

func phase(p string) string {
	if p == "" {
		return "without a phase"
	}
	return p
}

// minorOf returns the major.minor of version v, or v if it isn't a version.
func minorOf(v string) string {
	parsed, err := goversion.NewVersion(v)
	if err != nil {
		return v
	}
	s := parsed.Segments()
	return fmt.Sprintf("%d.%d", s[0], s[1])
}

// compareVersions compares two versions semantically, or as strings if
// either isn't a version.
func compareVersions(a, b string) int {
	va, errA := goversion.NewVersion(a)
	vb, errB := goversion.NewVersion(b)
	if errA != nil || errB != nil {
		return cmp.Compare(a, b)
	}
	return va.Compare(vb)
}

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
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// The checks of the provider releases chosen for the installation
// (providers.Select). Each does nothing without a choice.

// The remedies of the provider checks, or their parts; the rest of a remedy
// is the selection's advice.
const (
	remedyRunAssessAgain        = "Then run assess again."
	remedyUnusedProviderPin     = "Nothing to do. If the pin is meant for another engine, check its name."
	remedyProviderPinBelowFloor = "Unless you have checked that adoption works with this release, drop the pin. Adoption " +
		"with it may fail or change the databases."
	remedyNoProviderRelease = "Wait for a release of %s that meets every rule."
	remedyMonitoringOff     = "Or turn monitoring off for the database in v1, or pass --ignore-blocker=" +
		string(NoMonitoringRelease) + " to plan and the phases after it to migrate the database without its monitoring."
	remedyStorageExpansion = "v1 can grow the storage when its storage class allows volume expansion."
)

// ProviderInstallation returns what provider selection needs to know about
// inv: for each known engine in use, its databases and the version of its
// operator in their namespaces. Only operators OLM reports as Succeeded
// count, and only in namespaces with databases of the engine: an operator
// elsewhere goes away with v1, and one OLM is upgrading blocks on its own.
func ProviderInstallation(inv *inventory.Inventory) providers.Installation {
	inst := providers.Installation{Engines: make(map[providers.Extension]providers.Engine)}
	if inv.Release != nil {
		inst.V1Version = inv.Release.ChartVersion
	}
	for _, e := range inv.EnginesInUse() {
		if e.OperatorName() == "" {
			continue
		}
		eng := providers.Engine{Operators: make(map[string]string)}
		namespaces := make(map[string]bool)
		for _, db := range inv.DatabasesOf(e) {
			namespaces[db.Namespace] = true
			eng.Clusters = append(eng.Clusters, providers.Cluster{
				Namespace: db.Namespace,
				Name:      db.Name,
				Build:     db.EngineVersion,
				CRVersion: db.CRVersion,
				Monitored: db.MonitoringConfigName != "",
			})
		}
		for _, op := range inv.OperatorsOf(e) {
			if op.Phase != csvSucceeded || !namespaces[op.Namespace] {
				continue
			}
			if cur, ok := eng.Operators[op.Namespace]; !ok || compareVersions(op.Version, cur) > 0 {
				eng.Operators[op.Namespace] = op.Version
			}
		}
		inst.Engines[providers.Extension(e)] = eng
	}
	return inst
}

// chosenRelease returns the provider release chosen for e, or nil.
func chosenRelease(res *providers.Result, e inventory.Engine) *ProviderRelease {
	sel := res.Selection(providers.Extension(e))
	if sel == nil || sel.Chosen == nil {
		return nil
	}
	return &ProviderRelease{Name: sel.Name, Version: sel.Chosen.Version}
}

func checkUnusedProviderPins(in *Input) []Finding {
	if in.Providers == nil {
		return nil
	}
	var out []Finding
	for _, e := range providers.Extensions() {
		pin, ok := in.Providers.UnusedPins[e]
		if !ok {
			continue
		}
		unused := "no database uses " + string(e)
		if e == providers.PMM {
			unused = "no database is monitored"
		}
		msg := fmt.Sprintf("--provider %s=%s is ignored: %s.", e, pin, unused)
		out = append(out, warning(UnusedProviderPin, msg, remedyUnusedProviderPin))
	}
	return out
}

func checkMonitoringPinBelowFloor(in *Input) []Finding {
	return belowFloor(in.Providers.Selection(providers.PMM))
}

// checkProviderRelease blocks on an engine no provider release can take
// over.
func checkProviderRelease(in *Input, e inventory.Engine) []Finding {
	sel := in.Providers.Selection(providers.Extension(e))
	if sel == nil {
		return nil
	}
	if sel.Chosen != nil {
		return belowFloor(sel)
	}
	msg := fmt.Sprintf("No release of %s can take over the %s databases. %s", sel.Name, e, whyNot(sel))
	if sel.Pin != "" && len(sel.Candidates) > 0 {
		msg = fmt.Sprintf("%s %s, pinned with --provider %s=%s, can't take over the %s databases. %s",
			sel.Name, sel.Pin, sel.Extension, sel.Pin, e, whyNot(sel),
		)
	}
	return []Finding{blocker(NoProviderRelease, msg, remedyOf(sel, ""))}
}

// belowFloor warns about a pinned release below the adoption-ready floor,
// or with an adoption status the tool doesn't know.
func belowFloor(sel *providers.Selection) []Finding {
	if sel == nil || sel.Chosen == nil || (!sel.BelowFloor && sel.AdoptionStatus == "") {
		return nil
	}
	pinned := fmt.Sprintf("%s %s, pinned with --provider %s=%s,", sel.Name, sel.Chosen.Version, sel.Extension, sel.Pin)
	var why []string
	if sel.BelowFloor {
		floor := fmt.Sprintf("%s is the oldest release adoption is known to work with", sel.Floor.Version)
		if sel.Floor.Version == "" {
			floor = missing(sel.Floor.Needs)
		}
		why = append(why, "is below the adoption-ready floor: "+floor)
	}
	if sel.AdoptionStatus != "" {
		why = append(why, fmt.Sprintf("has the adoption status %q in the Plugin Hub index, which this version of the tool "+
			"doesn't know", sel.AdoptionStatus,
		))
	}
	remedy := remedyProviderPinBelowFloor
	if sel.BelowFloor && sel.Floor.PinRisk != "" {
		remedy += " " + sel.Floor.PinRisk
	}
	msg := fmt.Sprintf("%s %s.", pinned, strings.Join(why, ", and "))
	return []Finding{warning(ProviderPinBelowFloor, msg, remedy)}
}

// missing says what adoption still needs, when no release is adoption-ready:
// fixes of the extension, and of this tool.
func missing(fs []providers.Fix) string {
	var extension, tool []string
	for _, f := range fs {
		if f.Tool {
			tool = append(tool, f.String())
		} else {
			extension = append(extension, f.String())
		}
	}
	var parts []string
	if len(extension) > 0 {
		parts = append(parts, "no release has the fixes adoption needs yet: "+strings.Join(extension, " and "))
	}
	if len(tool) > 0 {
		parts = append(parts, "this version of the tool doesn't "+strings.Join(tool, " and "))
	}
	if len(parts) == 0 {
		return "no release is adoption-ready yet"
	}
	return strings.Join(parts, "; ")
}

// whyNot says why no release qualifies: how each release considered breaks
// the rules, with consecutive releases that break them alike together.
func whyNot(sel *providers.Selection) string {
	if len(sel.Candidates) == 0 {
		return capitalize(sel.Reason) + "."
	}
	var sentences []string
	for i := 0; i < len(sel.Candidates); {
		reasons := rejections(sel.Candidates[i])
		j := i + 1
		for j < len(sel.Candidates) && rejections(sel.Candidates[j]) == reasons {
			j++
		}
		sentences = append(sentences, fmt.Sprintf("%s: %s.", versionRange(sel.Candidates[i:j]), reasons))
		i = j
	}
	return strings.Join(sentences, " ")
}

func rejections(c providers.Candidate) string {
	s := make([]string, 0, len(c.Rejections))
	for _, r := range c.Rejections {
		s = append(s, r.Reason)
	}
	return strings.Join(s, "; ")
}

func versionRange(cs []providers.Candidate) string {
	switch len(cs) {
	case 1:
		return cs[0].Version
	case 2:
		return cs[0].Version + " and " + cs[1].Version
	default:
		return fmt.Sprintf("%s to %s (%d releases)", cs[0].Version, cs[len(cs)-1].Version, len(cs))
	}
}

// remedyOf joins the advice of sel, and more, into a remedy.
func remedyOf(sel *providers.Selection, more string) string {
	parts := slices.Clone(sel.Advice)
	if len(parts) == 0 {
		parts = append(parts, fmt.Sprintf(remedyNoProviderRelease, sel.Name))
	}
	if more != "" {
		parts = append(parts, more)
	}
	return strings.Join(append(parts, remedyRunAssessAgain), " ")
}

// joinAnd joins items as a list: "a", "a and b", "a, b and c".
func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// checkProviderClusterProblems blocks on the database when it is what keeps
// the release the engine's selection works from out of the running.
func checkProviderClusterProblems(in *Input, db *inventory.Database) []Finding {
	sel := in.Providers.Selection(providers.Extension(db.Engine))
	if sel == nil {
		return nil
	}
	var out []Finding
	for _, p := range sel.Clusters {
		if p.Namespace != db.Namespace || p.Name != db.Name {
			continue
		}
		code := EngineBuildNotBundled
		if p.Rule == providers.RuleCRVersion {
			code = CRVersionOutsideWindow
		}
		remedy := p.Remedy + " " + remedyRunAssessAgain
		out = append(out, blocker(code, p.Reason, remedy))
	}
	return out
}

// checkResourceMinimums blocks on a database whose engine the provider
// release wouldn't admit: the chosen one, or else the one the selection
// works from, or else the newest.
func checkResourceMinimums(in *Input, db *inventory.Database) []Finding {
	sel, version := admittingRelease(in, db)
	if sel == nil {
		return nil
	}
	m, ok := providers.ResourceMinimums(sel.Extension, version)
	if !ok {
		return nil
	}
	// What the release refuses is providers.Admit's to say, as for the
	// conversion; m only describes what it admits.
	cpu, memory, storage := db.Resources.Limits.CPU, db.Resources.Limits.Memory, db.Storage.Size
	refused := make(map[providers.AdmissionRule]bool)
	for _, r := range providers.Admit(sel.Extension, version, providers.Shape{
		Name: db.Name, CPU: &cpu, Memory: &memory, Storage: &storage,
	}) {
		refused[r.Rule] = true
	}

	var admits, has, raise []string
	check := func(rule providers.AdmissionRule, what string, value, minimum resource.Quantity) {
		if minimum.IsZero() {
			return
		}
		admits = append(admits, fmt.Sprintf("a %s of at least %s", what, minimum.String()))
		switch {
		case !refused[rule]:
			return
		case value.IsZero():
			has = append(has, "no "+what)
		default:
			has = append(has, fmt.Sprintf("a %s of %s", what, value.String()))
		}
		raise = append(raise, fmt.Sprintf("its %s to at least %s", what, minimum.String()))
	}
	check(providers.AdmitCPU, "CPU limit", cpu, m.CPU)
	check(providers.AdmitMemory, "memory limit", memory, m.Memory)
	check(providers.AdmitStorage, "storage size", storage, m.Storage)
	if len(has) == 0 {
		return nil
	}
	msg := fmt.Sprintf("%s %s admits an engine with %s; the database has %s.", sel.Name, version, joinAnd(admits), joinAnd(has))
	remedy := "In v1, raise " + joinAnd(raise) + "."
	if !m.Storage.IsZero() && db.Storage.Size.Cmp(m.Storage) < 0 {
		remedy += " " + remedyStorageExpansion
	}
	remedy += " " + remedyRunAssessAgain
	return []Finding{blocker(ResourcesBelowProviderMinimum, msg, remedy)}
}

// admittingRelease returns the selection of the engine of db and the
// release whose admission the checks hold db to: the chosen one, or else
// the one the selection works from, or else the newest. It returns nil
// without a selection.
func admittingRelease(in *Input, db *inventory.Database) (*providers.Selection, string) {
	sel := in.Providers.Selection(providers.Extension(db.Engine))
	if sel == nil {
		return nil, ""
	}
	version := sel.Basis
	switch {
	case sel.Chosen != nil:
		version = sel.Chosen.Version
	case version == "" && len(sel.Candidates) > 0:
		version = sel.Candidates[0].Version
	}
	return sel, version
}

// checkProviderAdmission blocks on a database the provider release, as for
// checkResourceMinimums, refuses as it is for anything but its resources,
// which checkResourceMinimums reports: the same rules the conversion
// refuses the database for at plan.
func checkProviderAdmission(in *Input, db *inventory.Database) []Finding {
	sel, version := admittingRelease(in, db)
	if sel == nil {
		return nil
	}
	shape := providers.Shape{Name: db.Name}
	if db.Replicas > 0 {
		shape.Members = &db.Replicas
	}
	if db.Sharding != nil {
		shape.ConfigServers = &db.Sharding.ConfigServerReplicas
	}
	release := sel.Name + " " + version
	var out []Finding
	for _, r := range providers.Admit(sel.Extension, version, shape) {
		var msg, remedy string
		switch r.Rule {
		case providers.AdmitNameFormat:
			msg = fmt.Sprintf("%s admits only a name that is an RFC 1035 label, and %s isn't one.", release, db.Name)
			remedy = "None in place: v1 can't rename a database. In v1, restore a backup of it into a new database whose name is an " +
				"RFC 1035 label: lower-case letters, digits and hyphens, starting with a letter."
		case providers.AdmitNameLength:
			msg = fmt.Sprintf("%s admits a name of at most %s characters, and %s has %d.", release, r.Want, db.Name, len(db.Name))
			remedy = fmt.Sprintf("None in place: v1 can't rename a database. In v1, restore a backup of it into a new database "+
				"whose name has at most %s characters.", r.Want,
			)
		case providers.AdmitMembers:
			msg = fmt.Sprintf("%s admits an odd number of members, and the database has %d.", release, db.Replicas)
			remedy = fmt.Sprintf("In v1, scale the database to %d or %d nodes.", db.Replicas-1, db.Replicas+1)
		case providers.AdmitConfigServersOdd:
			n := db.Sharding.ConfigServerReplicas
			msg = fmt.Sprintf("%s admits an odd number of config servers, and the database has %d.", release, n)
			remedy = fmt.Sprintf("In v1, scale the config servers to %d or %d.", n-1, n+1)
		case providers.AdmitConfigServersMin:
			msg = fmt.Sprintf("%s admits at least %s config servers when the shards have more than one member, and the database has %d.",
				release, r.Want, db.Sharding.ConfigServerReplicas,
			)
			remedy = fmt.Sprintf("In v1, scale the config servers to %s.", r.Want)
		case providers.AdmitCPU, providers.AdmitMemory, providers.AdmitStorage:
			// checkResourceMinimums reports them, all in one finding.
			continue
		}
		out = append(out, blocker(NotAdmittedByProvider, msg, remedy+" "+remedyRunAssessAgain))
	}
	return out
}

// checkMonitoringRelease blocks on a monitored database when no release of
// monitoring-pmm can take its monitoring over.
func checkMonitoringRelease(in *Input, db *inventory.Database) []Finding {
	sel := in.Providers.Selection(providers.PMM)
	if db.MonitoringConfigName == "" || sel == nil || sel.Chosen != nil || PMM2Monitored(in.Inventory, db) {
		// The monitoring of a PMM 2 server is blocked as PMM2Monitoring.
		return nil
	}
	msg := fmt.Sprintf("The database is monitored with MonitoringConfig %s, and no release of %s can take its monitoring over. %s",
		db.MonitoringConfigName, sel.Name, whyNot(sel),
	)
	return []Finding{blocker(NoMonitoringRelease, msg, remedyOf(sel, remedyMonitoringOff))}
}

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

// Package assess decides what blocks the upgrade of an OpenEverest v1
// installation to v2, and what to look out for, from its inventory.
//
// assess reads nothing itself. inventory.Discover reads the installation;
// Assess runs checks over the inventory. A check looks at the installation
// as a whole, at an engine, or at a database, and returns findings: each
// with a stable code, a severity, a message and a remedy. Any blocker blocks
// the upgrade.
package assess

import (
	"cmp"
	"slices"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/apihealth"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// Severity is how much a finding matters.
type Severity string

const (
	// Blocker means that the upgrade can't proceed until it is fixed.
	Blocker Severity = "blocker"
	// Warning means something to know, or to do, that doesn't stop the
	// upgrade.
	Warning Severity = "warning"
)

// Finding is something a check found.
type Finding struct {
	// Code says what was found, in a word that doesn't change between
	// releases of the tool, for scripts.
	Code     Code     `json:"code"`
	Severity Severity `json:"severity"`
	// Message says what was found, naming the objects involved.
	Message string `json:"message"`
	// Remedy says what to do about it, or that nothing can be done.
	Remedy string `json:"remedy"`
	// Ignored reports that --ignore-blocker ignored this blocker: it
	// doesn't block the upgrade.
	Ignored bool `json:"ignored,omitempty"`
}

func blocker(code Code, message, remedy string) Finding {
	return Finding{Code: code, Severity: Blocker, Message: message, Remedy: remedy}
}

func warning(code Code, message, remedy string) Finding {
	return Finding{Code: code, Severity: Warning, Message: message, Remedy: remedy}
}

// Assessment is what assess found: the payload of its report.
type Assessment struct {
	// Blocked reports whether anything blocks the upgrade: a blocker of the
	// installation, of an engine or of a database.
	Blocked bool `json:"blocked"`
	// Findings are about the installation as a whole.
	Findings []Finding `json:"findings"`
	// Engines are the engines of the databases, sorted.
	Engines []EngineResult `json:"engines"`
	// Databases are the databases, sorted by namespace and name.
	Databases []DatabaseResult `json:"databases"`
	// Providers is the choice of provider releases, with every release
	// considered and why it was or wasn't chosen.
	Providers *providers.Result `json:"providers,omitempty"`
	// PMMServers is what the PMM servers of the MonitoringConfigs in use
	// answered when asked their version, by namespace/name of the
	// MonitoringConfig.
	PMMServers map[string]PMMServer `json:"pmmServers,omitempty"`
	// APIHealth is what of the cluster's API was broken already.
	APIHealth *apihealth.Report `json:"apiHealth,omitempty"`
	// Names are the names that change, and those that stay, for this
	// installation: the rows of names.Table that apply to it.
	Names []names.Row `json:"names"`
	// Inventory is the installation, as read.
	Inventory *inventory.Inventory `json:"inventory"`
}

// EngineResult is what assess found about an engine: about its operators,
// and anything else that concerns every database of the engine.
type EngineResult struct {
	Engine inventory.Engine `json:"engine"`
	// OperatorVersions are the versions of the engine's operator in the DB
	// namespaces that have databases of the engine, sorted.
	OperatorVersions []string `json:"operatorVersions"`
	// Provider is the v2 provider release that takes the engine over, nil
	// when none can.
	Provider *ProviderRelease `json:"provider,omitempty"`
	Findings []Finding        `json:"findings"`
	// Blocked reports whether a blocker of the engine blocks the upgrade of
	// its databases.
	Blocked bool `json:"blocked"`
}

// DatabaseResult is what assess found about a database.
type DatabaseResult struct {
	Namespace     string           `json:"namespace"`
	Name          string           `json:"name"`
	Engine        inventory.Engine `json:"engine"`
	EngineVersion string           `json:"engineVersion"`
	CRVersion     string           `json:"crVersion,omitempty"`
	// Status is the status v1 reports for the database.
	Status string `json:"status"`
	// Provider is the v2 provider release that takes the database over, nil
	// until one is chosen.
	Provider *ProviderRelease `json:"provider,omitempty"`
	Findings []Finding        `json:"findings"`
	// Blocked reports whether a blocker of the database, or of its engine,
	// blocks its upgrade.
	Blocked bool `json:"blocked"`
}

// Key returns the database's namespace/name.
func (d *DatabaseResult) Key() string {
	return d.Namespace + "/" + d.Name
}

// ProviderRelease is a release of a v2 provider.
type ProviderRelease struct {
	// Name is the provider's name, the name of its chart, e.g.
	// provider-percona-xtradb-cluster.
	Name string `json:"name"`
	// Version is the version of the release, e.g. 0.5.1.
	Version string `json:"version"`
}

// Input is what assess decides on.
type Input struct {
	// Inventory is the v1 installation.
	Inventory *inventory.Inventory
	// ReleaseName is the name of the v1 Helm release the inventory looked
	// for, which it has as Inventory.Release if found; "" when it looked
	// for the release of v1's chart.
	ReleaseName string
	// Providers is the choice of provider releases for the inventory. Nil
	// skips the checks that depend on it, as when there is nothing to
	// choose.
	Providers *providers.Result
	// Ignore are the blockers to ignore, each Ignorable.
	Ignore []Code
	// PMMServers holds, by the namespace/name of their MonitoringConfig,
	// what the PMM servers answered when asked their version. A
	// MonitoringConfig missing wasn't asked: assess then judges from what
	// v1 recorded and from the databases' PMM clients.
	PMMServers map[string]PMMServer
	// APIHealth is what of the cluster's API is broken already; nil when it
	// wasn't checked.
	APIHealth *apihealth.Report
	// BufferPoolRules are the provider releases that refuse a PXC engine
	// whose buffer pool doesn't fit its memory. Nil gets
	// providers.DefaultBufferPoolRules.
	BufferPoolRules map[providers.Extension][]providers.BufferPoolRule
}

// PMMServer is what a PMM server answered when asked its version.
type PMMServer struct {
	// Version is the version it answered, e.g. 3.4.1.
	Version string `json:"version,omitempty"`
	// Error says why it didn't answer.
	Error string `json:"error,omitempty"`
}

// The checks, by what they look at. Each returns its findings, or none.
type (
	installationCheck func(in *Input) []Finding
	engineCheck       func(in *Input, e inventory.Engine) []Finding
	databaseCheck     func(in *Input, db *inventory.Database) []Finding
)

func installationChecks() []installationCheck {
	return []installationCheck{
		checkRelease,
		checkV1Version,
		checkDatabasesExist,
		checkDatabasesOutsideDBNamespaces,
		checkUnusedAzureBackupStorages,
		checkUnusedPMM2Monitoring,
		checkOrphanOperations,
		checkUnusedProviderPins,
		checkMonitoringPinBelowFloor,
		checkGitOps,
		checkAPIHealth,
	}
}

func engineChecks() []engineCheck {
	return []engineCheck{
		checkOperators,
		checkProviderRelease,
	}
}

func databaseChecks() []databaseCheck {
	return []databaseCheck{
		checkEngine,
		checkRunning,
		checkSplitHorizonDNS,
		checkAzureBackupStorage,
		checkGCSStorage,
		checkAzureBackups,
		checkGCSBackups,
		checkMonitoring,
		checkOperationsInProgress,
		checkProviderClusterProblems,
		checkResourceMinimums,
		checkProviderAdmission,
		checkBufferPool,
		checkMonitoringRelease,
	}
}

// Assess runs every check over in and returns what they found.
func Assess(in *Input) *Assessment {
	inv := in.Inventory
	a := &Assessment{
		Findings:   []Finding{},
		Engines:    []EngineResult{},
		Databases:  make([]DatabaseResult, 0, len(inv.Databases)),
		Providers:  in.Providers,
		PMMServers: in.PMMServers,
		APIHealth:  in.APIHealth,
		Names:      names.For(namesOf(inv)),
		Inventory:  inv,
	}
	for _, c := range installationChecks() {
		a.Findings = append(a.Findings, c(in)...)
	}
	for _, e := range inv.EnginesInUse() {
		if e.OperatorName() == "" {
			// An engine the tool doesn't know: checkEngine blocks its
			// databases.
			continue
		}
		r := EngineResult{
			Engine:           e,
			OperatorVersions: operatorVersions(inv, e),
			Provider:         chosenRelease(in.Providers, e),
			Findings:         []Finding{},
		}
		for _, c := range engineChecks() {
			r.Findings = append(r.Findings, c(in, e)...)
		}
		a.Engines = append(a.Engines, r)
	}
	for i := range inv.Databases {
		db := &inv.Databases[i]
		r := DatabaseResult{
			Namespace:     db.Namespace,
			Name:          db.Name,
			Engine:        db.Engine,
			EngineVersion: db.EngineVersion,
			CRVersion:     db.CRVersion,
			Status:        db.Status,
			Provider:      chosenRelease(in.Providers, db.Engine),
			Findings:      []Finding{},
		}
		for _, c := range databaseChecks() {
			r.Findings = append(r.Findings, c(in, db)...)
		}
		a.Databases = append(a.Databases, r)
	}
	a.ignore(in.Ignore)
	a.settle()
	return a
}

// Ignored returns the codes of the blockers that were ignored, sorted.
func (a *Assessment) Ignored() []Code {
	var out []Code
	add := func(fs []Finding) {
		for _, f := range fs {
			if f.Ignored && !slices.Contains(out, f.Code) {
				out = append(out, f.Code)
			}
		}
	}
	add(a.Findings)
	for _, e := range a.Engines {
		add(e.Findings)
	}
	for _, d := range a.Databases {
		add(d.Findings)
	}
	slices.Sort(out)
	return out
}

// Count returns the number of findings of severity s, of the installation,
// the engines and the databases.
func (a *Assessment) Count(s Severity) int {
	n := count(a.Findings, s)
	for _, e := range a.Engines {
		n += count(e.Findings, s)
	}
	for _, d := range a.Databases {
		n += count(d.Findings, s)
	}
	return n
}

// ignore marks the blockers of the codes ignore as ignored, if Ignorable.
func (a *Assessment) ignore(ignore []Code) {
	mark := func(fs []Finding) {
		for i := range fs {
			if fs[i].Severity == Blocker && Ignorable(fs[i].Code) && slices.Contains(ignore, fs[i].Code) {
				fs[i].Ignored = true
			}
		}
	}
	mark(a.Findings)
	for i := range a.Engines {
		mark(a.Engines[i].Findings)
	}
	for i := range a.Databases {
		mark(a.Databases[i].Findings)
	}
}

// count counts the findings of severity s, but the ignored blockers.
func count(fs []Finding, s Severity) int {
	n := 0
	for _, f := range fs {
		if f.Severity == s && !f.Ignored {
			n++
		}
	}
	return n
}

// settle lists the blockers of every result before its warnings, and works
// out what is blocked.
func (a *Assessment) settle() {
	bySeverity := func(x, y Finding) int {
		return cmp.Compare(severityRank(x.Severity), severityRank(y.Severity))
	}
	slices.SortStableFunc(a.Findings, bySeverity)
	a.Blocked = hasBlocker(a.Findings)

	blockedEngines := make(map[inventory.Engine]bool)
	for i := range a.Engines {
		e := &a.Engines[i]
		slices.SortStableFunc(e.Findings, bySeverity)
		e.Blocked = hasBlocker(e.Findings)
		blockedEngines[e.Engine] = e.Blocked
		a.Blocked = a.Blocked || e.Blocked
	}
	for i := range a.Databases {
		d := &a.Databases[i]
		slices.SortStableFunc(d.Findings, bySeverity)
		d.Blocked = hasBlocker(d.Findings) || blockedEngines[d.Engine]
		a.Blocked = a.Blocked || d.Blocked
	}
}

func severityRank(s Severity) int {
	if s == Blocker {
		return 0
	}
	return 1
}

func hasBlocker(fs []Finding) bool {
	return slices.ContainsFunc(fs, func(f Finding) bool { return f.Severity == Blocker && !f.Ignored })
}

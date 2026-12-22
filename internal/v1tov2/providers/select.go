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

package providers

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/blang/semver/v4"
	"helm.sh/helm/v3/pkg/chart"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/contract"
)

// Installation is what selection needs to know about the v1 installation.
type Installation struct {
	// V1Version is the version of the v1 Helm release, such as 1.17.1.
	V1Version string
	// Engines holds what v1 runs of each engine. An engine without clusters
	// gets no provider.
	Engines map[Extension]Engine
}

// Engine is what v1 runs of an engine.
type Engine struct {
	// Operators maps DB namespaces to the version of the engine's operator
	// OLM installed there. Only the namespaces of Clusters count: one with
	// an operator but no clusters of the engine doesn't constrain the
	// choice, since v2 takes over clusters, not operators.
	Operators map[string]string
	Clusters  []Cluster
}

// Cluster is a database cluster.
type Cluster struct {
	Namespace string
	Name      string
	// Build is the engine build the cluster runs: the DatabaseCluster's
	// spec.engine.version, such as 8.0.42-33.1.
	Build string
	// CRVersion is the crVersion of the cluster's Percona custom resource.
	CRVersion string
	// Monitored is set when the cluster sends metrics to PMM.
	Monitored bool
}

func (c Cluster) key() string {
	return c.Namespace + "/" + c.Name
}

// Options tune Select.
type Options struct {
	// Window is the contract window of the target core. It defaults to
	// CoreWindow.
	Window *contract.Window
	// Pins maps extensions to the release --provider pins them to.
	Pins map[Extension]string
	// Floors defaults to DefaultFloors.
	Floors map[Extension]Floor
	// V1Releases defaults to DefaultV1Releases.
	V1Releases []V1Release
	// OperatorMinorSkew maps engines to how many operator minors ahead of
	// v1's a release may bundle. It defaults to DefaultOperatorMinorSkew;
	// an engine it leaves out gets 0.
	OperatorMinorSkew map[Extension]int
}

// CoreWindow returns the contract window of the core this tool is built
// from, which is the core it installs.
func CoreWindow() contract.Window {
	return contract.Window{Min: contract.MinVersion, Current: contract.Version}
}

// Rule names a rule a release must meet.
type Rule string

// The rules, in the order of the package documentation.
const (
	// RuleContract is rule 1: the release runs on the target core.
	RuleContract Rule = "ContractWindow"
	// RuleOperator is rule 2: the release bundles the operator v1 runs.
	RuleOperator Rule = "OperatorVersion"
	// RuleCRVersion is rule 3: every cluster's crVersion is inside the
	// window of the operator the release bundles.
	RuleCRVersion Rule = "CRVersionWindow"
	// RuleBuilds is rule 4: the release has a bundle for every engine build
	// in use.
	RuleBuilds Rule = "EngineBuilds"
	// RuleFloor is rule 5: the release is at or above the adoption-ready
	// floor.
	RuleFloor Rule = "AdoptionFloor"
	// RuleAdoptionStatus is rule 6: the Plugin Hub index doesn't mark the
	// release broken for adoption. A pin doesn't bypass it.
	RuleAdoptionStatus Rule = "AdoptionStatus"
)

// Result is the outcome of Select.
type Result struct {
	Index    IndexInfo      `json:"index"`
	Contract ContractWindow `json:"contract"`
	// Selections holds one Selection per extension in use, in the order of
	// Extensions.
	Selections []Selection `json:"selections"`
	// UnusedPins are the pins of extensions nothing needs, which are
	// ignored.
	UnusedPins map[Extension]string `json:"unusedPins,omitempty"`
}

// IndexInfo says which index was read.
type IndexInfo struct {
	Source      string `json:"source"`
	GeneratedAt string `json:"generatedAt,omitempty"`
}

// ContractWindow is the contract window of the target core.
type ContractWindow struct {
	Min     string `json:"min"`
	Current string `json:"current"`
}

// Blocked reports whether an extension in use has no release.
func (r *Result) Blocked() bool {
	return slices.ContainsFunc(r.Selections, func(s Selection) bool { return s.Chosen == nil })
}

// Selection returns the selection for e, or nil when nothing needs e.
func (r *Result) Selection(e Extension) *Selection {
	if r == nil {
		return nil
	}
	for i := range r.Selections {
		if r.Selections[i].Extension == e {
			return &r.Selections[i]
		}
	}
	return nil
}

// Errors returns the errors of the selections that could not be completed.
func (r *Result) Errors() error {
	var errs []error
	for _, s := range r.Selections {
		if s.Error != "" {
			errs = append(errs, fmt.Errorf("choose a release of %s: %s", s.Name, s.Error))
		}
	}
	return errors.Join(errs...)
}

// Selection is the release chosen for an extension, and why.
type Selection struct {
	Extension Extension `json:"extension"`
	// Name is the extension as users see it, whether a release is chosen
	// or not: the name of its chart, e.g. provider-percona-xtradb-cluster.
	// Every message of the selection names the extension so.
	Name string `json:"name"`
	// Entry is the extension's entry in the index, e.g.
	// percona-xtradb-cluster.
	Entry string `json:"entry"`
	Floor Floor  `json:"floor"`
	// OperatorMinorSkew is how many operator minors ahead of v1's the
	// release may bundle.
	OperatorMinorSkew int `json:"operatorMinorSkew,omitempty"`
	// Pin is the release --provider pinned.
	Pin string `json:"pin,omitempty"`
	// Chosen is the release chosen, or nil when none qualifies.
	Chosen *Release `json:"chosen,omitempty"`
	// BelowFloor is set when Chosen, a pinned release, is below Floor.
	BelowFloor bool `json:"belowFloor,omitempty"`
	// AdoptionStatus is the adoption status of Chosen, a pinned release,
	// when the Plugin Hub index gives it one this version of the tool
	// doesn't know.
	AdoptionStatus string `json:"adoptionStatus,omitempty"`
	// Reason says why Chosen was chosen, or why there is none.
	Reason string `json:"reason"`
	// Candidates lists the releases considered, newest first, down to the
	// one chosen.
	Candidates []Candidate `json:"candidates,omitempty"`
	Warnings   []string    `json:"warnings,omitempty"`
	// Basis is the version of the release that Advice and Clusters work
	// from when no release qualifies: the newest one that runs on the target
	// core and is adoption-ready, or the pinned one. It is empty when there
	// is none.
	Basis string `json:"basis,omitempty"`
	// Clusters lists the clusters that keep Basis from qualifying under
	// rules 3 and 4, and what to do about each.
	Clusters []ClusterProblem `json:"clusters,omitempty"`
	// Advice says what to do when no release qualifies.
	Advice []string `json:"advice,omitempty"`
	// Error is set when a release could not be checked, which stops the
	// selection: an older release might otherwise be chosen over a newer
	// one that qualifies.
	Error string `json:"error,omitempty"`
}

// Summary describes the selection in a line.
func (s Selection) Summary() string {
	if s.Chosen != nil {
		return fmt.Sprintf("%s %s: %s", s.Name, s.Chosen.Version, s.Reason)
	}
	return fmt.Sprintf("%s: %s", s.Name, s.Reason)
}

// Release is a chosen release.
type Release struct {
	Version string `json:"version"`
	// Chart is the OCI reference of the chart, without the version.
	Chart           string `json:"chart"`
	Digest          string `json:"digest,omitempty"`
	ContractVersion string `json:"contractVersion,omitempty"`
	// OperatorVersion is the version of the Percona operator it bundles.
	OperatorVersion string `json:"operatorVersion,omitempty"`
}

// Candidate is a release that was considered.
type Candidate struct {
	Version         string `json:"version"`
	ContractVersion string `json:"contractVersion,omitempty"`
	// OperatorVersion is set when the chart was read.
	OperatorVersion string `json:"operatorVersion,omitempty"`
	// Rejections lists the rules the release breaks; empty when it
	// qualifies. Rules 2 to 4 are only checked for a release that meets
	// rules 1, 5 and 6, to read no chart that is rejected anyway.
	Rejections []Rejection `json:"rejections,omitempty"`
}

// Rejection is a rule a release breaks, and how.
type Rejection struct {
	Rule   Rule   `json:"rule"`
	Reason string `json:"reason"`
}

// ClusterProblem is how a cluster keeps a release from qualifying.
type ClusterProblem struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Rule is RuleCRVersion or RuleBuilds.
	Rule Rule `json:"rule"`
	// Reason says how the cluster breaks the rule.
	Reason string `json:"reason"`
	// Remedy says what to do about it.
	Remedy string `json:"remedy"`
}

// Select chooses a release for every extension inst uses, from the releases
// idx lists, reading their charts from charts.
func Select(ctx context.Context, inst Installation, idx *Index, charts ChartSource, opts Options) (*Result, error) {
	if idx == nil {
		return nil, errors.New("select provider releases: no index")
	}
	if charts == nil {
		return nil, errors.New("select provider releases: no chart source")
	}
	if err := validate(inst, opts); err != nil {
		return nil, fmt.Errorf("select provider releases: %w", err)
	}
	s := &selector{
		inst:       inst,
		idx:        idx,
		charts:     charts,
		window:     CoreWindow(),
		pins:       opts.Pins,
		floors:     opts.Floors,
		v1Releases: opts.V1Releases,
		skew:       opts.OperatorMinorSkew,
	}
	if opts.Window != nil {
		s.window = *opts.Window
	}
	if s.floors == nil {
		s.floors = DefaultFloors()
	}
	if s.v1Releases == nil {
		s.v1Releases = DefaultV1Releases()
	}
	if s.skew == nil {
		s.skew = DefaultOperatorMinorSkew()
	}

	res := &Result{
		Index:    IndexInfo{Source: idx.Source, GeneratedAt: idx.Metadata.GeneratedAt},
		Contract: ContractWindow{Min: s.window.Min, Current: s.window.Current},
	}
	for _, e := range Extensions() {
		if !s.inUse(e) {
			if pin, ok := s.pins[e]; ok {
				if res.UnusedPins == nil {
					res.UnusedPins = make(map[Extension]string)
				}
				res.UnusedPins[e] = pin
			}
			continue
		}
		res.Selections = append(res.Selections, s.selectOne(ctx, e))
	}
	return res, nil
}

func validate(inst Installation, opts Options) error {
	var errs []error
	for e := range inst.Engines {
		if !e.isEngine() {
			errs = append(errs, fmt.Errorf("%q is not an engine", e))
		}
	}
	for e, v := range opts.Pins {
		if _, ok := e.info(); !ok {
			errs = append(errs, fmt.Errorf("pin of unknown extension %q", e))
		}
		if _, err := semver.Parse(v); err != nil {
			errs = append(errs, fmt.Errorf("pin %s=%s: %w", e, v, err))
		}
	}
	for e, n := range opts.OperatorMinorSkew {
		if !e.isEngine() {
			errs = append(errs, fmt.Errorf("operator minor skew of %q, which is not an engine", e))
		}
		if n < 0 {
			errs = append(errs, fmt.Errorf("operator minor skew of %s is %d, below 0", e, n))
		}
	}
	return errors.Join(errs...)
}

type selector struct {
	inst       Installation
	idx        *Index
	charts     ChartSource
	window     contract.Window
	pins       map[Extension]string
	floors     map[Extension]Floor
	v1Releases []V1Release
	skew       map[Extension]int
}

func (s *selector) inUse(e Extension) bool {
	if e.isEngine() {
		return len(s.inst.Engines[e].Clusters) > 0
	}
	for _, eng := range s.inst.Engines {
		if slices.ContainsFunc(eng.Clusters, func(c Cluster) bool { return c.Monitored }) {
			return true
		}
	}
	return false
}

// evaluation is a candidate and what was learnt checking it.
type evaluation struct {
	candidate Candidate
	release   release
	// chartChecked is set when rules 2 to 4 were checked.
	chartChecked bool
	operator     *semver.Version
	builds       map[string][]string
	warnings     []string
	// belowFloor is set for a pinned release below the floor.
	belowFloor bool
	// adoptionStatus is the adoption status, unknown to the tool, of a
	// pinned release.
	adoptionStatus string
}

func (ev *evaluation) reject(r Rule, reason string) {
	ev.candidate.Rejections = append(ev.candidate.Rejections, Rejection{Rule: r, Reason: reason})
}

func (s *selector) selectOne(ctx context.Context, e Extension) Selection {
	info, _ := e.info()
	sel := Selection{Extension: e, Name: info.name, Entry: info.entry, Floor: s.floors[e], OperatorMinorSkew: s.skew[e]}
	releases, ok := s.releasesOf(e, info, &sel)
	if !ok {
		return sel
	}

	var evals []evaluation
	for _, r := range releases {
		ev, err := s.evaluate(ctx, e, info, r, sel.Pin != "")
		if err != nil {
			sel.Reason = fmt.Sprintf("%s %s could not be checked", info.name, r.Version)
			sel.Error = err.Error()
			return sel
		}
		evals = append(evals, ev)
		sel.Candidates = append(sel.Candidates, ev.candidate)
		sel.Warnings = append(sel.Warnings, ev.warnings...)
		if len(ev.candidate.Rejections) == 0 {
			sel.Chosen = &Release{
				Version:         r.Version,
				Chart:           r.ref,
				Digest:          r.Digest,
				ContractVersion: r.ContractVersion,
				OperatorVersion: ev.candidate.OperatorVersion,
			}
			sel.BelowFloor = ev.belowFloor
			sel.AdoptionStatus = ev.adoptionStatus
			break
		}
	}

	switch {
	case sel.Chosen != nil && sel.Pin != "":
		sel.Reason = fmt.Sprintf("pinned with --provider %s=%s", e, sel.Pin)
	case sel.Chosen != nil && len(evals) == 1:
		sel.Reason = "the newest release, and it meets every rule"
	case sel.Chosen != nil:
		sel.Reason = "the newest release that meets every rule; " +
			plural(len(evals)-1, "newer release doesn't", "newer releases don't")
		for _, ev := range evals {
			if !ev.breaks(RuleAdoptionStatus) {
				continue
			}
			verdict := "can't be used"
			if ev.release.Adoption.Unknown() {
				verdict = "isn't chosen"
			}
			sel.Reason += fmt.Sprintf("; %s %s %s: %s", info.name, ev.release.Version, verdict, ev.release.Adoption)
		}
	case sel.Pin != "":
		sel.Reason = "the pinned release does not meet every rule"
		s.explain(e, info, &sel, evals)
	default:
		sel.Reason = "no release meets every rule"
		s.explain(e, info, &sel, evals)
	}
	return sel
}

// releasesOf returns the releases to consider for e, newest first: the
// pinned one, or those of the default channel. When there are none, it says
// why in sel and returns false.
func (s *selector) releasesOf(e Extension, info extensionInfo, sel *Selection) ([]release, bool) {
	entry, ok := s.idx.entry(info.entry)
	if !ok || entry.Type != info.entryType {
		sel.Reason = fmt.Sprintf("the index has no %s named %s", info.entryType, info.entry)
		sel.Advice = []string{"Read an index that lists it with --index."}
		return nil, false
	}
	releases := entry.releases(false)
	if pin, pinned := s.pins[e]; pinned {
		sel.Pin = pin
		all := entry.releases(true)
		i := slices.IndexFunc(all, func(r release) bool { return r.Version == pin })
		if i < 0 {
			sel.Reason = fmt.Sprintf("the pinned release %s is not in the index", pin)
			sel.Advice = []string{fmt.Sprintf("Pin a release the index lists: %s.", versions(all))}
			return nil, false
		}
		releases = all[i : i+1]
	}
	if len(releases) == 0 {
		sel.Reason = "the index lists no release of " + info.entry
		sel.Advice = []string{"Read an index that lists its releases with --index."}
		return nil, false
	}
	return releases, true
}

// evaluate checks a release against the rules. Rules 1, 5 and 6 come from
// the index; only a release that meets them has its chart read for rules 2
// to 4.
func (s *selector) evaluate(ctx context.Context, e Extension, info extensionInfo, r release, pinned bool) (evaluation, error) {
	ev := evaluation{
		release:   r,
		candidate: Candidate{Version: r.Version, ContractVersion: r.ContractVersion},
	}
	if res := s.window.Check(r.ContractVersion); res.Status != metav1.ConditionTrue {
		ev.reject(RuleContract, s.contractReason(info, res, r.ContractVersion))
	}
	switch a := r.Adoption; {
	case a.Broken():
		ev.reject(RuleAdoptionStatus, a.String())
	case a.Unknown() && pinned:
		ev.adoptionStatus = a.Status
		ev.warnings = append(ev.warnings, fmt.Sprintf(
			"%s %s is pinned although the Plugin Hub index gives it the adoption status %q, which this version of the "+
				"tool doesn't know; adoption may fail or change the clusters",
			info.name, r.Version, a.Status,
		))
	case a.Unknown():
		ev.reject(RuleAdoptionStatus, a.String())
	}
	if why := s.floors[e].check(r.version); why != "" {
		if pinned {
			ev.belowFloor = true
			ev.warnings = append(ev.warnings, fmt.Sprintf(
				"%s %s is pinned below the adoption-ready floor: %s; adoption may fail or change the clusters",
				info.name, r.Version, why,
			))
		} else {
			ev.reject(RuleFloor, why)
		}
	}
	// TODO(#3915): monitoring-pmm has neither an operator nor a version
	// catalog, so only rules 1, 5 and 6 apply to it. Converting PMM monitoring
	// may add checks, such as the providers' support for its agent version.
	if len(ev.candidate.Rejections) > 0 || !e.isEngine() {
		return ev, nil
	}

	ch, err := s.charts.Chart(ctx, r.ref, r.Version, r.Digest)
	if err != nil {
		return ev, err
	}
	s.checkChart(&ev, e, info, ch)
	return ev, nil
}

// contractReason says why a release stamped with contractVersion breaks
// rule 1, res being the outcome of checking it.
func (s *selector) contractReason(info extensionInfo, res contract.Result, contractVersion string) string {
	if res.Reason != contract.ReasonUnversioned {
		return contract.Message(res, contractVersion, s.window)
	}
	why := "does not declare the OpenEverest it was built for: it predates contract stamping"
	if info.stamping != "" {
		why += " (" + info.stamping + ")"
	}
	return why
}

// checkChart checks rules 2 to 4 against the chart of a release.
func (s *selector) checkChart(ev *evaluation, e Extension, info extensionInfo, ch *chart.Chart) {
	ev.chartChecked = true
	eng := s.inst.Engines[e]

	op, err := operatorVersion(ch, info.operatorChart)
	if err == nil {
		var v semver.Version
		if v, err = semver.ParseTolerant(op); err == nil {
			ev.operator = &v
			ev.candidate.OperatorVersion = op
		} else {
			err = fmt.Errorf("the %s operator it bundles has the version %q, which is not SemVer", info.operator, op)
		}
	}
	if err != nil {
		ev.reject(RuleOperator, err.Error())
	} else {
		if why := operatorMismatch(info, eng, *ev.operator, s.skew[e]); why != "" {
			ev.reject(RuleOperator, why)
		}
		if why := crVersionsOutside(info, eng, *ev.operator); why != "" {
			ev.reject(RuleCRVersion, why)
		}
	}

	builds, err := engineBuilds(ch, info.engineComponent)
	if err != nil {
		ev.reject(RuleBuilds, err.Error())
		return
	}
	ev.builds = builds
	if why := missingBuilds(eng, builds); why != "" {
		ev.reject(RuleBuilds, why)
	}
}

// operatorGroup is the DB namespaces that run the same operator version.
type operatorGroup struct {
	version    string
	namespaces []string
}

// operatorGroups groups the namespaces of the clusters of eng by the
// version of the operator they run, oldest first. A namespace with no
// operator version recorded has the version "". Namespaces without clusters
// of the engine don't count: v2 takes over clusters, not operators, and the
// v1 operator of such a namespace goes with OLM, whatever its version.
func operatorGroups(eng Engine) []operatorGroup {
	byVersion := make(map[string][]string)
	seen := make(map[string]bool)
	for _, c := range eng.Clusters {
		if ns := c.Namespace; !seen[ns] {
			seen[ns] = true
			byVersion[eng.Operators[ns]] = append(byVersion[eng.Operators[ns]], ns)
		}
	}
	groups := make([]operatorGroup, 0, len(byVersion))
	for v, nss := range byVersion {
		slices.Sort(nss)
		groups = append(groups, operatorGroup{version: v, namespaces: nss})
	}
	slices.SortFunc(groups, func(a, b operatorGroup) int { return compareVersions(a.version, b.version) })
	return groups
}

// operatorMismatch says how the namespaces of eng break rule 2 for an
// operator of version op, skew minors ahead of v1's at most, or returns "".
func operatorMismatch(info extensionInfo, eng Engine, op semver.Version, skew int) string {
	var problems []string
	for _, g := range operatorGroups(eng) {
		v, err := semver.ParseTolerant(g.version)
		switch {
		case g.version == "":
			problems = append(problems, fmt.Sprintf("the version v1 runs in %s is unknown", namespaces(g.namespaces)))
		case err != nil:
			problems = append(problems, fmt.Sprintf("v1 runs %q in %s, which is not SemVer", g.version, namespaces(g.namespaces)))
		case operatorTakesOver(op, v, skew):
		case minorOf(v) == minorOf(op):
			problems = append(problems, fmt.Sprintf("v1 runs the later patch %s in %s", g.version, namespaces(g.namespaces)))
		default:
			problems = append(problems, fmt.Sprintf("v1 runs %s in %s", g.version, namespaces(g.namespaces)))
		}
	}
	if len(problems) == 0 {
		return ""
	}
	return fmt.Sprintf("bundles the %s operator %s, but %s", info.operator, op, strings.Join(problems, "; "))
}

// crVersionsOutside says which clusters of eng break rule 3 for an operator
// of version op, or returns "".
func crVersionsOutside(info extensionInfo, eng Engine, op semver.Version) string {
	window := crVersionWindow(op, info.lastMinors)
	var problems []string
	for _, c := range sortedClusters(eng.Clusters) {
		if c.CRVersion == "" {
			problems = append(problems, c.key()+" has none")
			continue
		}
		v, err := semver.ParseTolerant(c.CRVersion)
		if err != nil || !slices.Contains(window, minorOf(v)) {
			problems = append(problems, fmt.Sprintf("%s is at %s", c.key(), c.CRVersion))
		}
	}
	if len(problems) == 0 {
		return ""
	}
	return fmt.Sprintf("the %s operator %s manages crVersion %s, but %s",
		info.operator, op, windowString(window), strings.Join(problems, ", "),
	)
}

// missingBuilds says which engine builds of eng break rule 4 for a catalog
// with builds, or returns "".
func missingBuilds(eng Engine, builds map[string][]string) string {
	missing := buildsMissing(eng, builds)
	if len(missing) == 0 {
		return ""
	}
	parts := make([]string, 0, len(missing))
	for _, m := range missing {
		parts = append(parts, fmt.Sprintf("%s (%s)", buildName(m.build), strings.Join(m.clusters, ", ")))
	}
	return "no bundle for " + strings.Join(parts, ", ")
}

// missingBuild is an engine build a catalog has no bundle for, and the
// clusters that run it.
type missingBuild struct {
	build    string
	clusters []string
}

func buildsMissing(eng Engine, builds map[string][]string) []missingBuild {
	byBuild := make(map[string][]string)
	for _, c := range sortedClusters(eng.Clusters) {
		if _, ok := builds[c.Build]; !ok || c.Build == "" {
			byBuild[c.Build] = append(byBuild[c.Build], c.key())
		}
	}
	out := make([]missingBuild, 0, len(byBuild))
	for b, cs := range byBuild {
		out = append(out, missingBuild{build: b, clusters: cs})
	}
	slices.SortFunc(out, func(a, b missingBuild) int { return compareVersions(a.build, b.build) })
	return out
}

func buildName(b string) string {
	if b == "" {
		return "an unknown build"
	}
	return b
}

func sortedClusters(cs []Cluster) []Cluster {
	out := slices.Clone(cs)
	slices.SortFunc(out, func(a, b Cluster) int { return strings.Compare(a.key(), b.key()) })
	return out
}

// compareVersions orders engine builds and operator versions: by their
// numbers, part by part, then as strings. 8.0.42-33.1 sorts before
// 8.0.44-35.1, and 14.20-2 before 14.22-1.
func compareVersions(a, b string) int {
	na, nb := versionNumbers(a), versionNumbers(b)
	if c := slices.Compare(na, nb); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// versionNumbers returns the numbers of an engine build: those of its
// upstream version, padded to three, then those of its build suffix.
func versionNumbers(v string) []uint64 {
	upstream, suffix, _ := strings.Cut(v, "-")
	nums := numbers(upstream)
	for len(nums) < 3 {
		nums = append(nums, 0)
	}
	return append(nums, numbers(suffix)...)
}

func numbers(s string) []uint64 {
	var out []uint64
	for f := range strings.FieldsFuncSeq(s, func(r rune) bool { return r < '0' || r > '9' }) {
		n, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			n = math.MaxUint64
		}
		out = append(out, n)
	}
	return out
}

func versions(rs []release) string {
	s := make([]string, 0, len(rs))
	for _, r := range rs {
		if !slices.Contains(s, r.Version) {
			s = append(s, r.Version)
		}
	}
	return strings.Join(s, ", ")
}

func namespaces(nss []string) string {
	if len(nss) == 1 {
		return "namespace " + nss[0]
	}
	return "namespaces " + strings.Join(nss, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

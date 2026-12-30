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
	"fmt"
	"slices"
	"strings"

	"github.com/blang/semver/v4"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// explain says in sel why no release in evals qualifies and what to do. It
// works from the basis: the newest release that runs on the target core and
// is adoption-ready, the one the installation can most easily move to, and
// otherwise from rules 1, 5 and 6.
func (s *selector) explain(e Extension, info extensionInfo, sel *Selection, evals []evaluation) {
	if i := slices.IndexFunc(evals, func(ev evaluation) bool { return ev.chartChecked }); i >= 0 {
		sel.Basis = evals[i].release.Version
		sel.Clusters = clusterProblems(info, s.inst.Engines[e], &evals[i])
	}
	sel.Advice = s.advise(e, info, evals)
}

// advise says what to do when no release in evals qualifies.
func (s *selector) advise(e Extension, info extensionInfo, evals []evaluation) []string {
	var advice []string
	if i := slices.IndexFunc(evals, func(ev evaluation) bool { return ev.chartChecked }); i >= 0 {
		ev := evals[i]
		eng := s.inst.Engines[e]
		for _, r := range ev.candidate.Rejections {
			switch r.Rule {
			case RuleOperator:
				advice = append(advice, s.operatorAdvice(e, info, ev)...)
			case RuleCRVersion:
				advice = append(advice, crVersionAdvice(info, eng, ev)...)
			case RuleBuilds:
				advice = append(advice, buildsAdvice(info, eng, ev)...)
			case RuleContract, RuleFloor, RuleAdoptionStatus:
			}
		}
	} else {
		advice = s.adviseUnreachable(e, info, evals)
	}
	if s.pins[e] != "" {
		advice = append(advice, fmt.Sprintf("Or pin another release of %s, or drop --provider %s to let the tool choose.", info.name, e))
	}
	return advice
}

// adviseUnreachable advises when every release breaks rule 1, 5 or 6.
func (s *selector) adviseUnreachable(e Extension, info extensionInfo, evals []evaluation) []string {
	var advice []string
	if a := s.contractAdvice(info, evals); a != "" {
		advice = append(advice, a)
	}
	advice = append(advice, adoptionAdvice(e, info, evals)...)
	// The floor holds the extension back only when every release is below
	// it.
	if slices.ContainsFunc(evals, func(ev evaluation) bool { return !ev.breaks(RuleFloor) }) {
		return advice
	}
	switch f := s.floors[e]; {
	case f.Version != "":
		advice = append(advice, fmt.Sprintf("Wait for a release of %s at %s or later, the first release adoption works with.",
			info.name, f.Version,
		))
	default:
		if needs := f.needs(false); needs != "" {
			advice = append(advice, fmt.Sprintf(
				"No release of %s has the fixes adoption needs yet: %s. Wait for one, and for a version of this tool that accepts it.",
				info.name, needs,
			))
		}
		if needs := f.needs(true); needs != "" {
			advice = append(advice, fmt.Sprintf(
				"No release of %s can help yet: this version of the tool doesn't %s. Wait for a version of the tool that does.",
				info.name, needs,
			))
		}
		if len(f.Needs) == 0 {
			advice = append(advice, fmt.Sprintf("No release of %s is adoption-ready yet. Wait for one, and for a version of this tool that accepts it.",
				info.name,
			))
		}
	}
	// A pin bypasses the floor, which helps only a release that runs on the
	// target core and that the index doesn't mark broken for adoption.
	if i := slices.IndexFunc(evals, func(ev evaluation) bool {
		return !ev.breaks(RuleContract) && !ev.release.Adoption.Broken()
	}); i >= 0 {
		advice = append(advice, fmt.Sprintf(
			"To migrate anyway with a release that isn't adoption-ready, pin it: %s %s is the newest that runs on %s "+
				"(--provider %s=%s). Adoption may fail or change the clusters.",
			info.name, evals[i].release.Version, s.coreName(), e, evals[i].release.Version,
		))
	}
	return advice
}

// contractAdvice says what to do about releases that break rule 1, or
// returns "" when that isn't what holds the extension back.
func (s *selector) contractAdvice(info extensionInfo, evals []evaluation) string {
	var newer *evaluation
	broken, runs, stamped := false, false, false
	for i := range evals {
		cv := evals[i].release.ContractVersion
		stamped = stamped || cv != ""
		if !evals[i].breaks(RuleContract) {
			runs = true
			continue
		}
		broken = true
		if s.window.Check(cv).Reason == contract.ReasonCoreTooOld && !contract.IsDevelopment(cv) &&
			!evals[i].breaks(RuleFloor) && !evals[i].breaks(RuleAdoptionStatus) {
			newer = &evals[i]
		}
	}
	switch {
	case !broken:
		return ""
	case newer != nil:
		return fmt.Sprintf(
			"Use the openeverest-v1-to-v2 of OpenEverest %s or later, which %s %s needs, or wait for a release of %s built for %s.",
			newer.release.ContractVersion, info.name, newer.release.Version, info.name, s.coreName(),
		)
	case runs:
		return ""
	case !stamped && info.stamping != "":
		return fmt.Sprintf(
			"Wait for a release of %s built for %s: its releases predate contract stamping, which %s adds, so none declares the OpenEverest it runs on.",
			info.name, s.coreName(), info.stamping,
		)
	case !stamped:
		return fmt.Sprintf(
			"Wait for a release of %s built for %s: its releases predate contract stamping, so none declares the OpenEverest it runs on.",
			info.name, s.coreName(),
		)
	default:
		return fmt.Sprintf("Wait for a release of %s built for %s.", info.name, s.coreName())
	}
}

// adoptionAdvice says which releases that run on the target core the index
// marks broken for adoption, and why.
func adoptionAdvice(e Extension, info extensionInfo, evals []evaluation) []string {
	var advice []string
	for _, ev := range evals {
		if !ev.breaks(RuleAdoptionStatus) || ev.breaks(RuleContract) {
			continue
		}
		if ev.release.Adoption.Unknown() {
			advice = append(advice, fmt.Sprintf(
				"%s %s isn't chosen: %s. To use it anyway, pin it with --provider %s=%s; or wait for a version of this "+
					"tool that knows the status.",
				info.name, ev.release.Version, ev.release.Adoption, e, ev.release.Version,
			))
			continue
		}
		advice = append(advice, fmt.Sprintf(
			"%s %s can't be used: %s. Wait for a release of %s that fixes it; no flag overrides this.",
			info.name, ev.release.Version, ev.release.Adoption, info.name,
		))
	}
	return advice
}

func (s *selector) coreName() string {
	if contract.IsDevelopment(s.window.Current) || !contract.Valid(s.window.Current) {
		return "the OpenEverest this tool installs"
	}
	return "OpenEverest " + s.window.Current
}

func (ev *evaluation) breaks(r Rule) bool {
	return slices.ContainsFunc(ev.candidate.Rejections, func(x Rejection) bool { return x.Rule == r })
}

func (s *selector) operatorAdvice(e Extension, info extensionInfo, ev evaluation) []string {
	rel := info.name + " " + ev.release.Version
	if ev.operator == nil {
		return []string{fmt.Sprintf("Wait for a release of %s whose chart bundles the %s operator in a way this tool can read; %s doesn't.",
			info.name, info.operator, rel,
		)}
	}
	op := *ev.operator
	skew := s.skew[e]
	var advice []string
	for _, g := range operatorGroups(s.inst.Engines[e]) {
		where := namespaces(g.namespaces)
		v, err := semver.ParseTolerant(g.version)
		switch {
		case err != nil:
			advice = append(advice, fmt.Sprintf("Find out which version of the %s operator runs in %s.", info.operator, where))
		case operatorTakesOver(op, v, skew):
		case v.GT(op):
			advice = append(advice, fmt.Sprintf(
				"Wait for a release of %s that bundles the %s operator %s at %s or later: %s runs %s, newer than the %s that %s bundles, and an operator can't be downgraded.",
				info.name, info.operator, minorOf(v), v, where, v, op, rel,
			))
		default:
			advice = append(advice, s.upgradeAdvice(e, info, rel, op, v, where))
		}
	}
	return advice
}

// upgradeAdvice advises namespaces whose operator v is behind the operator
// op of a release rel, further than the skew this tool accepts.
func (s *selector) upgradeAdvice(e Extension, info extensionInfo, rel string, op, v semver.Version, where string) string {
	skew := s.skew[e]
	offer, ok := offering(s.v1Releases, e, s.inst.V1Version, op, skew)
	switch {
	case !ok:
		// v1 can't catch up with the provider, which won't go back to
		// v1's operator: only a version of this tool that accepts a
		// wider skew, or a v1 release with a newer operator, can help.
		return fmt.Sprintf(
			"No release of %[1]s can take over %[2]s yet: %[3]s bundles the %[4]s operator %[5]s, %[2]s runs %[6]s, no "+
				"OpenEverest v1 release offers an operator %[3]s takes over from, and %[7]s. Wait for a version of this tool "+
				"that accepts %[3]s: %[8]s tracks it.",
			info.name, where, rel, info.operator, op, v, skewPolicy(skew), operatorSkewTracking,
		)
	case offer.line == lineOf(s.inst.V1Version):
		return fmt.Sprintf(
			"In OpenEverest v1, upgrade the operators of %s (Upgrade Operators, in the namespace's settings) until the %s operator is at %s; %s bundles %s.",
			where, info.operator, offer.version, rel, op,
		)
	default:
		return fmt.Sprintf(
			"Upgrade OpenEverest v1 to %s, the first release that offers the %s operator %s, then upgrade the operators of %s (Upgrade Operators, in the namespace's settings) until it is at %s; %s bundles %s.",
			offer.line, info.operator, offer.version, where, offer.version, rel, op,
		)
	}
}

func crVersionAdvice(info extensionInfo, eng Engine, ev evaluation) []string {
	op := *ev.operator
	window := crVersionWindow(op, info.lastMinors)
	oldest := window[len(window)-1]
	var advice []string
	for _, c := range sortedClusters(eng.Clusters) {
		if c.CRVersion == "" {
			advice = append(advice, fmt.Sprintf("Wait until the %s operator has set the crVersion of %s.", info.operator, c.key()))
			continue
		}
		v, err := semver.ParseTolerant(c.CRVersion)
		switch {
		case err != nil:
			advice = append(advice, fmt.Sprintf("Check the crVersion of %s: %q is not a version.", c.key(), c.CRVersion))
		case slices.Contains(window, minorOf(v)):
		case minorOf(v).less(oldest):
			advice = append(advice, fmt.Sprintf(
				"In OpenEverest v1, upgrade the CRD version of %s from %s, in the namespace's settings; the %s operator %s that %s %s bundles manages crVersion %s.",
				c.key(), c.CRVersion, info.operator, op, info.name, ev.release.Version, windowString(window),
			))
		default:
			advice = append(advice, fmt.Sprintf(
				"Wait for a release of %s whose %s operator manages crVersion %s: %s is at %s, newer than the operator %s that %s %s bundles.",
				info.name, info.operator, minorOf(v), c.key(), c.CRVersion, op, info.name, ev.release.Version,
			))
		}
	}
	return advice
}

func buildsAdvice(info extensionInfo, eng Engine, ev evaluation) []string {
	rel := info.name + " " + ev.release.Version
	if ev.builds == nil {
		return []string{fmt.Sprintf("Wait for a release of %s that ships a version catalog this tool can read; %s doesn't.", info.name, rel)}
	}
	var advice []string
	for _, m := range buildsMissing(eng, ev.builds) {
		clusters := strings.Join(m.clusters, ", ")
		if m.build == "" {
			advice = append(advice, fmt.Sprintf("Find out which engine build %s runs.", clusters))
			continue
		}
		newer := newerBuilds(info, m.build, ev.builds)
		if len(newer) == 0 {
			advice = append(advice, fmt.Sprintf("Wait for a release of %s with a bundle for %s, which %s runs.", info.name, m.build, clusters))
			continue
		}
		advice = append(advice, fmt.Sprintf(
			"In OpenEverest v1, upgrade %s from %s to a build %s has a bundle for (%s), or wait for a release of %s with a bundle for %s.",
			clusters, m.build, rel, strings.Join(newer, ", "), info.name, m.build,
		))
	}
	return advice
}

// newerBuilds returns the builds of a catalog in the series of build and
// newer than it, oldest first.
func newerBuilds(info extensionInfo, build string, builds map[string][]string) []string {
	series := seriesOf(build, info.seriesParts)
	var out []string
	for b := range builds {
		if seriesOf(b, info.seriesParts) == series && compareVersions(b, build) > 0 {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, compareVersions)
	return out
}

// seriesOf returns the first parts of the upstream version of build.
func seriesOf(build string, parts int) string {
	upstream, _, _ := strings.Cut(build, "-")
	p := strings.Split(upstream, ".")
	if len(p) > parts {
		p = p[:parts]
	}
	return strings.Join(p, ".")
}

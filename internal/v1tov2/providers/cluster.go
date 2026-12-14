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
)

// clusterProblems returns the clusters of eng that keep the release of ev
// from qualifying under rules 3 and 4, in the order of their keys.
func clusterProblems(info extensionInfo, eng Engine, ev *evaluation) []ClusterProblem {
	rel := info.entry + " " + ev.release.Version
	var out []ClusterProblem
	for _, c := range sortedClusters(eng.Clusters) {
		if ev.operator != nil && ev.breaks(RuleCRVersion) {
			if reason, remedy := crVersionProblem(info, c, *ev.operator, rel); reason != "" {
				out = append(out, ClusterProblem{
					Namespace: c.Namespace, Name: c.Name, Rule: RuleCRVersion, Reason: reason, Remedy: remedy,
				})
			}
		}
		if ev.builds != nil && ev.breaks(RuleBuilds) {
			if reason, remedy := buildProblem(info, c, ev.builds, rel); reason != "" {
				out = append(out, ClusterProblem{
					Namespace: c.Namespace, Name: c.Name, Rule: RuleBuilds, Reason: reason, Remedy: remedy,
				})
			}
		}
	}
	return out
}

// crVersionProblem says how c breaks rule 3 for the operator op of release
// rel, and what to do, or returns "" when it doesn't.
func crVersionProblem(info extensionInfo, c Cluster, op semver.Version, rel string) (string, string) {
	window := crVersionWindow(op, info.lastMinors)
	if c.CRVersion == "" {
		return fmt.Sprintf("Its crVersion isn't set, so it can't be checked against the %s operator %s that %s bundles.",
				info.operator, op, rel,
			),
			fmt.Sprintf("Wait until the %s operator has set it.", info.operator)
	}
	v, err := semver.ParseTolerant(c.CRVersion)
	switch {
	case err != nil:
		return fmt.Sprintf("Its crVersion, %q, isn't a version.", c.CRVersion),
			"Find out why in v1, from its custom resource."
	case slices.Contains(window, minorOf(v)):
		return "", ""
	case minorOf(v).less(window[len(window)-1]):
		return fmt.Sprintf("Its crVersion, %s, is older than the crVersions the %s operator %s that %s bundles manages: %s.",
				c.CRVersion, info.operator, op, rel, windowString(window),
			),
			"In OpenEverest v1, upgrade its CRD version, in the settings of its namespace."
	default:
		return fmt.Sprintf("Its crVersion, %s, is newer than the %s operator %s that %s bundles.",
				c.CRVersion, info.operator, op, rel,
			),
			fmt.Sprintf("Wait for a release of %s whose %s operator manages crVersion %s.", info.entry, info.operator, minorOf(v))
	}
}

// buildProblem says how c breaks rule 4 for a release rel with builds, and
// what to do, or returns "" when it doesn't.
func buildProblem(info extensionInfo, c Cluster, builds map[string][]string, rel string) (string, string) {
	if c.Build == "" {
		return "Its engine build isn't known.", "Find out why in v1, from the engine version of its DatabaseCluster."
	}
	if _, ok := builds[c.Build]; ok {
		return "", ""
	}
	reason := fmt.Sprintf("%s has no bundle for its engine build, %s.", rel, c.Build)
	newer := newerBuilds(info, c.Build, builds)
	if len(newer) == 0 {
		return reason, fmt.Sprintf("Wait for a release of %s with a bundle for %s.", info.entry, c.Build)
	}
	return reason, fmt.Sprintf("In OpenEverest v1, upgrade it to a build %s has a bundle for (%s), or wait for a release of %s with a bundle for %s.",
		rel, strings.Join(newer, ", "), info.entry, c.Build,
	)
}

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

import "github.com/blang/semver/v4"

// MinimumV1Version is the oldest OpenEverest v1 release the tool migrates.
// Assess blocks older installations, and advice never sends an installation
// to an older release.
const MinimumV1Version = "1.17.0"

// V1Release is an OpenEverest v1 release line and the operator versions its
// OLM catalog offers. A DB namespace that upgrades its operators on that line
// ends up on the newest of them.
type V1Release struct {
	// Line is the major and minor of the line, such as 1.17.
	Line string
	// Operators lists, per engine, the operator versions the line offers.
	Operators map[Extension][]string
}

// DefaultV1Releases returns the v1 release lines the tool knows, oldest
// first. The versions are the bundles of the openeverest/openeverest-catalog
// tag of each release (veneer/<package>.yaml); every patch release of a line
// tags the same catalog commit: 1.16.0 to 1.16.2 5b5fb55, 1.17.0 and 1.17.1
// 12002bf, 1.18.0 7f0d788. Lines below MinimumV1Version are kept to tell
// what an installation on them runs; advice never recommends them.
//
//nolint:goconst // A table: lines repeat the versions they share.
func DefaultV1Releases() []V1Release {
	return []V1Release{
		{
			Line: "1.16",
			Operators: map[Extension][]string{
				PXC:        {"1.19.0", "1.20.0"},
				PSMDB:      {"1.21.2", "1.22.0"},
				PostgreSQL: {"2.9.0", "3.0.0"},
			},
		},
		{
			Line: "1.17",
			Operators: map[Extension][]string{
				PXC:        {"1.19.0", "1.20.0"},
				PSMDB:      {"1.22.0", "1.23.1"},
				PostgreSQL: {"3.0.0", "3.1.0"},
			},
		},
		{
			Line: "1.18",
			Operators: map[Extension][]string{
				PXC:        {"1.19.0", "1.20.0"},
				PSMDB:      {"1.22.0", "1.23.1"},
				PostgreSQL: {"3.1.0", "3.1.1"},
			},
		},
	}
}

// v1Offer is a v1 release line that offers an operator version.
type v1Offer struct {
	line    string
	version string
}

// offering returns the oldest line of releases, at or after both installed
// and MinimumV1Version, that offers an operator of e that an operator of
// version target takes over from, skew minors ahead at most, and the newest
// such version on that line. An installed version that does not parse
// counts as MinimumV1Version.
func offering(releases []V1Release, e Extension, installed string, target semver.Version, skew int) (v1Offer, bool) {
	from := semver.MustParse(MinimumV1Version)
	if v, err := semver.ParseTolerant(installed); err == nil && v.GT(from) {
		from = v
	}
	for _, r := range releases {
		line, err := semver.ParseTolerant(r.Line)
		if err != nil || minorOf(line).less(minorOf(from)) {
			continue
		}
		var best *semver.Version
		for _, s := range r.Operators[e] {
			v, err := semver.ParseTolerant(s)
			if err != nil || !operatorTakesOver(target, v, skew) {
				continue
			}
			if best == nil || v.GT(*best) {
				best = &v
			}
		}
		if best != nil {
			return v1Offer{line: r.Line, version: best.String()}, true
		}
	}
	return v1Offer{}, false
}

// lineOf returns the release line of a v1 version, such as 1.17 for 1.17.1,
// or the version itself when it does not parse.
func lineOf(version string) string {
	v, err := semver.ParseTolerant(version)
	if err != nil {
		return version
	}
	return minorOf(v).String()
}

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
	"strings"

	"github.com/blang/semver/v4"
)

// Floor is the oldest release of an extension that adoption works with.
type Floor struct {
	// Version is the first release with every fix adoption needs. It is
	// empty while no release has them all.
	Version string `json:"version,omitempty"`
	// Needs lists the fixes adoption needs that no release has yet. It is
	// empty once Version is set.
	Needs []Fix `json:"needs,omitempty"`
	// Note says why the floor is where it is.
	Note string `json:"note,omitempty"`
	// PinRisk says what a release below the floor does to the clusters it
	// adopts, and how to undo it, for those who pin one anyway.
	PinRisk string `json:"pinRisk,omitempty"`
}

// Fix is a change adoption needs.
type Fix struct {
	Issue   string `json:"issue"`
	Summary string `json:"summary"`
	// Tool is set when the change is this tool's to make, rather than the
	// extension's: no release of the extension can make up for it.
	Tool bool `json:"tool,omitempty"`
}

// String describes the fix, with its issue.
func (f Fix) String() string {
	return fmt.Sprintf("%s (%s)", f.Summary, f.Issue)
}

// DefaultFloors returns the adoption-ready floor of every extension. A floor
// is raised when a fix adoption needs is released, or when a release turns
// out to break adoption (openeverest/openeverest#3922). Fixes adoption
// doesn't depend on raise no floor, even safety fixes such as
// openeverest/openeverest#3903 in the provider runtime.
func DefaultFloors() map[Extension]Floor {
	return map[Extension]Floor{
		PXC: {
			// provider-percona-xtradb-cluster#83 (proxy resources and
			// ProxySQL storage), #84 (keep an existing cluster's
			// crVersion), #85 and the contract stamp (#79) are all first
			// in 0.6.0.
			Version: "0.6.0",
			Note:    "the first release that keeps an existing cluster's crVersion, proxy resources and ProxySQL storage",
		},
		PSMDB: {
			// provider-percona-server-mongodb#187 (the builds v1 runs) and
			// #188 (the resource minimums v1 accepted) are first in 0.6.2;
			// the contract stamp (#181) only in 0.7.0, so rule 1 excludes
			// 0.6.x anyway.
			Version: "0.6.2",
			Note:    "the first release with the engine builds and the resource minimums of v1",
		},
		PostgreSQL: {
			// provider-percona-postgresql#135 (the builds v1 runs), #136
			// (keep an existing cluster's crVersion), #137, #138 (the
			// postgres user's Secret) and the contract stamp (#118) are
			// all first in 0.8.0, but adoption with 0.8.0 creates a
			// postgres schema that shadows public for the postgres user
			// (#152), so the floor is the first release that fixes it,
			// once there is one. --provider postgresql=0.8.0 still pins
			// it, with a warning.
			Needs: []Fix{
				{
					Issue:   "https://github.com/openeverest/provider-percona-postgresql/issues/152",
					Summary: "adoption must not create a postgres schema that shadows public for the postgres user",
				},
			},
			Note: "0.8.0 keeps an existing cluster's crVersion and the postgres user's Secret, but its adoption changes " +
				"which schema the postgres user's unqualified names resolve to",
			PinRisk: "With 0.8.0, adoption creates a schema named postgres in each database, which comes before public in the " +
				"postgres user's default search_path (\"$user\", public): from then on, tables and other objects that user " +
				"creates or looks up without a schema name go to postgres, not public. After adoption, drop that schema " +
				"where it is empty (DROP SCHEMA postgres), or set the user's search_path to public " +
				"(ALTER ROLE postgres SET search_path = public), and check the applications that connect as postgres.",
		},
		PMM: {
			// The tool converts PMM 3 monitoring (#3915), but 0.1.0, the
			// only release of monitoring-pmm, predates contract stamping
			// (monitoring-pmm#22) and was never tried with adoption. The
			// floor is the first release built for v2 that takes v1's
			// monitoring over (monitoring-pmm#27), once there is one.
			Needs: []Fix{
				{
					Issue:   "https://github.com/openeverest/monitoring-pmm/issues/27",
					Summary: "monitoring-pmm must be released for OpenEverest v2 and checked to take over v1's PMM 3 monitoring",
				},
			},
			Note: "0.1.0, the only release, predates contract stamping and was never checked with adoption",
		},
	}
}

// check reports why version is below f, or "" when it is not.
func (f Floor) check(version semver.Version) string {
	if f.Version == "" {
		if needs := f.needs(false); needs != "" {
			return "no release has the fixes adoption needs yet: " + needs
		}
		return "no release is adoption-ready yet"
	}
	floor, err := semver.Parse(f.Version)
	if err != nil {
		return fmt.Sprintf("the adoption-ready floor %q is not a SemVer version", f.Version)
	}
	if version.LT(floor) {
		return fmt.Sprintf("older than %s, the first release adoption works with", f.Version)
	}
	return ""
}

// needs returns the fixes adoption needs of the extension, when tool is
// false, or of this tool, joined.
func (f Floor) needs(tool bool) string {
	s := make([]string, 0, len(f.Needs))
	for _, n := range f.Needs {
		if n.Tool == tool {
			s = append(s, n.String())
		}
	}
	return strings.Join(s, " and ")
}

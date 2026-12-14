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
}

// Fix is a change adoption needs.
type Fix struct {
	Issue   string `json:"issue"`
	Summary string `json:"summary"`
}

// DefaultFloors returns the adoption-ready floor of every extension. A floor
// is raised when a fix adoption needs is released, or when a release turns
// out to break adoption (openeverest/openeverest#3922). Fixes adoption
// doesn't depend on raise no floor, even safety fixes such as
// openeverest/openeverest#3903 in the provider runtime.
func DefaultFloors() map[Extension]Floor {
	return map[Extension]Floor{
		PXC: {
			Needs: []Fix{
				{
					Issue:   "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/84",
					Summary: "keep an existing cluster's crVersion",
				},
				{
					Issue:   "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/83",
					Summary: "proxy resources and ProxySQL storage",
				},
			},
		},
		PSMDB: {
			// The release the proof of concept migrated end to end. The
			// provider already keeps a cluster's crVersion. The builds v1
			// supports (provider-percona-server-mongodb#187) are rule 4's
			// business, and the resource minimums v1 accepted
			// (provider-percona-server-mongodb#188) are checked per cluster
			// by assess, so neither holds every cluster back.
			Version: "0.6.1",
			Note:    "the first release a v1 cluster was migrated onto end to end",
		},
		PostgreSQL: {
			Needs: []Fix{
				{
					Issue:   "https://github.com/openeverest/provider-percona-postgresql/issues/136",
					Summary: "keep an existing cluster's crVersion",
				},
				{
					Issue:   "https://github.com/openeverest/provider-percona-postgresql/issues/138",
					Summary: "read the postgres user's credentials from the Secret the cluster uses",
				},
			},
		},
		PMM: {
			Needs: []Fix{
				{
					Issue:   "https://github.com/openeverest/openeverest/issues/3915",
					Summary: "convert PMM 3 monitoring",
				},
			},
		},
	}
}

// check reports why version is below f, or "" when it is not.
func (f Floor) check(version semver.Version) string {
	if f.Version == "" {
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

func (f Floor) needs() string {
	s := make([]string, 0, len(f.Needs))
	for _, n := range f.Needs {
		s = append(s, fmt.Sprintf("%s (%s)", n.Summary, n.Issue))
	}
	if len(s) == 0 {
		return "fixes nobody has recorded"
	}
	return strings.Join(s, " and ")
}

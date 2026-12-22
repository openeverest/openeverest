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

// crVersionWindowSize is how many operator minors, the operator's own and
// those before it, a Percona operator manages clusters of. Percona documents
// the same policy for the three operators:
//
//   - PXC: "CRD supports the last 3 minor versions of the Operator"
//     (https://docs.percona.com/percona-operator-for-xtradb-cluster/1.20.0/update-operator.html).
//   - PSMDB: "with Operator 1.23.0 installed, clusters that still declare
//     crVersion: 1.22.0 or crVersion: 1.21.0 keep running normally"
//     (https://docs.percona.com/percona-operator-for-mongodb/1.23.1/update.html).
//   - PostgreSQL: "CRD supports the latest 3 Operator minor versions"
//     (https://docs.percona.com/percona-operator-for-postgresql/3.1.1/update-operator.html).
//     crVersion follows the operator version across the 2.x to 3.x major
//     (a cluster of operator 3.1.0 has crVersion 3.1.0, its custom resource
//     staying at pgv2.percona.com/v2), and 3.0.0 manages clusters at
//     crVersion 2.8 and 2.9 but no longer 2.7
//     (https://www.percona.com/blog/percona-operator-for-postgresql-3-0-0-hard-fork-olm-scoping-major-upgrades/),
//     so the window carries over to the previous major.
const crVersionWindowSize = 3

// minor is the major and minor of an operator version or crVersion.
type minor struct {
	major, minor uint64
}

func (m minor) String() string {
	return fmt.Sprintf("%d.%d", m.major, m.minor)
}

func minorOf(v semver.Version) minor {
	return minor{major: v.Major, minor: v.Minor}
}

func (m minor) less(o minor) bool {
	return m.major < o.major || m.major == o.major && m.minor < o.minor
}

// crVersionWindow returns the crVersion minors an operator of version op
// manages, newest first. Before minor 0 of a major the window continues
// with the last minor of the previous major when lastMinors records it, and
// stops otherwise.
func crVersionWindow(op semver.Version, lastMinors map[uint64]uint64) []minor {
	window := []minor{minorOf(op)}
	for len(window) < crVersionWindowSize {
		last := window[len(window)-1]
		if last.minor > 0 {
			window = append(window, minor{major: last.major, minor: last.minor - 1})
			continue
		}
		if last.major == 0 {
			break
		}
		prev, ok := lastMinors[last.major-1]
		if !ok {
			break
		}
		window = append(window, minor{major: last.major - 1, minor: prev})
	}
	return window
}

func windowString(w []minor) string {
	s := make([]string, 0, len(w))
	for _, m := range slices.Backward(w) {
		s = append(s, m.String())
	}
	return strings.Join(s, ", ")
}

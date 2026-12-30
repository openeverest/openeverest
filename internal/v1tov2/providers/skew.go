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

	"github.com/blang/semver/v4"
)

// operatorSkewTracking is the issue that tracks accepting a provider whose
// operator is ahead of the one v1 runs, and v1's way to keep up with the
// providers.
const operatorSkewTracking = "https://github.com/openeverest/openeverest/issues/3924"

// DefaultOperatorMinorSkew returns, for each engine, how many operator
// minors ahead of the one v1 runs a release may bundle: 0 accepts only the
// minor v1 runs. Percona supports upgrading an operator one minor at a time,
// and a cluster keeps working at its crVersion, so an engine's skew is
// raised to 1 once the e2e lane op-minor-plus-one/<engine>
// (openeverest/openeverest#3922) proves that swapping the operator restarts
// nothing and keeps crVersion. PSMDB's is: v1's operator 1.23.1 hands over
// to 1.24.0 with no pod restarted.
func DefaultOperatorMinorSkew() map[Extension]int {
	return map[Extension]int{PXC: 0, PSMDB: 1, PostgreSQL: 0}
}

// operatorTakesOver reports whether an operator of version op takes over
// clusters from one of version v, skew being the operator minors op may be
// ahead: the same minor at the same patch or later, or a later minor of the
// same major at most skew minors ahead.
func operatorTakesOver(op, v semver.Version, skew int) bool {
	if minorOf(v) == minorOf(op) {
		return v.LTE(op)
	}
	return op.Major == v.Major && op.Minor > v.Minor && op.Minor-v.Minor <= uint64(max(skew, 0))
}

// skewPolicy says which operators this tool accepts, for advice.
func skewPolicy(skew int) string {
	switch {
	case skew <= 0:
		return "this version of the tool accepts only a provider whose operator is on the minor v1 runs"
	case skew == 1:
		return "this version of the tool accepts a provider whose operator is at most one minor ahead of v1's"
	default:
		return fmt.Sprintf("this version of the tool accepts a provider whose operator is at most %d minors ahead of v1's", skew)
	}
}

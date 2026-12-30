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
	"regexp"
	"strconv"
	"strings"

	"github.com/blang/semver/v4"
	"k8s.io/apimachinery/pkg/api/resource"
)

// BufferPoolRule says how the releases of a provider, from Since on until
// the next rule, take an engine whose configuration sets an
// innodb_buffer_pool_size larger than its memory limit (or its request,
// without a limit). Such an engine runs, as InnoDB fills the buffer pool
// lazily, but a restore allocates it upfront under the same limit and is
// OOMKilled (provider-percona-xtradb-cluster#97). v1 gives every PXC cluster
// below 8G of memory a buffer pool of 1398838681 bytes (about 1.3GiB), so
// every v1 PXC cluster with less memory than that has one.
type BufferPoolRule struct {
	// Since is the first release the rule covers.
	Since string `json:"since"`
	// Refuses is set when those releases refuse such an engine at
	// admission: adoption would fail. Unset, they admit it.
	Refuses bool `json:"refuses,omitempty"`
	// Issue is the change of the provider that made those releases refuse
	// or admit it.
	Issue string `json:"issue,omitempty"`
}

// DefaultBufferPoolRules returns the buffer pool rules of each provider,
// oldest release first. A provider without rules admits such an engine in
// every release.
//
// provider-percona-xtradb-cluster#120 has the PXC provider refuse it, from
// 0.6.2 on: 0.6.2 and 0.6.3 refuse it. They are built for the v1alpha1 APIs
// of OpenEverest 2.0.0-alpha.2, which this core no longer serves, so no
// migration into it adopts with them, and they need no rule.
// provider-percona-xtradb-cluster#124 (for #122) admits it again, with a
// warning, when the Instance adopts the configuration the cluster already
// runs, and refuses a restore into it up front rather than have it
// OOMKilled (#97). The PXC release for this core is to include #124, so
// PXC has no rule.
//
// TODO(provider-percona-xtradb-cluster#124): if the first PXC release for
// this core ships without #124, add {Since: <that release>, Refuses: true,
// Issue: <#120>} for PXC, and {Since: <the release with #124>, Issue:
// <#124>} once it ships.
func DefaultBufferPoolRules() map[Extension][]BufferPoolRule {
	return make(map[Extension][]BufferPoolRule)
}

// RefusesBufferPool returns the rule of rules for release version of e's
// provider, and whether that release refuses an engine whose buffer pool
// doesn't fit its memory. A version that isn't SemVer gets the latest rule,
// as with Admit.
func RefusesBufferPool(rules map[Extension][]BufferPoolRule, e Extension, version string) (BufferPoolRule, bool) {
	all := rules[e]
	if len(all) == 0 {
		return BufferPoolRule{}, false
	}
	v, err := semver.ParseTolerant(version)
	if err != nil {
		last := all[len(all)-1]
		return last, last.Refuses
	}
	var out BufferPoolRule
	for _, r := range all {
		if since, err := semver.Parse(r.Since); err == nil && v.GTE(since) {
			out = r
		}
	}
	return out, out.Refuses
}

// bufferPoolSizePattern matches an innodb_buffer_pool_size assignment of a
// my.cnf configuration, in any section, as provider-percona-xtradb-cluster
// reads it (internal/provider/mysql_configs.go).
var bufferPoolSizePattern = regexp.MustCompile(`(?i)innodb_buffer_pool_size\s*=\s*([0-9]+)\s*([KMGT]?)B?\b`)

// BufferPoolSize returns the innodb_buffer_pool_size configuration sets,
// and false when it sets none. It reads it as the PXC provider's admission
// does: the first assignment, a number of bytes with an optional K, M, G or
// T suffix, each 1024 times the last.
func BufferPoolSize(configuration string) (resource.Quantity, bool) {
	m := bufferPoolSizePattern.FindStringSubmatch(configuration)
	if m == nil {
		return resource.Quantity{}, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return resource.Quantity{}, false
	}
	const ki = 1024
	switch strings.ToUpper(m[2]) {
	case "K":
		n *= ki
	case "M":
		n *= ki * ki
	case "G":
		n *= ki * ki * ki
	case "T":
		n *= ki * ki * ki * ki
	}
	return *resource.NewQuantity(n, resource.BinarySI), true
}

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

package framework

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// Kept says what of a database must be the same in two snapshots.
type Kept struct {
	// Pods: no pod was replaced or restarted.
	Pods bool
	// Identity: the Percona custom resource, the PVCs and the Services
	// weren't re-created, and the Services kept their addresses.
	Identity bool
	// Credentials: the users Secret has the same keys and values.
	Credentials bool
	// Droppable are the keys of the users Secret that may go, though
	// Credentials is set.
	Droppable []string
	// Rows: every row of the earlier snapshot reads back the same.
	Rows bool
}

// KeptAll is what nothing but the upgrade's own changes may touch.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a struct type.
var KeptAll = Kept{Pods: true, Identity: true, Credentials: true, Rows: true}

// Diff returns what changed between two snapshots of the same databases,
// among what keep says must not, one line per change. It is empty when
// nothing did.
func Diff(before, after *Snapshot, keep Kept) []string {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(before.Databases)) {
		b, a := before.Databases[key], after.Databases[key]
		if a == nil {
			out = append(out, key+": gone")
			continue
		}
		for _, d := range diffDatabase(b, a, keep) {
			out = append(out, key+": "+d)
		}
	}
	return out
}

func diffDatabase(b, a *DatabaseSnapshot, keep Kept) []string {
	var out []string
	if keep.Identity {
		out = append(out, diffIdentity(b, a)...)
	}
	if keep.Pods {
		out = append(out, diffMap("pod", b.Pods, a.Pods, func(x, y PodID) string {
			switch {
			case x.UID != y.UID:
				return "was replaced"
			case y.Restarts != x.Restarts && knownRestart(a.Engine, y) != "":
				return ""
			case y.Restarts != x.Restarts && y.LastLog != "":
				lines := strings.Split(y.LastLog, "\n")
				return fmt.Sprintf("restarted %d times; last: %s; its log ends: %s", y.Restarts-x.Restarts, y.LastTermination, lines[len(lines)-1])
			case y.Restarts != x.Restarts:
				return fmt.Sprintf("restarted %d times; last: %s", y.Restarts-x.Restarts, y.LastTermination)
			}
			return ""
		})...)
	}
	if keep.Credentials {
		out = append(out, slices.DeleteFunc(diffMap("users Secret key", b.Credentials, a.Credentials, func(x, y string) string {
			if x != y {
				return "changed"
			}
			return ""
		}), func(d string) bool {
			return slices.ContainsFunc(keep.Droppable, func(k string) bool { return d == "users Secret key "+k+" is gone" })
		})...)
	}
	if keep.Rows {
		for _, id := range slices.Sorted(maps.Keys(b.Rows)) {
			if got, ok := a.Rows[id]; !ok || got != b.Rows[id] {
				out = append(out, fmt.Sprintf("row %d reads %q, was %q", id, got, b.Rows[id]))
			}
		}
	}
	return out
}

func diffIdentity(b, a *DatabaseSnapshot) []string {
	var out []string
	if b.Upstream != a.Upstream {
		out = append(out, fmt.Sprintf("the Percona custom resource was re-created (uid %s, was %s)", a.Upstream.UID, b.Upstream.UID))
	}
	if b.CRVersion != a.CRVersion {
		out = append(out, fmt.Sprintf("crVersion is %s, was %s", a.CRVersion, b.CRVersion))
	}
	out = append(out, diffMap("PVC", b.PVCs, a.PVCs, func(x, y ObjectID) string {
		if x != y {
			return fmt.Sprintf("re-created (uid %s, was %s)", y.UID, x.UID)
		}
		return ""
	})...)
	out = append(out, diffMap("Service", b.Services, a.Services, func(x, y ServiceID) string {
		switch {
		case x.UID != y.UID:
			return fmt.Sprintf("re-created (uid %s, was %s)", y.UID, x.UID)
		case x.ClusterIP != y.ClusterIP || x.Type != y.Type:
			return fmt.Sprintf("is %s %s, was %s %s", y.Type, y.ClusterIP, x.Type, x.ClusterIP)
		case !slices.Equal(x.Ports, y.Ports):
			return fmt.Sprintf("has ports %v, had %v", y.Ports, x.Ports)
		case !slices.Equal(x.Ingress, y.Ingress):
			return fmt.Sprintf("has load balancer address %v, had %v", y.Ingress, x.Ingress)
		case !maps.Equal(x.Annotations, y.Annotations):
			return fmt.Sprintf("has annotations %v, had %v", y.Annotations, x.Annotations)
		case !slices.Equal(x.LoadBalancerSourceRanges, y.LoadBalancerSourceRanges) || x.ExternalTrafficPolicy != y.ExternalTrafficPolicy:
			return fmt.Sprintf("has source ranges %v and traffic policy %s, had %v and %s",
				y.LoadBalancerSourceRanges, y.ExternalTrafficPolicy, x.LoadBalancerSourceRanges, x.ExternalTrafficPolicy,
			)
		}
		return ""
	})...)
	return out
}

// diffMap reports the entries of b missing from a, those added to a, and
// those that differ, as differ describes them.
func diffMap[V any](what string, b, a map[string]V, differ func(b, a V) string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(b)) {
		y, ok := a[k]
		if !ok {
			out = append(out, fmt.Sprintf("%s %s is gone", what, k))
			continue
		}
		if d := differ(b[k], y); d != "" {
			out = append(out, fmt.Sprintf("%s %s %s", what, k, d))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(a)) {
		if _, ok := b[k]; !ok {
			out = append(out, fmt.Sprintf("%s %s is new", what, k))
		}
	}
	return out
}

// PXCCollectorIssue is the bug that has PXC's binlog collector exit when
// it resumes after a restart: "update timeline file: open
// /tmp/pitr-timeline: no such file or directory".
const PXCCollectorIssue = inventory.PXCCollectorIssue

// knownRestart returns the known bug that the last restart of pod p of a
// database of engine is, "" when it is none.
func knownRestart(engine Engine, p PodID) string {
	if engine == PXC && p.LastContainer == "pitr" &&
		strings.Contains(p.LastLog, "update timeline file") && strings.Contains(p.LastLog, "/tmp/pitr-timeline: no such file") {
		return PXCCollectorIssue
	}
	return ""
}

// KnownRestarts returns the restarts between two snapshots of the same
// databases that Diff leaves out, as known bugs, one line each.
func KnownRestarts(before, after *Snapshot) []string {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(before.Databases)) {
		b, a := before.Databases[key], after.Databases[key]
		if a == nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(b.Pods)) {
			x, y := b.Pods[name], a.Pods[name]
			if x.UID != y.UID || x.Restarts == y.Restarts {
				continue
			}
			if issue := knownRestart(a.Engine, y); issue != "" {
				out = append(out, fmt.Sprintf("%s: pod %s restarted %d times, %s: %s", key, name, y.Restarts-x.Restarts, issue, y.LastTermination))
			}
		}
	}
	return out
}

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

// Scheduling is what a provider release does with the schedulingPolicy of a
// component that runs on a Percona operator's affinity.
type Scheduling struct {
	// OwnDefault is set for a release that gives a component without a
	// schedulingPolicy an affinity of its own, not the operator's required
	// anti-affinity. The conversion then writes the affinity the cluster
	// runs with into every such component, so adopting it changes no pod.
	OwnDefault bool
	// FillsSelectors is set for a release that gives each pod (anti-)affinity
	// term without a label selector the component's own pod labels. A term
	// can then name no pods, and one policy fits every replica set of a
	// sharded cluster.
	FillsSelectors bool
}

// schedulingSince is the scheduling of the releases of a provider from Since
// on, until the next entry.
type schedulingSince struct {
	Scheduling

	Since string
}

// schedulingOf returns what each provider's Sync does with a component's
// schedulingPolicy, oldest release first.
//
// Before their GA releases, the PSMDB and PXC providers give a component
// without a schedulingPolicy the operator's required anti-affinity on
// kubernetes.io/hostname, which every v1 cluster without a
// PodSchedulingPolicy runs with, and none to MongoDB's mongos and PXC's
// proxies. PSMDB 0.8.0 (provider-percona-server-mongodb#222) and PXC 0.7.0
// (provider-percona-xtradb-cluster#114) give it a preferred anti-affinity
// instead, v1's default PodSchedulingPolicy; PSMDB 0.8.0 also fills in the
// label selector of a term without one. The PostgreSQL provider leaves
// placement to the operator unless the policy sets an affinity, in every
// release including 0.10.0 (provider-percona-postgresql#163).
func schedulingOf(e Extension) []schedulingSince {
	switch e {
	case PSMDB:
		return []schedulingSince{{Since: psmdbGA, Scheduling: Scheduling{OwnDefault: true, FillsSelectors: true}}}
	case PXC:
		return []schedulingSince{{Since: pxcGA, Scheduling: Scheduling{OwnDefault: true}}}
	case PostgreSQL, PMM:
		return nil
	}
	return nil
}

// SchedulingAt returns the scheduling of release version of e's provider:
// the latest release's when version isn't SemVer, as with Admit.
func SchedulingAt(e Extension, version string) Scheduling {
	all := schedulingOf(e)
	if len(all) == 0 {
		return Scheduling{}
	}
	v, err := semver.ParseTolerant(version)
	if err != nil {
		return all[len(all)-1].Scheduling
	}
	var out Scheduling
	for _, s := range all {
		if since, err := semver.Parse(s.Since); err == nil && v.GTE(since) {
			out = s.Scheduling
		}
	}
	return out
}

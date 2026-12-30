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
	"maps"
	"slices"

	"github.com/blang/semver/v4"
	corev1 "k8s.io/api/core/v1"
)

// ResourceRule names a rule a provider release enforces on the resources of
// every component, which ResourceRules turns on.
type ResourceRule string

// The resource rules.
const (
	// AdmitMemoryLimit: a data-bearing component whose resources are set
	// has a memory limit. Resources: {} sets none, and is admitted.
	AdmitMemoryLimit ResourceRule = "MemoryLimitWithResources"
	// AdmitRequestWithinLimit: no request is above its limit.
	AdmitRequestWithinLimit ResourceRule = "RequestWithinLimit"
)

// ResourceRules are the rules of a provider release on the resources of the
// components of an Instance.
type ResourceRules struct {
	// MemoryLimit turns AdmitMemoryLimit on.
	MemoryLimit bool
	// RequestsWithinLimits turns AdmitRequestWithinLimit on.
	RequestsWithinLimits bool
}

// The GA releases of the Percona providers, the first built on OpenEverest
// v2.0.0-rc.1, which change their admission and defaults (spec 015).
const (
	psmdbGA      = "0.8.0"
	pxcGA        = "0.7.0"
	postgreSQLGA = "0.10.0"
)

// resourceRulesSince are the rules of the releases of a provider from Since
// on, until the next entry.
type resourceRulesSince struct {
	ResourceRules

	Since string
}

// resourceRulesOf returns the resource rules each provider's admission
// enforces, oldest release first. The providers' GA releases enforce both
// (spec 015, round-7 ruling C3): PSMDB from 0.8.0
// (provider-percona-server-mongodb#222), PXC from 0.7.0
// (provider-percona-xtradb-cluster#114) and PostgreSQL from 0.10.0
// (provider-percona-postgresql#163). Earlier releases enforce neither.
func resourceRulesOf(e Extension) []resourceRulesSince {
	both := ResourceRules{MemoryLimit: true, RequestsWithinLimits: true}
	switch e {
	case PSMDB:
		return []resourceRulesSince{{Since: psmdbGA, ResourceRules: both}}
	case PXC:
		return []resourceRulesSince{{Since: pxcGA, ResourceRules: both}}
	case PostgreSQL:
		return []resourceRulesSince{{Since: postgreSQLGA, ResourceRules: both}}
	case PMM:
		// A monitoring plugin, which runs no Instance.
		return nil
	}
	return nil
}

// ResourceRulesAt returns the resource rules of release version of e's
// provider: the latest release's when version isn't SemVer, as with Admit.
func ResourceRulesAt(e Extension, version string) ResourceRules {
	all := resourceRulesOf(e)
	if len(all) == 0 {
		return ResourceRules{}
	}
	v, err := semver.ParseTolerant(version)
	if err != nil {
		return all[len(all)-1].ResourceRules
	}
	var out ResourceRules
	for _, r := range all {
		if since, err := semver.Parse(r.Since); err == nil && v.GTE(since) {
			out = r.ResourceRules
		}
	}
	return out
}

// ComponentResources is what the resource rules look at of a component.
type ComponentResources struct {
	Name string
	// DataBearing is set for a component that holds the data, which the
	// memory limit rule covers; proxies and sidecars it doesn't.
	DataBearing bool
	Resources   *corev1.ResourceRequirements
}

// ResourceRefusal is a resource rule a component breaks.
type ResourceRefusal struct {
	Rule      ResourceRule
	Component string
	// Resource is the resource whose request is above its limit, for
	// AdmitRequestWithinLimit.
	Resource corev1.ResourceName
}

// Refusals returns the rules r turns on that the components break, or nil.
func (r ResourceRules) Refusals(components []ComponentResources) []ResourceRefusal {
	var out []ResourceRefusal
	for _, c := range components {
		rr := c.Resources
		if rr == nil || (len(rr.Limits) == 0 && len(rr.Requests) == 0) {
			continue
		}
		if _, ok := rr.Limits[corev1.ResourceMemory]; r.MemoryLimit && c.DataBearing && !ok {
			out = append(out, ResourceRefusal{Rule: AdmitMemoryLimit, Component: c.Name})
		}
		if !r.RequestsWithinLimits {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(rr.Requests)) {
			request := rr.Requests[name]
			if limit, ok := rr.Limits[name]; ok && request.Cmp(limit) > 0 {
				out = append(out, ResourceRefusal{Rule: AdmitRequestWithinLimit, Component: c.Name, Resource: name})
			}
		}
	}
	return out
}

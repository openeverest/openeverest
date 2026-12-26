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

package instance

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// checkResourceRules refuses resources the provider release refuses on any
// component: those of a data-bearing component without a memory limit, and
// a request above its limit. The conversion doesn't raise the memory limit
// itself: one equal to the request would cap a database that now runs
// unbounded, and only its owner can say how much memory it may use.
func (c *converter) checkResourceRules() error {
	_, version := c.providerRelease()
	return c.resourceRuleErrors(providers.ResourceRulesAt(providers.Extension(c.db.Engine), version))
}

func (c *converter) resourceRuleErrors(rules providers.ResourceRules) error {
	provider, _ := c.providerRelease()
	components := make([]providers.ComponentResources, 0, len(c.spec.Components))
	for _, name := range slices.Sorted(maps.Keys(c.spec.Components)) {
		components = append(components, providers.ComponentResources{
			Name:        name,
			DataBearing: name == componentEngine || name == componentConfigServer,
			Resources:   c.spec.Components[name].Resources,
		})
	}
	var errs []error
	for _, r := range rules.Refusals(components) {
		field := cmp.Or(c.sources[r.Component]["resources"], "components["+r.Component+"].resources")
		switch r.Rule {
		case providers.AdmitMemoryLimit:
			errs = append(errs, fmt.Errorf("%s sets resources without a memory limit, and %s admits the %s's resources only with one: set a memory limit on the %s in v1 first",
				field, provider, r.Component, r.Component,
			))
		case providers.AdmitRequestWithinLimit:
			errs = append(errs, fmt.Errorf("%s.requests.%s is above %s.limits.%s, which %s refuses: lower the %s's request or raise its limit in v1 first",
				field, r.Resource, field, r.Resource, provider, r.Component,
			))
		default:
			errs = append(errs, fmt.Errorf("%s refuses %s: %s", provider, field, r.Rule))
		}
	}
	return errors.Join(errs...)
}

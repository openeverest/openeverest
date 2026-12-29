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
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// checkPSMDBAdmission refuses an Instance the MongoDB provider's own
// Validate would refuse, which the conversion can't fix without changing
// what runs: the database must change in v1 first. It checks what that
// Validate checks without reading other objects. The rules and the minimums
// by release are providers.Admit's, which assess reports from too.
func (c *converter) checkPSMDBAdmission() error {
	provider, version := c.providerRelease()
	engine := c.spec.Components[componentEngine]
	shape := providers.Shape{Name: c.db.Name, Members: engine.Replicas}
	if engine.Storage != nil {
		shape.Storage = &engine.Storage.Size
	}
	var limits corev1.ResourceList
	if engine.Resources != nil {
		limits = engine.Resources.Limits
	}
	if q, ok := limits[corev1.ResourceCPU]; ok {
		shape.CPU = &q
	}
	if q, ok := limits[corev1.ResourceMemory]; ok {
		shape.Memory = &q
	}
	if cfg, ok := c.spec.Components[componentConfigServer]; ok {
		shape.ConfigServers = cfg.Replicas
	}

	var errs []error
	for _, r := range providers.Admit(providers.PSMDB, version, shape) {
		errs = append(errs, c.psmdbRefusal(provider, r, shape))
	}
	return errors.Join(errs...)
}

// providerRelease names the provider release and returns its version: "" when
// the Provider doesn't say which it is, which providers.Admit takes for the
// latest.
func (c *converter) providerRelease() (string, string) {
	if r := c.provider.Spec.Release; r != nil && r.Version != "" {
		return fmt.Sprintf("provider %s %s", c.provider.Name, r.Version), r.Version
	}
	return fmt.Sprintf("provider %s the latest release", c.provider.Name), ""
}

// psmdbRefusal says how the Instance breaks the rule r of the provider
// release named provider, and what to change in v1.
func (c *converter) psmdbRefusal(provider string, r providers.Refusal, s providers.Shape) error {
	switch r.Rule {
	case providers.AdmitNameFormat:
		return fmt.Errorf("%s admits an RFC 1035 name, and %s isn't one: restore a backup of the database into one with such a name in v1 first", provider, s.Name)
	case providers.AdmitNameLength:
		return fmt.Errorf("%s admits a name of at most %s characters, and %s has %d: restore a backup of the database into one with a shorter name in v1 first",
			provider, r.Want, s.Name, len(s.Name),
		)
	case providers.AdmitMembers:
		n := *s.Members
		return fmt.Errorf("spec.replsets[0].size is %d, and %s admits an odd number of members: scale the database to %d or %d nodes in v1 first",
			n, provider, n-1, n+1,
		)
	case providers.AdmitConfigServersOdd:
		n := *s.ConfigServers
		return fmt.Errorf("spec.sharding.configsvrReplSet.size is %d, and %s admits an odd number of config servers: scale them to %d or %d in v1 first",
			n, provider, n-1, n+1,
		)
	case providers.AdmitConfigServersMin:
		return fmt.Errorf("spec.sharding.configsvrReplSet.size is %d, and %s admits at least %s config servers when the shards have more than one member: scale them to %s in v1 first",
			*s.ConfigServers, provider, r.Want, r.Want,
		)
	case providers.AdmitStorage:
		return fmt.Errorf("%s.resources.requests.storage is %s, and %s admits at least %s: expand the database's storage to at least %s in v1 first",
			c.sources[componentEngine]["storage"], s.Storage.String(), provider, r.Want, r.Want,
		)
	case providers.AdmitCPU:
		return psmdbLimitRefusal(corev1.ResourceCPU, "CPU", s.CPU, provider, r.Want)
	case providers.AdmitMemory:
		return psmdbLimitRefusal(corev1.ResourceMemory, "memory", s.Memory, provider, r.Want)
	default:
		return fmt.Errorf("%s refuses the database: %s", provider, r.Rule)
	}
}

func psmdbLimitRefusal(name corev1.ResourceName, what string, value *resource.Quantity, provider, minimum string) error {
	field := "spec.replsets[0].resources.limits." + string(name)
	if value == nil || value.IsZero() {
		return fmt.Errorf("%s is not set, and %s requires it, at least %s: set the database's %s to at least %s in v1 first",
			field, provider, minimum, what, minimum,
		)
	}
	return fmt.Errorf("%s is %s, and %s admits at least %s: raise the database's %s to at least %s in v1 first",
		field, value.String(), provider, minimum, what, minimum,
	)
}

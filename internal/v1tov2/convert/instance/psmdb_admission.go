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
	"regexp"

	"github.com/blang/semver/v4"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
)

// psmdbMaxNameLength is the longest Instance name the MongoDB provider
// admits, in every release.
const psmdbMaxNameLength = 22

// psmdbNameRegexp is the RFC 1035 label the MongoDB provider requires of an
// Instance name.
var psmdbNameRegexp = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

// psmdbMinimums are the smallest engine the MongoDB provider admits: its CPU
// and memory limits, which it requires, and its storage. They live in the
// provider's code (internal/provider/validate.go), so the conversion carries
// them, by the first release that enforces them.
//
// The selection of the provider release (openeverest/openeverest#3911) keeps
// the same table, to report the databases below them before the migration
// starts; the two should become one.
//
//nolint:gochecknoglobals // a table of constants
var psmdbMinimums = []psmdbMinimum{
	{
		since:   semver.MustParse("0.0.0"),
		cpu:     resource.MustParse("600m"),
		memory:  resource.MustParse("512Mi"),
		storage: resource.MustParse("1Gi"),
	},
	{
		// provider-percona-server-mongodb#192 aligned memory and storage
		// with v1.
		since:   semver.MustParse("0.6.2"),
		cpu:     resource.MustParse("600m"),
		memory:  resource.MustParse("512M"),
		storage: resource.MustParse("1G"),
	},
}

// psmdbMinimum is the minimums of a release of the MongoDB provider.
type psmdbMinimum struct {
	since                semver.Version
	cpu, memory, storage resource.Quantity
}

// checkPSMDBAdmission refuses an Instance the MongoDB provider's own
// Validate would refuse, which the conversion can't fix without changing
// what runs: the database must change in v1 first. It checks what that
// Validate checks without reading other objects.
func (c *converter) checkPSMDBAdmission() error {
	provider, minimums := c.psmdbRelease()
	engine := c.spec.Components[componentEngine]
	var errs []error
	errs = append(errs, psmdbCheckName(provider, c.db.Name)...)
	errs = append(errs, c.psmdbCheckEngine(provider, minimums, engine)...)
	if cfg, ok := c.spec.Components[componentConfigServer]; ok && cfg.Replicas != nil {
		switch n := *cfg.Replicas; {
		case n%2 == 0:
			errs = append(errs, fmt.Errorf("spec.sharding.configsvrReplSet.size is %d, and %s admits an odd number of config servers: scale them to %d or %d in v1 first",
				n, provider, n-1, n+1,
			))
		case n < 3 && engine.Replicas != nil && *engine.Replicas > 1:
			errs = append(errs, fmt.Errorf("spec.sharding.configsvrReplSet.size is %d, and %s admits at least 3 config servers when the shards have more than one member: scale them to 3 in v1 first",
				n, provider,
			))
		}
	}
	return errors.Join(errs...)
}

// psmdbRelease names the provider release and returns its minimums: those of
// the latest release when the Provider doesn't say which it is.
func (c *converter) psmdbRelease() (string, psmdbMinimum) {
	release := "the latest release"
	minimums := psmdbMinimums[len(psmdbMinimums)-1]
	if r := c.provider.Spec.Release; r != nil && r.Version != "" {
		release = r.Version
		if v, err := semver.ParseTolerant(r.Version); err == nil {
			for _, m := range psmdbMinimums {
				if v.GTE(m.since) {
					minimums = m
				}
			}
		}
	}
	return fmt.Sprintf("provider %s %s", c.provider.Name, release), minimums
}

func psmdbCheckName(provider, name string) []error {
	switch {
	case !psmdbNameRegexp.MatchString(name):
		return []error{fmt.Errorf("%s admits an RFC 1035 name, and %s isn't one: restore a backup of the database into one with such a name in v1 first", provider, name)}
	case len(name) > psmdbMaxNameLength:
		return []error{fmt.Errorf("%s admits a name of at most %d characters, and %s has %d: restore a backup of the database into one with a shorter name in v1 first",
			provider, psmdbMaxNameLength, name, len(name),
		)}
	}
	return nil
}

func (c *converter) psmdbCheckEngine(provider string, minimums psmdbMinimum, engine corev1alpha1.ComponentSpec) []error {
	var errs []error
	if n := engine.Replicas; n != nil && *n%2 == 0 {
		errs = append(errs, fmt.Errorf("spec.replsets[0].size is %d, and %s admits an odd number of members: scale the database to %d or %d nodes in v1 first",
			*n, provider, *n-1, *n+1,
		))
	}
	if s := engine.Storage; s != nil && s.Size.Cmp(minimums.storage) < 0 {
		errs = append(errs, fmt.Errorf("%s.resources.requests.storage is %s, and %s admits at least %s: expand the database's storage to at least %s in v1 first",
			c.sources[componentEngine]["storage"], s.Size.String(), provider, minimums.storage.String(), minimums.storage.String(),
		))
	}
	var limits corev1.ResourceList
	if engine.Resources != nil {
		limits = engine.Resources.Limits
	}
	for _, minimum := range []struct {
		name  corev1.ResourceName
		what  string
		value resource.Quantity
	}{{corev1.ResourceCPU, "CPU", minimums.cpu}, {corev1.ResourceMemory, "memory", minimums.memory}} {
		field := "spec.replsets[0].resources.limits." + string(minimum.name)
		switch value, ok := limits[minimum.name]; {
		case !ok || value.IsZero():
			errs = append(errs, fmt.Errorf("%s is not set, and %s requires it, at least %s: set the database's %s to at least %s in v1 first",
				field, provider, minimum.value.String(), minimum.what, minimum.value.String(),
			))
		case value.Cmp(minimum.value) < 0:
			errs = append(errs, fmt.Errorf("%s is %s, and %s admits at least %s: raise the database's %s to at least %s in v1 first",
				field, value.String(), provider, minimum.value.String(), minimum.what, minimum.value.String(),
			))
		}
	}
	return errs
}

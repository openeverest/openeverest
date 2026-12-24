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
	"errors"
	"fmt"
	"strings"

	"github.com/blang/semver/v4"
)

// Extension is what the tool chooses a release for: the provider of an
// engine, named like the engine types of a v1 DatabaseCluster
// (spec.engine.type), or the PMM monitoring integration.
type Extension string

// The extensions the tool chooses releases for.
const (
	PXC        Extension = "pxc"
	PSMDB      Extension = "psmdb"
	PostgreSQL Extension = "postgresql"
	PMM        Extension = "pmm"
)

// Extensions lists every Extension in the order results report them.
func Extensions() []Extension {
	return []Extension{PXC, PSMDB, PostgreSQL, PMM}
}

// Index entry types.
const (
	entryTypeProvider    = "provider"
	entryTypeIntegration = "integration"
)

// componentEngine is the component a Percona provider's bundles pin to the
// engine build.
const componentEngine = "engine"

// extensionInfo is what the tool knows about an extension.
type extensionInfo struct {
	// name is the extension as users see it: the name of its chart. The
	// index's entry names and the Provider objects' names vary from one
	// provider to another, so messages use this one.
	name string
	// entry is the name of the extension's entry in the hub index.
	entry string
	// entryType is the type of that entry.
	entryType string
	// operator names the Percona operator: "the <operator> operator".
	operator string
	// operatorChart is the Percona operator chart the provider chart bundles.
	operatorChart string
	// engineComponent is the component whose version a bundle pins to the
	// engine build.
	engineComponent string
	// seriesParts is how many leading parts of an engine build name its
	// series, the builds a cluster can move between in v1: 8.0 for
	// 8.0.42-33.1, 17 for 17.11.1-3.
	seriesParts int
	// lastMinors holds the last minor of each operator major that has a
	// successor, to carry the crVersion window across majors.
	lastMinors map[uint64]uint64
	// stamping is the change that stamps the extension's chart with the
	// OpenEverest it is built for; releases before it declare none.
	stamping string
}

func (e Extension) info() (extensionInfo, bool) {
	switch e {
	case PXC:
		return extensionInfo{
			name:            "provider-percona-xtradb-cluster",
			entry:           "percona-xtradb-cluster",
			entryType:       entryTypeProvider,
			operator:        "PXC",
			operatorChart:   "pxc-operator",
			engineComponent: componentEngine,
			seriesParts:     2,
			stamping:        "https://github.com/openeverest/provider-percona-xtradb-cluster/pull/79",
		}, true
	case PSMDB:
		return extensionInfo{
			name:            "provider-percona-server-mongodb",
			entry:           "percona-server-mongodb",
			entryType:       entryTypeProvider,
			operator:        "PSMDB",
			operatorChart:   "psmdb-operator",
			engineComponent: componentEngine,
			seriesParts:     2,
			stamping:        "https://github.com/openeverest/provider-percona-server-mongodb/pull/181",
		}, true
	case PostgreSQL:
		return extensionInfo{
			name:            "provider-percona-postgresql",
			entry:           "percona-postgresql",
			entryType:       entryTypeProvider,
			operator:        "PostgreSQL",
			operatorChart:   "pg-operator",
			engineComponent: componentEngine,
			seriesParts:     1,
			// pg-operator 2.9.0 was the last 2.x; 3.0.0 accepts clusters
			// at crVersion 2.8 and 2.9. A new operator major needs its
			// predecessor's last minor here.
			lastMinors: map[uint64]uint64{2: 9},
			stamping:   "https://github.com/openeverest/provider-percona-postgresql/pull/118",
		}, true
	case PMM:
		// monitoring-pmm 0.1.0 predates the stamp; its next release is
		// the first to declare a contract version
		// (openeverest/monitoring-pmm#27).
		return extensionInfo{
			name:      "monitoring-pmm",
			entry:     "monitoring-pmm",
			entryType: entryTypeIntegration,
			stamping:  "https://github.com/openeverest/monitoring-pmm/pull/22",
		}, true
	default:
		return extensionInfo{}, false
	}
}

// isEngine reports whether e is the provider of an engine.
func (e Extension) isEngine() bool {
	i, ok := e.info()
	return ok && i.entryType == entryTypeProvider
}

// ParseExtension returns the Extension named name: an Extension value or the
// name of its entry in the hub index.
func ParseExtension(name string) (Extension, error) {
	for _, e := range Extensions() {
		if i, _ := e.info(); name == string(e) || name == i.entry {
			return e, nil
		}
	}
	names := make([]string, 0, len(Extensions()))
	for _, e := range Extensions() {
		names = append(names, string(e))
	}
	return "", fmt.Errorf("unknown engine %q: use one of %s", name, strings.Join(names, ", "))
}

// ParsePins parses --provider values of the form <engine>=<version>, where
// <engine> is accepted by ParseExtension and <version> is a SemVer release.
func ParsePins(values []string) (map[Extension]string, error) {
	pins := make(map[Extension]string, len(values))
	var errs []error
	for _, v := range values {
		name, version, ok := strings.Cut(v, "=")
		if !ok || name == "" || version == "" {
			errs = append(errs, fmt.Errorf("--provider %q: want <engine>=<version>", v))
			continue
		}
		e, err := ParseExtension(name)
		if err != nil {
			errs = append(errs, fmt.Errorf("--provider %q: %w", v, err))
			continue
		}
		if _, err := semver.Parse(version); err != nil {
			errs = append(errs, fmt.Errorf("--provider %q: %q is not a SemVer version: %w", v, version, err))
			continue
		}
		if prev, dup := pins[e]; dup && prev != version {
			errs = append(errs, fmt.Errorf("--provider pins %s twice: %s and %s", e, prev, version))
			continue
		}
		pins[e] = version
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return pins, nil
}

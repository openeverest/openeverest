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

	"github.com/blang/semver/v4"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Minimums are the smallest engine a provider release admits: its CPU and
// memory limits, which it requires unless LimitsOptional, and its storage. A
// zero value has no minimum.
type Minimums struct {
	CPU     resource.Quantity
	Memory  resource.Quantity
	Storage resource.Quantity
	// LimitsOptional is set for a release that admits an engine without a
	// CPU or memory limit, and checks only the limits that are set.
	LimitsOptional bool
}

// minimumsSince are the minimums of the releases of a provider from Since
// on, until the next entry.
type minimumsSince struct {
	Minimums

	Since string
}

// minimumsOf returns the minimums each provider's admission enforces on the
// engine of an Instance, oldest release first. They live in the providers'
// code, so the tool carries them: assess reports the databases below them,
// and the conversion refuses them (convert/instance), from this one table.
//
// The PSMDB provider requires CPU and memory limits of at least 600m and
// 512Mi and storage of at least 1Gi in every release from 0.2.0 to 0.6.1
// (internal/provider/validate.go). From 0.6.2 on, it admits the 512M of
// memory and 1G of storage v1 accepted
// (provider-percona-server-mongodb#188). The PXC and PostgreSQL providers
// enforce no minimums.
//
// TODO(openeverest/openeverest#4098): the PSMDB release that ships
// provider-percona-server-mongodb#222 makes the engine's limits optional:
// add its row, with the same minimums and LimitsOptional, and refresh
// convert/instance/testdata/provider-psmdb.yaml with it. Until then the
// conversion refuses a MongoDB engine without limits that the release would
// admit as resources: {}.
func minimumsOf(e Extension) []minimumsSince {
	if e != PSMDB {
		return nil
	}
	return []minimumsSince{
		{
			Since: "0.0.0",
			Minimums: Minimums{
				CPU:     resource.MustParse("600m"),
				Memory:  resource.MustParse("512Mi"),
				Storage: resource.MustParse("1Gi"),
			},
		},
		{
			Since: "0.6.2",
			Minimums: Minimums{
				CPU:     resource.MustParse("600m"),
				Memory:  resource.MustParse("512M"),
				Storage: resource.MustParse("1G"),
			},
		},
	}
}

// ResourceMinimums returns the minimums release version of e's provider
// enforces on the engine, and false when it enforces none. A version that
// isn't SemVer gets the latest release's, as with Admit.
func ResourceMinimums(e Extension, version string) (Minimums, bool) {
	v, err := semver.ParseTolerant(version)
	if err != nil {
		// As Admit: the latest release's.
		return minimumsAt(e, nil)
	}
	return minimumsAt(e, &v)
}

// minimumsAt returns the minimums of release v of e's provider, or of its
// latest release when v is nil.
func minimumsAt(e Extension, v *semver.Version) (Minimums, bool) {
	all := minimumsOf(e)
	if len(all) == 0 {
		return Minimums{}, false
	}
	if v == nil {
		return all[len(all)-1].Minimums, true
	}
	var out *Minimums
	for _, m := range all {
		if since, err := semver.Parse(m.Since); err == nil && v.GTE(since) {
			out = &m.Minimums
		}
	}
	if out == nil {
		return Minimums{}, false
	}
	return *out, true
}

// AdmissionRule names a check of a provider's admission that the tool
// carries: one that needs nothing but the database, unlike the checks of
// the Provider's schemas, which the conversion runs (convert/instance).
type AdmissionRule string

// The admission rules. The Instance CRD enforces AdmitNameFormat whatever
// the provider; the PSMDB provider enforces the others, in every release,
// and the PXC and PostgreSQL providers none.
const (
	// AdmitNameFormat: the name is an RFC 1035 label of at most 63
	// characters.
	AdmitNameFormat AdmissionRule = "NameFormat"
	// AdmitNameLength: the name has at most Want characters.
	AdmitNameLength AdmissionRule = "NameLength"
	// AdmitMembers: the engine has an odd number of members.
	AdmitMembers AdmissionRule = "Members"
	// AdmitConfigServersOdd: a sharded cluster has an odd number of config
	// servers.
	AdmitConfigServersOdd AdmissionRule = "ConfigServersOdd"
	// AdmitConfigServersMin: a sharded cluster whose shards have more than
	// one member has at least Want config servers.
	AdmitConfigServersMin AdmissionRule = "ConfigServersMin"
	// AdmitCPU, AdmitMemory: the engine has a CPU or memory limit of at
	// least Want.
	AdmitCPU    AdmissionRule = "CPULimit"
	AdmitMemory AdmissionRule = "MemoryLimit"
	// AdmitStorage: the engine's storage is at least Want.
	AdmitStorage AdmissionRule = "Storage"
)

// psmdbMaxNameLength is the longest Instance name the PSMDB provider
// admits.
const psmdbMaxNameLength = 22

// minConfigServers is the fewest config servers the PSMDB provider admits
// when the shards have more than one member.
const minConfigServers = 3

// instanceName is the RFC 1035 label of at most 63 characters the Instance
// CRD requires of an Instance name.
var instanceName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

// AdmitsInstanceName reports whether the Instance CRD admits name.
func AdmitsInstanceName(name string) bool {
	return instanceName.MatchString(name)
}

// Shape is what admission looks at of a database. A nil field isn't
// checked, but the limits: a nil CPU or Memory is a limit that isn't set,
// which a provider that has minimums refuses unless they make limits
// optional.
type Shape struct {
	Name string
	// Members is the number of members of the engine, of each shard of a
	// sharded cluster.
	Members *int32
	// ConfigServers is the number of config servers of a sharded cluster.
	ConfigServers *int32
	CPU           *resource.Quantity
	Memory        *resource.Quantity
	Storage       *resource.Quantity
}

// Refusal is a rule of a provider's admission that a database breaks.
type Refusal struct {
	Rule AdmissionRule
	// Want is what the rule admits: the minimum of a limit or of the
	// storage, the longest name, or the fewest config servers. Empty for
	// the rules that have no value.
	Want string
}

// Admit returns the rules of release version of e's provider that a
// database of shape s breaks, or nil. A version that isn't SemVer gets the
// rules of the latest release.
func Admit(e Extension, version string, s Shape) []Refusal {
	var out []Refusal
	if !AdmitsInstanceName(s.Name) {
		out = append(out, Refusal{Rule: AdmitNameFormat})
	}
	if e != PSMDB {
		return out
	}
	var v *semver.Version
	if parsed, err := semver.ParseTolerant(version); err == nil {
		v = &parsed
	}
	out = append(out, psmdbShapeRefusals(s)...)
	if m, ok := minimumsAt(e, v); ok {
		out = append(out, minimumRefusals(m, s)...)
	}
	return out
}

// psmdbShapeRefusals returns the rules of the PSMDB provider about names and
// numbers of members that s breaks.
func psmdbShapeRefusals(s Shape) []Refusal {
	var out []Refusal
	if AdmitsInstanceName(s.Name) && len(s.Name) > psmdbMaxNameLength {
		out = append(out, Refusal{Rule: AdmitNameLength, Want: strconv.Itoa(psmdbMaxNameLength)})
	}
	if n := s.Members; n != nil && *n%2 == 0 {
		out = append(out, Refusal{Rule: AdmitMembers})
	}
	if n := s.ConfigServers; n != nil {
		switch {
		case *n%2 == 0:
			out = append(out, Refusal{Rule: AdmitConfigServersOdd})
		case *n < minConfigServers && s.Members != nil && *s.Members > 1:
			out = append(out, Refusal{Rule: AdmitConfigServersMin, Want: strconv.Itoa(minConfigServers)})
		}
	}
	return out
}

// minimumRefusals returns the minimums of m that s is below.
func minimumRefusals(m Minimums, s Shape) []Refusal {
	var out []Refusal
	if s.Storage != nil && !m.Storage.IsZero() && s.Storage.Cmp(m.Storage) < 0 {
		out = append(out, Refusal{Rule: AdmitStorage, Want: m.Storage.String()})
	}
	for _, l := range []struct {
		rule    AdmissionRule
		value   *resource.Quantity
		minimum resource.Quantity
	}{{AdmitCPU, s.CPU, m.CPU}, {AdmitMemory, s.Memory, m.Memory}} {
		unset := l.value == nil || l.value.IsZero()
		if l.minimum.IsZero() || (unset && m.LimitsOptional) {
			continue
		}
		if unset || l.value.Cmp(l.minimum) < 0 {
			out = append(out, Refusal{Rule: l.rule, Want: l.minimum.String()})
		}
	}
	return out
}

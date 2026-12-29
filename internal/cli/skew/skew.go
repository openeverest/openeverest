// everest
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

// Package skew holds the range of OpenEverest servers the CLI supports, and
// the rule that compares a server with it.
//
// The rule compares the server with the range, never with the CLI's own
// version: while the CLI is released with core, the range is derived from
// its version, and once it has a version line of its own only the range the
// build sets changes.
package skew

import (
	"fmt"
	"strconv"
	"strings"

	goversion "github.com/hashicorp/go-version"

	"github.com/openeverest/openeverest/v2/internal/version"
)

// The lowest and highest major.minor of the servers the CLI supports, such
// as 2.0 and 2.1, which the build sets through -ldflags (the Makefile's
// CLI_SUPPORTED_SERVERS_LOWEST and CLI_SUPPORTED_SERVERS_HIGHEST). Unset,
// the range is derived from the CLI's version.
var (
	Lowest  string //nolint:gochecknoglobals
	Highest string //nolint:gochecknoglobals
)

// InstallURL is the page that says how to install the CLI.
const InstallURL = "https://openeverest.io/docs/current/install/install_cli/"

// Release is a major.minor version.
type Release struct {
	Major uint64
	Minor uint64
}

// String returns the release as major.minor.
func (r Release) String() string {
	return fmt.Sprintf("%d.%d", r.Major, r.Minor)
}

// MarshalText encodes the release as major.minor, in JSON and YAML too.
func (r Release) MarshalText() ([]byte, error) { //nolint:unparam // encoding.TextMarshaler
	return []byte(r.String()), nil
}

func (r Release) less(o Release) bool {
	return r.Major < o.Major || (r.Major == o.Major && r.Minor < o.Minor)
}

// Range is the range of servers the CLI supports, both ends included.
type Range struct {
	Lowest  Release `json:"lowest"`
	Highest Release `json:"highest"`
}

// String returns the range as "lowest to highest".
func (r Range) String() string {
	return r.Lowest.String() + " to " + r.Highest.String()
}

// Contains reports whether rel is in the range.
func (r Range) Contains(rel Release) bool {
	return !rel.less(r.Lowest) && !r.Highest.less(rel)
}

// BuiltIn returns the range of this build: the one it sets, or else the one
// derived from its version. It returns false when it has neither, as a
// development build has no version to derive one from.
func BuiltIn() (Range, bool) {
	return Supported(Lowest, Highest, version.Version)
}

// Supported returns the range from lowest to highest when both are set, or
// else the one derived from cliVersion: one minor either side of it, the
// rule while the CLI is released with core. The Makefile checks lowest and
// highest; a pair it would refuse counts as unset. It returns false when
// there is neither range nor version, a development version counting as
// none.
func Supported(lowest, highest, cliVersion string) (Range, bool) {
	if lowest != "" && highest != "" {
		lo, okLo := parseMajorMinor(lowest)
		hi, okHi := parseMajorMinor(highest)
		if okLo && okHi && !hi.less(lo) {
			return Range{Lowest: lo, Highest: hi}, true
		}
	}

	v, ok := releaseOf(cliVersion)
	if !ok {
		return Range{}, false
	}
	r := Range{Lowest: v, Highest: Release{Major: v.Major, Minor: v.Minor + 1}}
	if v.Minor > 0 {
		r.Lowest.Minor--
	}
	return r, true
}

// Notice returns what to tell the user about a server that runs
// serverVersion, or "" when the server is in the range, when it is a
// development build, or when its version can't be read. A 1.x server is not
// this rule's case: a CLI for OpenEverest 2 refuses it.
func (r Range) Notice(cliVersion, serverVersion string) string {
	server, ok := releaseOf(serverVersion)
	if !ok || server.Major < 2 || r.Contains(server) {
		return ""
	}
	cli := "openeverest"
	if v := strings.TrimPrefix(cliVersion, "v"); v != "" {
		cli += " " + v
	}
	return fmt.Sprintf("%s supports OpenEverest servers %s; this server runs %s. Install an openeverest that supports %s: %s",
		cli, r, strings.TrimPrefix(serverVersion, "v"), server, InstallURL)
}

// BuiltInNotice returns the notice of the built-in range for a server that
// runs serverVersion, or "" when there is nothing to say or no range.
func BuiltInNotice(serverVersion string) string {
	r, ok := BuiltIn()
	if !ok {
		return ""
	}
	return r.Notice(version.Version, serverVersion)
}

// DevelopmentBuild reports whether this CLI is a development build: it
// has no version, one that is not a version, or a development one.
func DevelopmentBuild() bool {
	return version.Version == "" || !parses(version.Version) || version.IsDev(version.Version)
}

// Known reports whether serverVersion is a release this package can compare
// with a range: not empty, parsable and not a development version.
func Known(serverVersion string) bool {
	_, ok := releaseOf(serverVersion)
	return ok
}

// parses reports whether v is a version go-version parses; IsDev panics
// on one it doesn't.
func parses(v string) bool {
	_, err := goversion.NewVersion(v)
	return err == nil
}

// IsV1 reports whether serverVersion is an OpenEverest 1.x version, which
// no openeverest supports: everestctl is the CLI of 1.x.
func IsV1(serverVersion string) bool {
	r, ok := releaseOf(serverVersion)
	return ok && r.Major == 1
}

// releaseOf returns the major.minor of v, ignoring any pre-release or build
// suffix. It returns false when v is empty, unparsable or a development
// version.
func releaseOf(v string) (Release, bool) {
	if v == "" {
		return Release{}, false
	}
	parsed, err := goversion.NewVersion(v)
	if err != nil || version.IsDev(v) {
		return Release{}, false
	}
	segments := parsed.Segments64()
	return Release{Major: uint64(segments[0]), Minor: uint64(segments[1])}, true //nolint:gosec // go-version segments are never negative
}

// parseMajorMinor parses a major.minor such as 2.1.
func parseMajorMinor(s string) (Release, bool) {
	major, minor, ok := strings.Cut(s, ".")
	if !ok {
		return Release{}, false
	}
	ma, errMa := strconv.ParseUint(major, 10, 64)
	mi, errMi := strconv.ParseUint(minor, 10, 64)
	if errMa != nil || errMi != nil {
		return Release{}, false
	}
	return Release{Major: ma, Minor: mi}, true
}

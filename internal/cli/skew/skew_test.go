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

package skew

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/version"
)

func TestSupported(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		lowest, highest  string
		cliVersion       string
		want             string
		wantNoRangeFound bool
	}{
		{name: "set at build time", lowest: "2.0", highest: "2.3", cliVersion: "v2.0.0", want: "2.0 to 2.3"},
		{name: "set at build time, without a version", lowest: "2.1", highest: "2.2", want: "2.1 to 2.2"},
		{name: "set at build time, on a development build", lowest: "2.1", highest: "2.2", cliVersion: "v0.0.0-abc1234", want: "2.1 to 2.2"},
		{name: "derived: one minor either side", cliVersion: "v2.3.1", want: "2.2 to 2.4"},
		{name: "derived from X.0: no minor below 0", cliVersion: "v2.0.0", want: "2.0 to 2.1"},
		{name: "derived, ignoring a pre-release suffix", cliVersion: "v2.1.0-rc.1", want: "2.0 to 2.2"},
		{name: "derived, without the v", cliVersion: "2.1.0", want: "2.0 to 2.2"},
		{name: "only the lowest set: derived", lowest: "2.0", cliVersion: "v2.2.0", want: "2.1 to 2.3"},
		{name: "unparsable at build time: derived", lowest: "2", highest: "2.x", cliVersion: "v2.2.0", want: "2.1 to 2.3"},
		{name: "lowest above highest: derived", lowest: "2.3", highest: "2.1", cliVersion: "v2.2.0", want: "2.1 to 2.3"},
		{name: "neither range nor version", wantNoRangeFound: true},
		{name: "a development build without a range", cliVersion: "v0.0.0-abc1234", wantNoRangeFound: true},
		{name: "an unparsable version without a range", cliVersion: "dev", wantNoRangeFound: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, ok := Supported(tt.lowest, tt.highest, tt.cliVersion)
			if tt.wantNoRangeFound {
				assert.False(t, ok)
				return
			}
			require.True(t, ok)
			assert.Equal(t, tt.want, r.String())
		})
	}
}

func TestNotice(t *testing.T) {
	t.Parallel()

	const outside = "openeverest 2.1.0 supports OpenEverest servers 2.0 to 2.2; this server runs "
	derived, ok := Supported("", "", "v2.1.0")
	require.True(t, ok)
	built, ok := Supported("2.1", "2.1", "v2.1.0")
	require.True(t, ok)

	tests := []struct {
		name   string
		r      Range
		server string
		want   string
	}{
		{name: "same minor", r: derived, server: "v2.1.3"},
		{name: "one minor below", r: derived, server: "v2.0.0"},
		{name: "one minor above", r: derived, server: "v2.2.0"},
		{name: "a pre-release one minor above", r: derived, server: "2.2.0-rc.1"},
		{
			name:   "two minors below",
			r:      Range{Lowest: Release{2, 2}, Highest: Release{2, 4}},
			server: "v2.0.1",
			want:   "openeverest 2.1.0 supports OpenEverest servers 2.2 to 2.4; this server runs 2.0.1. Install an openeverest that supports 2.0: " + InstallURL,
		},
		{
			name:   "two minors above",
			r:      derived,
			server: "v2.3.0",
			want:   outside + "2.3.0. Install an openeverest that supports 2.3: " + InstallURL,
		},
		{
			name:   "a pre-release two minors above",
			r:      derived,
			server: "v2.3.0-rc.1",
			want:   outside + "2.3.0-rc.1. Install an openeverest that supports 2.3: " + InstallURL,
		},
		{
			name:   "the next major",
			r:      derived,
			server: "v3.0.0",
			want:   outside + "3.0.0. Install an openeverest that supports 3.0: " + InstallURL,
		},
		{
			name:   "set at build time: the range decides, not the CLI's version",
			r:      built,
			server: "v2.2.0",
			want:   "openeverest 2.1.0 supports OpenEverest servers 2.1 to 2.1; this server runs 2.2.0. Install an openeverest that supports 2.2: " + InstallURL,
		},
		{name: "a development build", r: derived, server: "v0.0.0-abc1234"},
		{name: "an unparsable version", r: derived, server: "not-a-version"},
		{name: "no version", r: derived, server: ""},
		{name: "a 1.x server is not this rule's case", r: derived, server: "v1.17.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.r.Notice("v2.1.0", tt.server))
		})
	}
}

func TestNoticeWithoutCLIVersion(t *testing.T) {
	t.Parallel()

	r, ok := Supported("2.0", "2.1", "")
	require.True(t, ok)
	assert.Equal(t,
		"openeverest supports OpenEverest servers 2.0 to 2.1; this server runs 2.3.0. Install an openeverest that supports 2.3: "+InstallURL,
		r.Notice("", "v2.3.0"))
}

func TestRangeJSON(t *testing.T) {
	t.Parallel()

	b, err := json.Marshal(Range{Lowest: Release{2, 0}, Highest: Release{2, 1}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"lowest":"2.0","highest":"2.1"}`, string(b))
}

func TestIsV1(t *testing.T) {
	t.Parallel()

	tests := []struct {
		version string
		want    bool
	}{
		{version: "v1.17.1", want: true},
		{version: "1.0.0", want: true},
		{version: "v1.18.0-rc.1", want: true},
		{version: "v2.0.0"},
		{version: "v0.0.0-abc1234"},
		{version: "not-a-version"},
		{version: ""},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, IsV1(tt.version))
		})
	}
}

//nolint:paralleltest // it sets the build's version.
func TestDevelopmentBuild(t *testing.T) {
	for _, tt := range []struct {
		version string
		want    bool
	}{
		{version: "", want: true},
		{version: "v0.0.0-abc1234", want: true},
		{version: "dev", want: true},
		{version: "v2.0.0"},
		{version: "v2.0.0-rc.1"},
	} {
		t.Run(tt.version, func(t *testing.T) {
			orig := version.Version
			version.Version = tt.version
			t.Cleanup(func() { version.Version = orig })
			assert.Equal(t, tt.want, DevelopmentBuild())
		})
	}
}

func TestKnown(t *testing.T) {
	t.Parallel()

	assert.True(t, Known("v2.1.0"))
	assert.True(t, Known("2.1.0-rc.1"))
	assert.False(t, Known("v0.0.0-abc1234"))
	assert.False(t, Known("[NOT INSTALLED]"))
	assert.False(t, Known(""))
}

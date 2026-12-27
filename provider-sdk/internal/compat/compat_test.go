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

package compat

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	alpha1 = "v2.0.0-alpha.1"
	pseudo = "v2.0.0-dev.2.0.20261123230825-5a38fe56add1"
)

func core(version string) Module {
	return Module{Path: CoreModule, Version: version}
}

func replaced(version, path, replacementVersion string) Module {
	m := core(version)
	m.Replace = &Module{Path: path, Version: replacementVersion}
	return m
}

func TestCheckCore(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		linked, required Module
		wantWarning      bool
		wantErr          string
	}{
		"same release": {
			linked: core(alpha1), required: core(alpha1),
		},
		"same pseudo-version": {
			linked: core(pseudo), required: core(pseudo),
		},
		"another release": {
			linked: core("v2.0.0-alpha.2"), required: core(alpha1),
			wantErr: "this provider-sdk links " + CoreModule + "@v2.0.0-alpha.2, but this module requires " + CoreModule + "@" + alpha1,
		},
		"same fork": {
			linked:   replaced(alpha1, "github.com/fork/openeverest/v2", "v2.0.0-alpha.1.1"),
			required: replaced(alpha1, "github.com/fork/openeverest/v2", "v2.0.0-alpha.1.1"),
		},
		"fork against upstream": {
			linked:   replaced(alpha1, "github.com/fork/openeverest/v2", "v2.0.0-alpha.1.1"),
			required: core(alpha1),
			wantErr:  "would stamp the chart for another OpenEverest",
		},
		"both from a local directory": {
			linked:      replaced(alpha1, "../openeverest", "(devel)"),
			required:    replaced(alpha1, "../openeverest", ""),
			wantWarning: true,
		},
		"both from a workspace": {
			linked:      core("(devel)"),
			required:    core(""),
			wantWarning: true,
		},
		"only the module replaces it with a directory": {
			linked:   core(alpha1),
			required: replaced(alpha1, "../openeverest", ""),
			wantErr:  "would stamp the chart for another OpenEverest",
		},
		"only the binary was built from a directory": {
			linked:   replaced(alpha1, "/src/openeverest", "(devel)"),
			required: core(alpha1),
			wantErr:  "run it as `go tool provider-sdk`",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			warning, err := CheckCore(tt.linked, tt.required)

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			if tt.wantWarning {
				assert.Contains(t, warning, "local directory")
			} else {
				assert.Empty(t, warning)
			}
		})
	}
}

// TestLinkedCoreIsRequiredCore checks the guard on this module, whose test
// binary is built with the api module its go.mod requires, as `go tool`
// builds provider-sdk with the api module of the provider's module.
func TestLinkedCoreIsRequiredCore(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	t.Parallel()

	linked, err := LinkedCore()
	require.NoError(t, err)
	required, err := RequiredCore(".")
	require.NoError(t, err)

	warning, err := CheckCore(linked, required)
	require.NoError(t, err)
	if required.local() {
		// In the OpenEverest repository this module builds the api module
		// from its directory, through a replace directive or the go.work
		// workspace, which CheckCore can only warn about.
		assert.True(t, linked.local(), linked.String())
		assert.Contains(t, warning, "comes from a local directory")
		return
	}
	assert.Equal(t, required.Version, linked.Version)
	assert.Empty(t, warning)
}

func TestCheckBinary(t *testing.T) {
	t.Parallel()

	const (
		sum      = "h1:d8T7SfAPsaTD4Ul9TeNcLU+icxkmihNALY1n/V6vqWo="
		otherSum = "h1:IJXaJ5bKCZBFtBDxUtmiJk2KC0mSPOzNtQZ/AUhoHWI="
	)
	dep := func(version, sum string) *debug.Module {
		return &debug.Module{Path: CoreModule, Version: version, Sum: sum}
	}
	binary := func(deps ...*debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{
			Path: "command-line-arguments",
			Deps: append([]*debug.Module{{Path: "k8s.io/api", Version: "v0.37.2"}}, deps...),
		}
	}
	withSum := func(m Module, sum string) Module {
		m.Sum = sum
		return m
	}
	fork := &debug.Module{Path: "github.com/fork/openeverest/v2", Version: "v2.0.0-alpha.1.1"}
	forked := dep(alpha1, "")
	forked.Replace = fork

	tests := map[string]struct {
		info       *debug.BuildInfo
		required   Module
		wantLinked Module
		wantErr    string
	}{
		"required release": {
			info:       binary(dep(alpha1, sum)),
			required:   withSum(core(alpha1), sum),
			wantLinked: withSum(core(alpha1), sum),
		},
		"required pseudo-version": {
			info:       binary(dep(pseudo, sum)),
			required:   withSum(core(pseudo), sum),
			wantLinked: withSum(core(pseudo), sum),
		},
		"checksum unknown": {
			info:       binary(dep(alpha1, sum)),
			required:   core(alpha1),
			wantLinked: withSum(core(alpha1), sum),
		},
		"another release": {
			info:       binary(dep("v2.0.0-alpha.2", sum)),
			required:   withSum(core(alpha1), sum),
			wantLinked: withSum(core("v2.0.0-alpha.2"), sum),
			wantErr: "links " + CoreModule + "@v2.0.0-alpha.2, but go.mod requires " + CoreModule + "@" + alpha1 +
				", whose contract version the chart is stamped with; build the image from the commit the chart is released from",
		},
		"another commit": {
			info:       binary(dep("v2.0.0-dev.2.0.20261125204444-7a9046c7adff", otherSum)),
			required:   withSum(core(pseudo), sum),
			wantLinked: withSum(core("v2.0.0-dev.2.0.20261125204444-7a9046c7adff"), otherSum),
			wantErr:    "links " + CoreModule + "@v2.0.0-dev.2.0.20261125204444-7a9046c7adff, but go.mod requires " + CoreModule + "@" + pseudo,
		},
		"same version, other code": {
			info:       binary(dep(alpha1, otherSum)),
			required:   withSum(core(alpha1), sum),
			wantLinked: withSum(core(alpha1), otherSum),
			wantErr:    "links " + CoreModule + "@" + alpha1 + " with the checksum " + otherSum + ", but go.sum records " + sum,
		},
		"same fork": {
			info:       binary(forked),
			required:   replaced(alpha1, fork.Path, fork.Version),
			wantLinked: replaced(alpha1, fork.Path, fork.Version),
		},
		"built with a fork": {
			info:       binary(forked),
			required:   core(alpha1),
			wantLinked: replaced(alpha1, fork.Path, fork.Version),
			wantErr:    "links " + CoreModule + "@" + alpha1 + " => " + fork.Path + "@" + fork.Version + ", but go.mod requires",
		},
		"built from a local directory": {
			info:       binary(&debug.Module{Path: CoreModule, Version: alpha1, Replace: &debug.Module{Path: "../openeverest", Version: "(devel)"}}),
			required:   replaced(alpha1, "../openeverest", ""),
			wantLinked: replaced(alpha1, "../openeverest", "(devel)"),
			wantErr:    "links " + CoreModule + " from a local directory, ../openeverest, whose contract version nothing records",
		},
		"no core": {
			info:     binary(),
			required: core(alpha1),
			wantErr:  "does not link " + CoreModule,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			linked, err := CheckBinary(tt.info, tt.required)

			assert.Equal(t, tt.wantLinked, linked)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestReleaseProblems(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		required Module
		version  string
		want     []string
	}{
		"released core": {
			required: core(alpha1), version: "2.0.0-alpha.1",
		},
		"development contract version": {
			required: core(alpha1), version: "2.0.0-alpha.1.next",
			want: []string{"built against an unreleased OpenEverest (2.0.0-alpha.1.next)"},
		},
		"development contract version after a GA release": {
			required: core("v2.0.0"), version: "2.1.0-alpha.0",
			want: []string{"built against an unreleased OpenEverest (2.1.0-alpha.0)"},
		},
		"pseudo-version, contract changed since the last release": {
			required: core(pseudo), version: "2.0.0-alpha.1.next",
			want: []string{"built against an unreleased OpenEverest (2.0.0-alpha.1.next)"},
		},
		"core dev build": {
			required: core("v2.0.0-dev.4"), version: "2.0.0-dev.4",
		},
		"pseudo-version, contract of a release": {
			required: core(pseudo), version: "2.0.0-alpha.1",
		},
		"replaced by a fork release": {
			required: replaced(alpha1, "github.com/fork/openeverest/v2", "v2.0.0-alpha.1"), version: "2.0.0-alpha.1",
			want: []string{"go.mod replaces " + CoreModule},
		},
		"replaced by a directory": {
			required: replaced(alpha1, "../openeverest", ""), version: "2.0.0-alpha.1",
			want: []string{"go.mod replaces " + CoreModule},
		},
		"workspace module": {
			required: core(""), version: "2.0.0-alpha.1",
			want: []string{CoreModule + " comes from a local directory"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := ReleaseProblems(tt.required, tt.version)

			require.Len(t, got, len(tt.want))
			for i, want := range tt.want {
				assert.Contains(t, got[i], want)
			}
		})
	}
}

func TestLibraryReleaseProblems(t *testing.T) {
	t.Parallel()

	const pseudoVersion = "a pseudo-version, not a tag"
	tests := map[string]struct {
		required Module
		want     []string
	}{
		"pre-release tag": {required: core(alpha1)},
		"release tag":     {required: core("v2.0.0")},
		"dev tag":         {required: core("v2.0.0-dev.2")},
		"pseudo-version of main after a dev tag": {
			required: core(pseudo),
			want:     []string{"requires " + CoreModule + "@" + pseudo + ", " + pseudoVersion},
		},
		"pseudo-version after a pre-release tag": {
			required: core("v2.0.0-alpha.1.0.20261125185706-a1ddf4732eeb"),
			want:     []string{pseudoVersion},
		},
		"pseudo-version after a release tag": {
			required: core("v2.0.1-0.20261125185706-a1ddf4732eeb"),
			want:     []string{pseudoVersion},
		},
		"pseudo-version without a tag": {
			required: core("v2.0.0-20261125185706-a1ddf4732eeb"),
			want:     []string{pseudoVersion},
		},
		"replaced by a fork release": {
			required: replaced(alpha1, "github.com/fork/openeverest/v2", alpha1),
			want:     []string{"replaces " + CoreModule + " with github.com/fork/openeverest/v2@" + alpha1},
		},
		"replaced by a directory": {
			required: replaced(alpha1, "../openeverest", ""),
			want:     []string{"replaces " + CoreModule + " with ../openeverest"},
		},
		"pseudo-version replaced by a directory": {
			required: replaced(pseudo, "../openeverest", ""),
			want:     []string{"replaces " + CoreModule, pseudoVersion},
		},
		"workspace module": {
			required: core(""),
			want:     []string{"builds " + CoreModule + " from a local directory"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := LibraryReleaseProblems(tt.required)

			require.Len(t, got, len(tt.want))
			for i, want := range tt.want {
				assert.Contains(t, got[i], want)
			}
		})
	}
}

func TestRequiredCoreIn(t *testing.T) {
	t.Parallel()

	const header = "module example.com/provider\n\ngo 1.27.1\n\nrequire " + CoreModule + " " + alpha1 + "\n"
	tests := map[string]struct {
		goMod   string
		want    Module
		wantErr string
	}{
		"tag": {
			goMod: header,
			want:  core(alpha1),
		},
		"pseudo-version": {
			goMod: "module example.com/provider\n\nrequire " + CoreModule + " " + pseudo + "\n",
			want:  core(pseudo),
		},
		"replaced by a directory": {
			goMod: header + "\nreplace " + CoreModule + " => ../openeverest\n",
			want:  replaced(alpha1, "../openeverest", ""),
		},
		"required version replaced by a fork": {
			goMod: header + "\nreplace " + CoreModule + " " + alpha1 + " => github.com/fork/openeverest/v2 v2.0.0-alpha.1.1\n",
			want:  replaced(alpha1, "github.com/fork/openeverest/v2", "v2.0.0-alpha.1.1"),
		},
		"another version replaced": {
			goMod: header + "\nreplace " + CoreModule + " v2.0.0-alpha.2 => ../openeverest\n",
			want:  core(alpha1),
		},
		"another module replaced": {
			goMod: header + "\nreplace k8s.io/api => ../api\n",
			want:  core(alpha1),
		},
		"core not required": {
			goMod:   "module example.com/provider\n\nrequire k8s.io/api v0.37.2\n",
			wantErr: "go.mod does not require " + CoreModule,
		},
		"invalid go.mod": {
			goMod:   "module example.com/provider\n\nrequire " + CoreModule + "\n",
			wantErr: "parsing go.mod",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := RequiredCoreIn("go.mod", []byte(tt.goMod))

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFloor(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"2.0.0-alpha.1":      "This build works with OpenEverest 2.0.0-alpha.1 and later.",
		"2.0.0":              "This build works with OpenEverest 2.0.0 and later.",
		"2.0.0-dev.4":        "This build works with OpenEverest 2.0.0-dev.4 and later.",
		"2.0.0-alpha.1.next": "Built against an unreleased OpenEverest (2.0.0-alpha.1.next); it cannot be published until that OpenEverest is released.",
		"2.1.0-alpha.0":      "Built against an unreleased OpenEverest (2.1.0-alpha.0); it cannot be published until that OpenEverest is released.",
	}
	for version, want := range tests {
		t.Run(version, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, want, Floor(version))
		})
	}
}

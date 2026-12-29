// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultConfig(t *testing.T) {
	t.Parallel()
	cfg, err := parseConfig(defaultConfig)
	require.NoError(t, err)
	byName := cfg.byName()

	pmm := byName["monitoring-pmm"]
	require.NotNil(t, pmm)
	assert.Equal(t, []string{"api"}, pmm.Exports)
	for _, name := range []string{
		"provider-percona-postgresql", "provider-percona-server-mongodb",
		"provider-percona-server-mysql", "provider-percona-xtradb-cluster",
	} {
		rc := byName[name]
		require.NotNil(t, rc, name)
		assert.Equal(t, "1.0.0", rc.GAVersion, name)
		assert.Equal(t, []string{"monitoring-pmm"}, rc.After, name)
		assert.Equal(t, "monitoring-pmm", rc.Requires["github.com/openeverest/monitoring-pmm/api"], name)
	}
	gaVersions := 0
	for _, rc := range cfg.Repositories {
		if rc.GAVersion != "" {
			gaVersions++
		}
		assert.NotEmpty(t, rc.Kind, rc.Name)
		assert.Equal(t, rc.Kind != kindPlugin && rc.Release != releaseNone && rc.Name != "provider-kserve" &&
			rc.Name != "provider-kubeai" && rc.Name != "provider-mariadb" && rc.Name != "provider-valkey",
			*rc.ReadmeRow, "%s: only the repositories whose release checks the README get a row", rc.Name)
	}
	assert.Equal(t, 4, gaVersions, "only the four Percona providers go to 1.0.0")
	assert.NotEmpty(t, byName["plugin-hub"].Skip, "Plugin Hub is released by hand")
	assert.Equal(t, releaseDispatch, byName["provider-kubeai"].Release)
	assert.Equal(t, "my-plugin", byName["generic-plugin-template"].Chart)
	assert.Equal(t, "provider-tidb", byName["provider-tidb"].Chart)
}

func TestParseConfigRefuses(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ yaml, err string }{
		"duplicate": {
			"repositories: [{name: a, kind: plugin}, {name: a, kind: plugin}]", "lists a twice",
		},
		"unknown dependency": {
			"repositories: [{name: a, kind: plugin, after: [b]}]", "depends on b, which it does not list",
		},
		"cycle": {
			"repositories: [{name: a, kind: plugin, after: [b]}, {name: b, kind: plugin, after: [a]}]", "form a cycle",
		},
		"requires outside after": {
			"repositories: [{name: a, kind: plugin, exports: [api]}, {name: b, kind: provider, requires: {example.com/a/api: a}}]", "not in its after list",
		},
		"kind": {
			"repositories: [{name: a, kind: operator}]", `kind "operator"`,
		},
		"release": {
			"repositories: [{name: a, kind: plugin, release: helm}]", `release "helm"`,
		},
		"gaVersion": {
			"repositories: [{name: a, kind: plugin, gaVersion: one}]", `gaVersion "one"`,
		},
		"export": {
			"repositories: [{name: a, kind: plugin, exports: [../x]}]", `export "../x"`,
		},
		"unknown field": {
			"repositories: [{name: a, kind: plugin, colour: red}]", "colour",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseConfig([]byte(tc.yaml))
			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestSelectRepos(t *testing.T) {
	t.Parallel()
	cfg, err := parseConfig([]byte("repositories: [{name: a, kind: plugin}, {name: b, kind: plugin}, {name: c, kind: plugin}]"))
	require.NoError(t, err)
	got, err := cfg.selectRepos([]string{"c", "a"})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "a", got[0].Name, "in the order of the configuration")
	assert.Equal(t, "c", got[1].Name)

	all, err := cfg.selectRepos(nil)
	require.NoError(t, err)
	assert.Len(t, all, 3)

	_, err = cfg.selectRepos([]string{"d"})
	require.ErrorContains(t, err, "no repository d")
}

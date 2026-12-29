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
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveCoreModules(t *testing.T) {
	t.Parallel()
	tags := []string{
		"v2.0.0-rc.1", "api/v2.0.0-rc.1", "client/v2.0.0-rc.1", "provider-runtime/v2.0.0-rc.1", "provider-sdk/v2.0.0-rc.1", "backupstorageclasses/v2.0.0-rc.1",
		"v2.0.0-rc.2", "api/v2.0.0-rc.2", "client/v2.0.0-rc.2", "provider-runtime/v2.0.0-rc.2", "provider-sdk/v2.0.0-rc.2",
		"v2.0.0", "api/v2.0.0", "client/v2.0.0",
		"v2.1.0", "api/v2.1.0", "client/v2.1.0", "provider-runtime/v2.1.0", "provider-sdk/v2.1.0", "backupstorageclasses/v2.1.0",
		"api/v3.0.0", "v1.17.0", "api/v2.0.0+build",
	}
	got, err := resolveCoreModules("v2.0.0", tags)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		apiModule:                             "v2.0.0",
		coreRepo + "/client/v2":               "v2.0.0",
		coreRepo + "/provider-runtime/v2":     "v2.0.0-rc.2",
		sdkModule:                             "v2.0.0-rc.2",
		coreRepo + "/backupstorageclasses/v2": "v2.0.0-rc.1",
	}, got, "a set that did not change keeps its latest tag below the release")

	_, err = resolveCoreModules("v2.0.1", tags)
	require.ErrorContains(t, err, "no tag api/v2.0.1")

	_, err = resolveCoreModules("v2.0.0", []string{"api/v2.0.0"})
	require.ErrorContains(t, err, "no tag of provider-runtime")
}

func TestLatestRelease(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "v0.10.0", latestRelease([]string{"v0.9.0", "v0.10.0", "v0.11.0-rc.1", "v1", "api/v0.12.0", "latest"}))
	assert.Empty(t, latestRelease([]string{"v0.1.0-rc.1"}))
	assert.Empty(t, latestRelease(nil))
}

func TestNextVersion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		latest, ga, core, want, err string
	}{
		"rc: next minor":                  {"v0.7.3", "", "v2.0.0-rc.1", "0.8.0", ""},
		"rc: next minor, gaVersion aside": {"v0.7.3", "1.0.0", "v2.0.0-rc.3", "0.8.0", ""},
		"ga: gaVersion":                   {"v0.8.0", "1.0.0", "v2.0.0", "1.0.0", ""},
		"ga: next minor":                  {"v0.9.0", "", "v2.0.0", "0.10.0", ""},
		"never released":                  {"", "", "v2.0.0", "0.1.0", ""},
		"never released, ga":              {"", "1.0.0", "v2.0.0", "1.0.0", ""},
		"gaVersion released":              {"v1.0.0", "1.0.0", "v2.0.0", "", "released already"},
		"after 1.0":                       {"v1.0.0", "", "v2.1.0", "1.1.0", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := nextVersion(tc.latest, tc.ga, tc.core)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPluginPackages(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(sub, content string) {
		p := filepath.Join(dir, "ui", "packages", sub, "package.json")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	write("plugin-sdk", `{"name": "@openeverest/plugin-sdk", "version": "0.5.0"}`)
	write("plugin-theme", `{"name": "@openeverest/plugin-theme", "version": "0.2.0"}`)
	got, err := pluginPackages(dir)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{pluginSDKPackage: "0.5.0", pluginThemePackage: "0.2.0"}, got)

	write("plugin-theme", `{"name": "@openeverest/other", "version": "0.2.0"}`)
	_, err = pluginPackages(dir)
	require.ErrorContains(t, err, "not a version of @openeverest/plugin-theme")
}

// TestReachableTags resolves the modules of a release from the tags its
// history holds: a release whose sdk set did not change keeps the set's
// tag on its line, not a later one of another release branch.
func TestReachableTags(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	commit := func(msg string, tags ...string) {
		git(t, dir, "commit", "--quiet", "--allow-empty", "--message", msg)
		for _, tag := range tags {
			git(t, dir, "tag", tag)
		}
	}
	git(t, dir, "init", "--quiet")
	commit("2.0.0", "v2.0.0", "api/v2.0.0", "client/v2.0.0", "provider-runtime/v2.0.0", "provider-sdk/v2.0.0", "backupstorageclasses/v2.0.0")
	git(t, dir, "checkout", "--quiet", "-b", "release-2.0")
	commit("2.0.1", "v2.0.1", "api/v2.0.1", "client/v2.0.1", "provider-runtime/v2.0.1", "provider-sdk/v2.0.1")
	git(t, dir, "checkout", "--quiet", "main")
	commit("2.1.0", "v2.1.0", "api/v2.1.0", "client/v2.1.0", "backupstorageclasses/v2.1.0")

	sh := &shell{log: io.Discard}
	tags, err := reachableTags(t.Context(), sh, dir)
	require.NoError(t, err)
	got, err := resolveCoreModules("v2.1.0", tags)
	require.NoError(t, err)
	assert.Equal(t, "v2.0.0", got[sdkModule], "the sdk set kept its tag on main, not that of release-2.0")
	assert.Equal(t, "v2.0.0", got[coreRepo+"/provider-runtime/v2"])
	assert.Equal(t, "v2.1.0", got[coreRepo+"/backupstorageclasses/v2"])

	shallow := filepath.Join(t.TempDir(), "shallow")
	git(t, "", "clone", "--quiet", "--depth", "1", "file://"+dir, shallow)
	_, err = reachableTags(t.Context(), sh, shallow)
	require.ErrorContains(t, err, "shallow clone")
}

// TestMigrateArgs passes provider-sdk migrate the modules a release kept
// at an earlier tag, so it does not require them at the release's version.
func TestMigrateArgs(t *testing.T) {
	t.Parallel()
	x := &runner{opts: options{coreTag: "v2.1.0"}, modules: map[string]string{
		apiModule:                             "v2.1.0",
		coreRepo + "/client/v2":               "v2.1.0",
		coreRepo + "/provider-runtime/v2":     "v2.1.0-rc.2",
		sdkModule:                             "v2.1.0-rc.2",
		coreRepo + "/backupstorageclasses/v2": "v2.1.0",
	}}
	assert.Equal(t, []string{
		"migrate", "--version", "v2.1.0",
		"--module-version", coreRepo + "/provider-runtime/v2@v2.1.0-rc.2",
		"--module-version", sdkModule + "@v2.1.0-rc.2",
	}, x.migrateArgs())
}

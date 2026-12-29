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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/semver"
)

// coreRepo is the OpenEverest repository, whose module paths start with
// it.
const coreRepo = "github.com/openeverest/openeverest"

// coreModule is a Go module of the OpenEverest repository an extension
// may require.
type coreModule struct {
	path, dir string
}

// coreModules are the modules of the OpenEverest repository an extension
// may require, with the directory of each, which prefixes its tags.
func coreModules() []coreModule {
	return []coreModule{
		{coreRepo + "/api/v2", "api"},
		{coreRepo + "/provider-runtime/v2", "provider-runtime"},
		{coreRepo + "/backupstorageclasses/v2", "backupstorageclasses"},
		{coreRepo + "/client/v2", "client"},
		{coreRepo + "/provider-sdk/v2", "provider-sdk"},
	}
}

// The module of the API types and the contract, which every release of
// core tags, and provider-sdk, whose commands the run uses.
const (
	apiModule = coreRepo + "/api/v2"
	sdkModule = coreRepo + "/provider-sdk/v2"
)

// resolveCoreModules returns the version of each module of coreModules at
// the core release coreTag, from the tags of the OpenEverest repository.
// The api module is tagged at every release. The others are released in
// sets that keep their latest tag when nothing in them changed, so each
// gets the highest of its tags not above coreTag.
func resolveCoreModules(coreTag string, tags []string) (map[string]string, error) {
	res := map[string]string{}
	for _, m := range coreModules() {
		best := ""
		for _, t := range tags {
			v, ok := strings.CutPrefix(t, m.dir+"/")
			if !ok || !semver.IsValid(v) || semver.Build(v) != "" || semver.Major(v) != semver.Major(coreTag) {
				continue
			}
			if semver.Compare(v, coreTag) <= 0 && semver.Compare(v, best) > 0 {
				best = v
			}
		}
		if best == "" {
			return nil, fmt.Errorf("the OpenEverest repository has no tag of %s at or below %s", m.dir, coreTag)
		}
		res[m.path] = best
	}
	if res[apiModule] != coreTag {
		return nil, fmt.Errorf("the OpenEverest repository has no tag api/%s: %s is not a core release", coreTag, coreTag)
	}
	return res, nil
}

// latestRelease returns the highest release tag vX.Y.Z of tags, not a
// pre-release, or "" when there is none.
func latestRelease(tags []string) string {
	best := ""
	for _, t := range tags {
		if !semver.IsValid(t) || semver.Prerelease(t) != "" || semver.Build(t) != "" || t != semver.Canonical(t) {
			continue
		}
		if semver.Compare(t, best) > 0 {
			best = t
		}
	}
	return best
}

// nextVersion returns the version, without a v, to release a repository
// whose latest release tag is latest as: gaVersion when coreTag is a final
// release and the repository has one, otherwise the next minor of latest,
// or 0.1.0 for a repository never released.
func nextVersion(latest, gaVersion, coreTag string) (string, error) {
	if gaVersion != "" && semver.Prerelease(coreTag) == "" {
		if latest != "" && semver.Compare(latest, "v"+gaVersion) >= 0 {
			return "", fmt.Errorf("its gaVersion %s is released already, as %s", gaVersion, latest)
		}
		return gaVersion, nil
	}
	if latest == "" {
		return "0.1.0", nil
	}
	var major, minor int
	if _, err := fmt.Sscanf(semver.MajorMinor(latest), "v%d.%d", &major, &minor); err != nil {
		return "", fmt.Errorf("reading the version %s: %w", latest, err)
	}
	return fmt.Sprintf("%d.%d.0", major, minor+1), nil
}

// The npm packages core publishes for plugins.
const (
	pluginSDKPackage   = "@openeverest/plugin-sdk"
	pluginThemePackage = "@openeverest/plugin-theme"
)

// pluginPackages returns the version of each npm package core publishes for
// plugins, as the checkout of core in coreDir carries it.
func pluginPackages(coreDir string) (map[string]string, error) {
	res := map[string]string{}
	for pkg, dir := range map[string]string{pluginSDKPackage: "plugin-sdk", pluginThemePackage: "plugin-theme"} {
		data, err := os.ReadFile(filepath.Join(coreDir, "ui", "packages", dir, "package.json")) //nolint:gosec // a file of the core checkout
		if err != nil {
			return nil, fmt.Errorf("reading the version of %s: %w", pkg, err)
		}
		var pj struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(data, &pj); err != nil {
			return nil, fmt.Errorf("reading the version of %s: %w", pkg, err)
		}
		if pj.Name != pkg || !semver.IsValid("v"+pj.Version) {
			return nil, fmt.Errorf("ui/packages/%s/package.json is %s %q, not a version of %s", dir, pj.Name, pj.Version, pkg)
		}
		res[pkg] = pj.Version
	}
	return res, nil
}

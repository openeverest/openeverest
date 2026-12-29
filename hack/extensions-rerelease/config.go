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
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
	"sigs.k8s.io/yaml"
)

// The kinds of extension repository.
const (
	kindProvider   = "provider"
	kindMonitoring = "monitoring"
	kindPlugin     = "plugin"
)

// How a repository is released.
const (
	// releaseTag pushes the tag vX.Y.Z, which starts the repository's own
	// release workflows.
	releaseTag = "tag"
	// releaseDispatch runs the repository's release.yaml with the input
	// version, which tags.
	releaseDispatch = "dispatch"
	// releaseNone pushes the commit and never tags.
	releaseNone = "none"
)

// config is repos.yaml.
type config struct {
	Repositories []repoConfig `json:"repositories"`
}

// repoConfig is one repository of repos.yaml.
type repoConfig struct {
	Name      string            `json:"name"`
	Kind      string            `json:"kind"`
	GAVersion string            `json:"gaVersion,omitempty"`
	After     []string          `json:"after,omitempty"`
	Requires  map[string]string `json:"requires,omitempty"`
	Exports   []string          `json:"exports,omitempty"`
	Release   string            `json:"release,omitempty"`
	Generate  []string          `json:"generate,omitempty"`
	Build     []string          `json:"build,omitempty"`
	Test      []string          `json:"test,omitempty"`
	ReadmeRow *bool             `json:"readmeRow,omitempty"`
	Chart     string            `json:"chart,omitempty"`
	Skip      string            `json:"skip,omitempty"`
}

// parseConfig parses and checks repos.yaml, and fills in the defaults.
func parseConfig(data []byte) (*config, error) {
	var cfg config
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return nil, fmt.Errorf("repos.yaml: %w", err)
	}
	seen := map[string]bool{}
	for i := range cfg.Repositories {
		r := &cfg.Repositories[i]
		if r.Name == "" {
			return nil, fmt.Errorf("repos.yaml: repository %d has no name", i+1)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("repos.yaml lists %s twice", r.Name)
		}
		seen[r.Name] = true
		if err := r.defaults(); err != nil {
			return nil, fmt.Errorf("repos.yaml: %s: %w", r.Name, err)
		}
	}
	for _, r := range cfg.Repositories {
		for _, dep := range r.dependencies() {
			if !seen[dep] {
				return nil, fmt.Errorf("repos.yaml: %s depends on %s, which it does not list", r.Name, dep)
			}
		}
	}
	if cycle := cfg.cycle(); cycle != "" {
		return nil, fmt.Errorf("repos.yaml: the dependencies of %s form a cycle", cycle)
	}
	return &cfg, nil
}

func (r *repoConfig) defaults() error {
	if err := r.checkKinds(); err != nil {
		return err
	}
	if r.ReadmeRow == nil {
		row := r.Kind != kindPlugin
		r.ReadmeRow = &row
	}
	if r.Chart == "" {
		r.Chart = r.Name
	}
	return r.checkModules()
}

// checkKinds checks the kind, the release and the GA version of r.
func (r *repoConfig) checkKinds() error {
	switch r.Kind {
	case kindProvider, kindMonitoring, kindPlugin:
	default:
		return fmt.Errorf("kind %q is none of %s, %s and %s", r.Kind, kindProvider, kindMonitoring, kindPlugin)
	}
	switch r.Release {
	case "":
		r.Release = releaseTag
	case releaseTag, releaseDispatch, releaseNone:
	default:
		return fmt.Errorf("release %q is none of %s, %s and %s", r.Release, releaseTag, releaseDispatch, releaseNone)
	}
	if r.GAVersion != "" && !semver.IsValid("v"+r.GAVersion) {
		return fmt.Errorf("gaVersion %q is not a version such as 1.0.0", r.GAVersion)
	}
	return nil
}

// checkModules checks the exports and the requirements of r.
func (r *repoConfig) checkModules() error {
	for _, dir := range r.Exports {
		if dir == "" || dir == "." || strings.HasPrefix(dir, "/") || strings.Contains(dir, "..") {
			return fmt.Errorf("export %q is not a directory of the repository", dir)
		}
	}
	for mod, from := range r.Requires {
		if from == "" {
			return fmt.Errorf("requires %s from no repository", mod)
		}
		if !slices.Contains(r.After, from) {
			return fmt.Errorf("requires %s from %s, which is not in its after list", mod, from)
		}
	}
	return nil
}

// dependencies returns the repositories r waits for.
func (r *repoConfig) dependencies() []string {
	return r.After
}

// cycle returns a repository whose dependencies lead back to it, or "".
func (c *config) cycle() string {
	byName := c.byName()
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(name string) bool
	visit = func(name string) bool {
		switch state[name] {
		case 1:
			return true
		case 2:
			return false
		}
		state[name] = 1
		if slices.ContainsFunc(byName[name].dependencies(), visit) {
			return true
		}
		state[name] = 2
		return false
	}
	for _, r := range c.Repositories {
		if visit(r.Name) {
			return r.Name
		}
	}
	return ""
}

func (c *config) byName() map[string]*repoConfig {
	m := map[string]*repoConfig{}
	for i := range c.Repositories {
		m[c.Repositories[i].Name] = &c.Repositories[i]
	}
	return m
}

// selectRepos returns the repositories of names, in the order of the
// configuration, or all of them when names is empty.
func (c *config) selectRepos(names []string) ([]*repoConfig, error) {
	byName := c.byName()
	var unknown []string
	for _, n := range names {
		if byName[n] == nil {
			unknown = append(unknown, n)
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("repos.yaml lists no repository %s", strings.Join(unknown, ", "))
	}
	var res []*repoConfig
	for i := range c.Repositories {
		r := &c.Repositories[i]
		if len(names) == 0 || slices.Contains(names, r.Name) {
			res = append(res, r)
		}
	}
	if len(res) == 0 {
		return nil, errors.New("no repository selected")
	}
	return res, nil
}

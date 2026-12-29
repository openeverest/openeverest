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

// Command release-modules plans and prepares the Go module tags of a release
// of OpenEverest, from the module sets of versions.yaml.
//
//	release-modules plan -version X.Y.Z    print what each module is released as
//	release-modules apply -version X.Y.Z   require every module of this repository at that
//	release-modules tags -version X.Y.Z    print the tags to push, one a line
//	release-modules modules -version X.Y.Z print module@version for each tag, one a line
//
// The core set is tagged at every release. A companion set is tagged at the
// release's version when one of its modules changed since the set's latest
// tag, and keeps that tag otherwise. apply then sets, in every go.mod of
// the repository, the requirement on each module of the repository to the
// version the plan gives it, so that a module fetched at its tag requires
// modules that exist; the replace directives that point at their
// directories stay, as only the main module's replaces apply.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
	"sigs.k8s.io/yaml"
)

// config is versions.yaml.
type config struct {
	Sets []moduleSet `json:"sets"`
	// Pins are files other than go.mod that require modules of this
	// repository, one "<module path> <version>" a line, such as the go.mod
	// template of the provider-sdk scaffold.
	Pins []string `json:"pins"`
}

// moduleSet is a set of modules released together, at one version.
type moduleSet struct {
	Name string `json:"name"`
	// Always is whether every release tags the set.
	Always  bool     `json:"always"`
	Modules []string `json:"modules"`
}

// release is what a release does with one module.
type release struct {
	Set string
	// Dir is the directory of the module's go.mod, relative to the root.
	Dir string
	// Path is the module path.
	Path string
	// Version is the version the release gives the module, such as
	// v2.1.0.
	Version string
	// Tag is whether the release tags the module at Version, rather than
	// keeping an earlier tag.
	Tag bool
}

// TagName returns the tag of the module at its version.
func (r release) TagName() string {
	if r.Dir == "." {
		return r.Version
	}
	return r.Dir + "/" + r.Version
}

// repo is the repository releases are planned in.
type repo interface {
	// latestTag returns the highest release tag of the module in dir, or ""
	// when it has none.
	latestTag(dir string) (string, error)
	// changedSince reports whether anything in dir, but in the
	// directories of exclude, changed since tag.
	changedSince(tag, dir string, exclude []string) (bool, error)
	// readFile returns the contents of a file of the working tree.
	readFile(name string) ([]byte, error)
	// writeFile replaces the contents of a file of the working tree.
	writeFile(name string, data []byte) error
}

func main() {
	if err := run(os.Args[1:], os.Stdout, gitRepo{root: "."}); err != nil {
		fmt.Fprintln(os.Stderr, "release-modules:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer, r repo) error {
	if len(args) == 0 {
		return errors.New("usage: release-modules plan|apply|tags|modules -version X.Y.Z")
	}
	flags := flag.NewFlagSet("release-modules "+args[0], flag.ContinueOnError)
	version := flags.String("version", "", "the version of the release, such as 2.1.0 or 2.1.0-rc.1, without a v")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	v := "v" + *version
	if *version == "" || !semver.IsValid(v) || semver.Build(v) != "" {
		return fmt.Errorf("-version %q is not a release version such as 2.1.0 or 2.1.0-rc.1", *version)
	}
	cfg, err := loadConfig(r)
	if err != nil {
		return err
	}
	releases, err := plan(r, cfg, v)
	if err != nil {
		return err
	}
	if args[0] == "apply" {
		changed, err := apply(r, cfg, releases)
		if err != nil {
			return err
		}
		for _, f := range changed {
			fmt.Fprintln(out, "updated", f)
		}
		return nil
	}
	line, ok := listings[args[0]]
	if !ok {
		return fmt.Errorf("unknown command %q", args[0])
	}
	for _, rel := range releases {
		if s := line(rel); s != "" {
			fmt.Fprintln(out, s)
		}
	}
	return nil
}

// listings are the commands that print a line for each module, or for
// each module the release tags: nothing for a module whose line is empty.
//
//nolint:gochecknoglobals // immutable table of commands
var listings = map[string]func(release) string{
	"plan": func(rel release) string {
		action := "keeps " + rel.TagName()
		if rel.Tag {
			action = "tags " + rel.TagName()
		}
		return fmt.Sprintf("%-8s %-55s %s", rel.Set, rel.Path, action)
	},
	"tags": func(rel release) string {
		if !rel.Tag {
			return ""
		}
		return rel.TagName()
	},
	"modules": func(rel release) string {
		if !rel.Tag {
			return ""
		}
		return rel.Path + "@" + rel.Version
	},
}

func loadConfig(r repo) (config, error) {
	data, err := r.readFile("versions.yaml")
	if err != nil {
		return config{}, err
	}
	var cfg config
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return config{}, fmt.Errorf("versions.yaml: %w", err)
	}
	return cfg, nil
}

// plan returns what the release of version does with each module of cfg.
func plan(r repo, cfg config, version string) ([]release, error) {
	var dirs []string
	for _, set := range cfg.Sets {
		dirs = append(dirs, set.Modules...)
	}
	if dup := duplicate(dirs); dup != "" {
		return nil, fmt.Errorf("versions.yaml lists the module %s twice", dup)
	}

	var releases []release
	for _, set := range cfg.Sets {
		if len(set.Modules) == 0 {
			return nil, fmt.Errorf("versions.yaml: set %q has no modules", set.Name)
		}
		tag, latest, err := setDecision(r, set, dirs, version)
		if err != nil {
			return nil, err
		}
		for _, dir := range set.Modules {
			modPath, err := modulePath(r, dir)
			if err != nil {
				return nil, err
			}
			v := version
			if !tag {
				v = latest
			}
			releases = append(releases, release{Set: set.Name, Dir: dir, Path: modPath, Version: v, Tag: tag})
		}
	}
	return releases, nil
}

// setDecision returns whether the release of version tags set, and
// otherwise the version of the set's latest tag, which it keeps.
func setDecision(r repo, set moduleSet, allDirs []string, version string) (bool, string, error) {
	if set.Always {
		return true, "", nil
	}
	// The set's version is the highest of its modules' latest tags: they
	// are tagged together, so they share it unless one was added later.
	var latest string
	for _, dir := range set.Modules {
		tag, err := r.latestTag(dir)
		if err != nil {
			return false, "", err
		}
		if tag == "" {
			return true, "", nil // never released
		}
		if v := tagVersion(dir, tag); semver.Compare(v, latest) > 0 {
			latest = v
		}
	}
	if semver.Compare(latest, version) >= 0 {
		return false, "", fmt.Errorf("set %s is at %s already, not below %s", set.Name, latest, version)
	}
	for _, dir := range set.Modules {
		changed, err := r.changedSince(tagName(dir, latest), dir, nestedModules(dir, allDirs))
		if err != nil {
			return false, "", err
		}
		if changed {
			return true, "", nil
		}
	}
	return false, latest, nil
}

// apply sets, in the go.mod of every module of releases and in the pins
// of cfg, each requirement on a module of releases to the version the
// release gives it, and returns the files it changed.
func apply(r repo, cfg config, releases []release) ([]string, error) {
	versions := make(map[string]string, len(releases))
	for _, rel := range releases {
		versions[rel.Path] = rel.Version
	}
	var changed []string
	for _, rel := range releases {
		name := path.Join(rel.Dir, "go.mod")
		updated, err := applyGoMod(r, name, versions)
		if err != nil {
			return nil, err
		}
		if updated {
			changed = append(changed, name)
		}
	}
	for _, name := range cfg.Pins {
		data, err := r.readFile(name)
		if err != nil {
			return nil, err
		}
		out, found := pin(string(data), versions)
		if !found {
			return nil, fmt.Errorf("%s requires no module of this repository; remove it from the pins of versions.yaml", name)
		}
		if out == string(data) {
			continue
		}
		if err := r.writeFile(name, []byte(out)); err != nil {
			return nil, err
		}
		changed = append(changed, name)
	}
	return changed, nil
}

// applyGoMod sets, in the go.mod file name, each requirement on a module of
// versions to its version there, and reports whether that changed it.
func applyGoMod(r repo, name string, versions map[string]string) (bool, error) {
	data, err := r.readFile(name)
	if err != nil {
		return false, err
	}
	f, err := modfile.Parse(name, data, nil)
	if err != nil {
		return false, err
	}
	for _, req := range f.Require {
		v, ok := versions[req.Mod.Path]
		if !ok || req.Mod.Version == v {
			continue
		}
		if err := f.AddRequire(req.Mod.Path, v); err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
	}
	f.Cleanup()
	out, err := f.Format()
	if err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	if string(out) == string(data) {
		return false, nil
	}
	return true, r.writeFile(name, out)
}

// pin sets, in the lines of data that require a module of versions as
// "<module path> <version>", that version, and reports whether any line
// does.
func pin(data string, versions map[string]string) (string, bool) {
	found := false
	lines := strings.SplitAfter(data, "\n")
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "require" {
			fields = fields[1:]
		}
		if len(fields) < 2 || !strings.HasPrefix(fields[1], "v") {
			continue
		}
		v, ok := versions[fields[0]]
		if !ok {
			continue
		}
		found = true
		lines[i] = strings.Replace(line, fields[0]+" "+fields[1], fields[0]+" "+v, 1)
	}
	return strings.Join(lines, ""), found
}

func modulePath(r repo, dir string) (string, error) {
	name := path.Join(dir, "go.mod")
	data, err := r.readFile(name)
	if err != nil {
		return "", err
	}
	p := modfile.ModulePath(data)
	if p == "" {
		return "", fmt.Errorf("%s has no module directive", name)
	}
	return p, nil
}

// nestedModules returns the directories of dirs that are below dir, whose
// files belong to another module.
func nestedModules(dir string, dirs []string) []string {
	var nested []string
	for _, d := range dirs {
		if d != dir && (dir == "." || strings.HasPrefix(d, dir+"/")) {
			nested = append(nested, d)
		}
	}
	return nested
}

// tagName returns the tag of the module in dir at version.
func tagName(dir, version string) string {
	if dir == "." {
		return version
	}
	return dir + "/" + version
}

// tagVersion returns the version of a tag of the module in dir.
func tagVersion(dir, tag string) string {
	if dir == "." {
		return tag
	}
	return strings.TrimPrefix(tag, dir+"/")
}

func duplicate(s []string) string {
	seen := map[string]bool{}
	for _, x := range s {
		if seen[x] {
			return x
		}
		seen[x] = true
	}
	return ""
}

// gitRepo is the git repository at root.
type gitRepo struct{ root string }

func (g gitRepo) git(args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "git", args...) //nolint:gosec // git, with arguments from versions.yaml
	cmd.Dir = g.root
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (g gitRepo) latestTag(dir string) (string, error) {
	prefix := tagName(dir, "v")
	out, err := g.git("tag", "--list", prefix+"*")
	if err != nil {
		return "", err
	}
	var versions []string
	for tag := range strings.FieldsSeq(out) {
		// v2 releases only: v1 tags of the root, and modules whose major is
		// another, are not this line.
		if v := tagVersion(dir, tag); semver.IsValid(v) && semver.Major(v) == "v2" && semver.Build(v) == "" {
			versions = append(versions, v)
		}
	}
	if len(versions) == 0 {
		return "", nil
	}
	semver.Sort(versions)
	return tagName(dir, versions[len(versions)-1]), nil
}

func (g gitRepo) changedSince(tag, dir string, exclude []string) (bool, error) {
	args := make([]string, 0, 6+len(exclude))
	args = append(args, "diff", "--quiet", tag, "HEAD", "--", dir)
	for _, e := range exclude {
		args = append(args, ":(exclude)"+e)
	}
	cmd := exec.CommandContext(context.Background(), "git", args...) //nolint:gosec // git, with arguments from versions.yaml
	cmd.Dir = g.root
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return true, nil
	default:
		return false, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
}

func (g gitRepo) readFile(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(g.root, filepath.FromSlash(name)))
}

func (g gitRepo) writeFile(name string, data []byte) error {
	return os.WriteFile(filepath.Join(g.root, filepath.FromSlash(name)), data, 0o600)
}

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
//	release-modules plan -version X.Y.Z      print what each module is released as
//	release-modules apply -version X.Y.Z     require every module of this repository at that
//	release-modules unreplace -version X.Y.Z drop the replaces of the modules the release tags
//	release-modules tags -version X.Y.Z      print the tags to push, one a line
//	release-modules modules -version X.Y.Z   print module@version for each tag, one a line
//
// The core set is tagged at every release. A companion set is tagged at the
// release's version when one of its modules changed since the set's latest
// tag, and keeps that tag otherwise; a set whose latest tag is the release's
// version was tagged by an earlier run of the same release. apply then sets,
// in the go.mod of every module the release tags, the requirement on each
// module of the repository to the version the plan gives it, so that a
// module fetched at its tag requires modules that exist. A module the
// release keeps is left as its tag has it.
//
// unreplace prepares the commit the release tags: it drops, from each
// module the release tags, the replace directives that point a module of
// this repository at its directory, and adds to its go.sum the checksums
// the go command then needs, computed from the tree that commit holds. go
// install and go run refuse a module at a version whose go.mod has a
// replace, and a build from the tag needs the checksums. The release branch
// gets the replaces back in a commit after the tagged one.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
	"golang.org/x/mod/sumdb/dirhash"
	modzip "golang.org/x/mod/zip"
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
	// directories of exclude, differs in the working tree from tag. The
	// working tree holds the release's own edits, such as the stamped
	// contract version, which the tag must carry too.
	changedSince(tag, dir string, exclude []string) (bool, error)
	// readFile returns the contents of a file of the working tree.
	readFile(name string) ([]byte, error)
	// readFileAt returns the contents of a file at tag.
	readFileAt(tag, name string) ([]byte, error)
	// writeFile replaces the contents of a file of the working tree.
	writeFile(name string, data []byte) error
	// zipSum returns the go.sum hash (h1:...) of the module zip of the
	// module modPath in dir at version, as the go command computes it from
	// tag, or, with tag "", from the tree a commit of the working tree
	// would hold: the index with every tracked file as the working tree
	// has it.
	zipSum(dir, modPath, version, tag string) (string, error)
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
	if edit, ok := edits[args[0]]; ok {
		changed, err := edit(r, cfg, releases)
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

// edits are the commands that change files of the working tree, and
// return the files they changed.
//
//nolint:gochecknoglobals // immutable table of commands
var edits = map[string]func(repo, config, []release) ([]string, error){
	"apply": apply,
	"unreplace": func(r repo, _ config, releases []release) ([]string, error) {
		return unreplace(r, releases)
	},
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
	switch c := semver.Compare(latest, version); {
	case c == 0:
		// An earlier run of this release tagged the set: a re-run plans
		// what the first run did.
		return true, "", nil
	case c > 0:
		return false, "", fmt.Errorf("set %s is at %s already, above %s", set.Name, latest, version)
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

// apply sets, in the go.mod of every module releases tags and in the pins
// of cfg, each requirement on a module of releases to the version the
// release gives it, and returns the files it changed. A module the release
// keeps, and a pin in it, stay as its tag has them: a change would make
// the module differ from the tag it keeps.
func apply(r repo, cfg config, releases []release) ([]string, error) {
	versions := make(map[string]string, len(releases))
	for _, rel := range releases {
		versions[rel.Path] = rel.Version
	}
	var changed []string
	for _, rel := range releases {
		if !rel.Tag {
			continue
		}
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
		if !owner(releases, name).Tag {
			continue
		}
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

// owner returns the release of the module whose directory holds the file
// name: the innermost one.
func owner(releases []release, name string) release {
	var own release
	longest := -1
	for _, rel := range releases {
		n := 0
		if rel.Dir != "." {
			if !strings.HasPrefix(name, rel.Dir+"/") {
				continue
			}
			n = len(rel.Dir)
		}
		if n > longest {
			own, longest = rel, n
		}
	}
	return own
}

// unreplace drops, from the go.mod of each module releases tags, every
// replace directive that points a module of releases at a directory, and
// adds to the module's go.sum the checksums of the modules of releases in
// its module graph, and returns the files it changed. A module's zip holds
// its go.mod and go.sum, so the modules are done in the order of their
// requirements: each one's checksum is computed once its files are final.
func unreplace(r repo, releases []release) ([]string, error) {
	byPath := make(map[string]release, len(releases))
	for _, rel := range releases {
		byPath[rel.Path] = rel
	}
	order, err := requirementOrder(r, releases, byPath)
	if err != nil {
		return nil, err
	}
	sums := map[string]string{}
	var changed []string
	for _, rel := range order {
		name := path.Join(rel.Dir, "go.mod")
		f, updated, err := dropReplaces(r, name, byPath)
		if err != nil {
			return nil, err
		}
		if updated {
			changed = append(changed, name)
		}

		lines, err := graphSums(r, f, byPath, sums)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		sumName := path.Join(rel.Dir, "go.sum")
		updated, err = addSums(r, sumName, lines)
		if err != nil {
			return nil, err
		}
		if updated {
			changed = append(changed, sumName)
		}
	}
	return changed, nil
}

// dropReplaces drops, from the go.mod file name, every replace directive
// that points a module of byPath at a directory, and returns the file and
// whether that changed it.
func dropReplaces(r repo, name string, byPath map[string]release) (*modfile.File, bool, error) {
	data, err := r.readFile(name)
	if err != nil {
		return nil, false, err
	}
	f, err := modfile.Parse(name, data, nil)
	if err != nil {
		return nil, false, err
	}
	var drop []module.Version
	for _, rep := range f.Replace {
		if _, ok := byPath[rep.Old.Path]; ok && rep.New.Version == "" {
			drop = append(drop, rep.Old)
		}
	}
	for _, m := range drop {
		if err := f.DropReplace(m.Path, m.Version); err != nil {
			return nil, false, fmt.Errorf("%s: %w", name, err)
		}
	}
	f.Cleanup()
	out, err := f.Format()
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", name, err)
	}
	if string(out) == string(data) {
		return f, false, nil
	}
	return f, true, r.writeFile(name, out)
}

// requirementOrder returns the modules releases tags, each after the
// modules it requires at the version the release tags them with.
func requirementOrder(r repo, releases []release, byPath map[string]release) ([]release, error) {
	var tagged []release
	requires := map[string][]string{}
	for _, rel := range releases {
		if !rel.Tag {
			continue
		}
		tagged = append(tagged, rel)
		f, err := parseGoMod(r, path.Join(rel.Dir, "go.mod"))
		if err != nil {
			return nil, err
		}
		for _, req := range f.Require {
			if dep, ok := byPath[req.Mod.Path]; ok && dep.Tag && req.Mod.Version == dep.Version {
				requires[rel.Path] = append(requires[rel.Path], dep.Path)
			}
		}
	}
	order := make([]release, 0, len(tagged))
	done := map[string]bool{}
	for len(order) < len(tagged) {
		progress := false
		for _, rel := range tagged {
			if done[rel.Path] || slices.ContainsFunc(requires[rel.Path], func(dep string) bool { return !done[dep] }) {
				continue
			}
			order = append(order, rel)
			done[rel.Path] = true
			progress = true
		}
		if !progress {
			return nil, errors.New("the modules the release tags require each other in a cycle")
		}
	}
	return order, nil
}

// graphSums returns the go.sum lines of the modules of byPath in the module
// graph of f: the go.mod checksum of every version it reaches, and the zip
// checksum of the highest version of each, the one the go command selects.
// sums caches zip checksums by module@version.
func graphSums(r repo, f *modfile.File, byPath map[string]release, sums map[string]string) ([]string, error) {
	var queue []module.Version
	for _, req := range f.Require {
		if _, ok := byPath[req.Mod.Path]; ok {
			queue = append(queue, req.Mod)
		}
	}
	seen := map[module.Version]bool{}
	selected := map[string]string{}
	var lines []string
	for len(queue) > 0 {
		m := queue[0]
		queue = queue[1:]
		if seen[m] {
			continue
		}
		seen[m] = true
		name, data, err := goModAt(r, byPath[m.Path], m.Version)
		if err != nil {
			return nil, err
		}
		h, err := goModSum(data)
		if err != nil {
			return nil, err
		}
		lines = append(lines, m.Path+" "+m.Version+"/go.mod "+h)
		if semver.Compare(m.Version, selected[m.Path]) > 0 {
			selected[m.Path] = m.Version
		}
		dep, err := modfile.ParseLax(name, data, nil)
		if err != nil {
			return nil, err
		}
		for _, req := range dep.Require {
			if _, ok := byPath[req.Mod.Path]; ok {
				queue = append(queue, req.Mod)
			}
		}
	}
	for p, v := range selected {
		key := p + "@" + v
		if _, ok := sums[key]; !ok {
			rel := byPath[p]
			h, err := r.zipSum(rel.Dir, p, v, sourceTag(rel, v))
			if err != nil {
				return nil, err
			}
			sums[key] = h
		}
		lines = append(lines, p+" "+v+" "+sums[key])
	}
	return lines, nil
}

// goModAt returns the name and the contents of the go.mod of the module of
// rel at version.
func goModAt(r repo, rel release, version string) (string, []byte, error) {
	name := path.Join(rel.Dir, "go.mod")
	if tag := sourceTag(rel, version); tag != "" {
		data, err := r.readFileAt(tag, name)
		return name, data, err
	}
	data, err := r.readFile(name)
	return name, data, err
}

// sourceTag returns the tag a module of rel is read from at version, or ""
// for the version the release tags it with, which the working tree holds.
func sourceTag(rel release, version string) string {
	if rel.Tag && version == rel.Version {
		return ""
	}
	return tagName(rel.Dir, version)
}

// goModSum returns the go.sum hash of a go.mod file, as the go command
// computes it.
func goModSum(data []byte) (string, error) {
	return dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	})
}

// addSums sets, in the go.sum file name, the hash of each of lines, which
// replaces any other hash of the same module version there, and reports
// whether that changed it. The lines are sorted as the go command sorts
// them.
func addSums(r repo, name string, lines []string) (bool, error) {
	data, err := r.readFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	hashes := map[module.Version][]string{}
	parse := func(line string) (module.Version, string, error) {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return module.Version{}, "", fmt.Errorf("%s: malformed line %q", name, line)
		}
		return module.Version{Path: fields[0], Version: fields[1]}, fields[2], nil
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		m, h, err := parse(line)
		if err != nil {
			return false, err
		}
		hashes[m] = append(hashes[m], h)
	}
	for _, line := range lines {
		m, h, err := parse(line)
		if err != nil {
			return false, err
		}
		hashes[m] = []string{h}
	}
	mods := make([]module.Version, 0, len(hashes))
	for m := range hashes {
		mods = append(mods, m)
	}
	module.Sort(mods)
	var out strings.Builder
	for _, m := range mods {
		list := hashes[m]
		slices.Sort(list)
		for _, h := range slices.Compact(list) {
			fmt.Fprintf(&out, "%s %s %s\n", m.Path, m.Version, h)
		}
	}
	if out.String() == string(data) {
		return false, nil
	}
	return true, r.writeFile(name, []byte(out.String()))
}

func parseGoMod(r repo, name string) (*modfile.File, error) {
	data, err := r.readFile(name)
	if err != nil {
		return nil, err
	}
	return modfile.Parse(name, data, nil)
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
	args := make([]string, 0, 5+len(exclude))
	args = append(args, "diff", "--quiet", tag, "--", dir)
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

func (g gitRepo) readFileAt(tag, name string) ([]byte, error) {
	out, err := g.git("cat-file", "blob", tag+":"+name)
	return []byte(out), err
}

// workingTree returns the tree a commit of the working tree would hold: the
// index, with every tracked file as the working tree has it. It writes it
// from a copy of the index, which stays as it is.
func (g gitRepo) workingTree() (string, error) {
	indexPath, err := g.git("rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	index, err := os.ReadFile(strings.TrimSpace(indexPath))
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "release-modules-index-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(index); err != nil {
		return "", errors.Join(err, tmp.Close())
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	withIndex := func(args ...string) (string, error) {
		cmd := exec.CommandContext(context.Background(), "git", args...) //nolint:gosec // git, with arguments of this file
		cmd.Dir = g.root
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+tmp.Name())
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}
		return strings.TrimSpace(string(out)), nil
	}
	if _, err := withIndex("add", "--update"); err != nil {
		return "", err
	}
	return withIndex("write-tree")
}

func (g gitRepo) zipSum(dir, modPath, version, tag string) (string, error) {
	rev := tag
	if rev == "" {
		tree, err := g.workingTree()
		if err != nil {
			return "", err
		}
		rev = tree
	}
	files, err := g.moduleFiles(rev, dir)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "release-modules-*.zip")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	err = modzip.Create(tmp, module.Version{Path: modPath, Version: version}, files)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", fmt.Errorf("%s@%s: %w", modPath, version, err)
	}
	return dirhash.HashZip(tmp.Name(), dirhash.Hash1)
}

// moduleFiles returns the files of the module in dir at rev, a commit or a
// tree, as the go command lists them when it fetches the module from git:
// git archive's, with the LICENSE of the repository's root when dir has
// none. modzip.Create then leaves out what belongs to no module zip, such
// as the files of nested modules. It does what modzip.CreateFromVCS does,
// which refuses a git worktree.
func (g gitRepo) moduleFiles(rev, dir string) ([]modzip.File, error) {
	subdir := ""
	if dir != "." {
		subdir = dir
	}
	args := []string{"-c", "core.autocrlf=input", "-c", "core.eol=lf", "archive", "--format=zip", rev}
	if subdir != "" {
		args = append(args, subdir)
	}
	out, err := g.git(args...)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(strings.NewReader(out), int64(len(out)))
	if err != nil {
		return nil, err
	}
	var files []modzip.File
	haveLicense := false
	for _, zf := range zr.File {
		name := zf.Name
		if subdir != "" {
			var ok bool
			if name, ok = strings.CutPrefix(name, subdir+"/"); !ok {
				continue
			}
		}
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		files = append(files, zipEntry{name: name, f: zf})
		haveLicense = haveLicense || name == "LICENSE"
	}
	if !haveLicense && subdir != "" {
		if license, err := g.readFileAt(rev, "LICENSE"); err == nil {
			files = append(files, dataFile{name: "LICENSE", data: license})
		}
	}
	return files, nil
}

// zipEntry is a file of a git archive, for modzip.Create.
type zipEntry struct {
	name string
	f    *zip.File
}

func (e zipEntry) Path() string                 { return e.name }
func (e zipEntry) Lstat() (os.FileInfo, error)  { return e.f.FileInfo(), nil }
func (e zipEntry) Open() (io.ReadCloser, error) { return e.f.Open() }

// dataFile is a file held in memory, for modzip.Create.
type dataFile struct {
	name string
	data []byte
}

func (d dataFile) Path() string                 { return d.name }
func (d dataFile) Lstat() (os.FileInfo, error)  { return dataFileInfo(d), nil }
func (d dataFile) Open() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(d.data)), nil }

type dataFileInfo dataFile

func (d dataFileInfo) Name() string       { return path.Base(d.name) }
func (d dataFileInfo) Size() int64        { return int64(len(d.data)) }
func (d dataFileInfo) Mode() os.FileMode  { return 0o644 }
func (d dataFileInfo) ModTime() time.Time { return time.Time{} }
func (d dataFileInfo) IsDir() bool        { return false }
func (d dataFileInfo) Sys() any           { return nil }

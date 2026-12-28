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

// Package migrate moves a provider or an integration built against
// OpenEverest up to v2.0.0-alpha.2, which required the single module
// github.com/openeverest/openeverest/v2 and provider-sdk v0, onto the modules
// OpenEverest split its repository into: api/v2, provider-runtime/v2,
// backupstorageclasses/v2, client/v2 and provider-sdk/v2.
//
// It rewrites the module in place and is idempotent: a second run changes
// nothing. What it cannot migrate it reports as a Problem, with the error the
// build gives and what to do about it.
package migrate

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// ModulesMigration is the name of the migration onto the OpenEverest modules,
// as .provider-sdk.yaml records it.
const ModulesMigration = "openeverest-modules"

// Options configure a migration.
type Options struct {
	// Dir is the root directory of the module to migrate.
	Dir string
	// Version is the version of the new modules to require.
	Version string
	// Tidy runs go mod tidy after the migration, unless something is left
	// to fix by hand.
	Tidy bool
	// CheckDependencies runs go mod graph to find the dependencies that
	// still require the old modules.
	CheckDependencies bool
}

// Problem is something the migration could not do, which the user must.
type Problem struct {
	// Pos is the file, and line, it is about.
	Pos     string
	Message string
}

func (p Problem) String() string {
	return p.Pos + ": " + p.Message
}

// Change is a file the migration wrote.
type Change struct {
	// Path is the path of the file, relative to the module root.
	Path string
	// Created is true for a file the migration added.
	Created bool
	// Notes say what changed.
	Notes []string
}

// Result is the outcome of a migration.
type Result struct {
	// Version is the version of the new modules required.
	Version string
	Changes []Change
	// Problems are left for the user to fix before the module builds.
	Problems []Problem
	// Blockers are dependencies that still require an old module, with
	// what that breaks.
	Blockers []string
	// References are string literals of Go sources, and lines of other
	// files, that name an old module, to review by hand.
	References []Problem
	// Warnings are steps that could not run, such as go mod graph.
	Warnings []string
	// Tidied is true when go mod tidy ran.
	Tidied bool
}

// NothingToDo reports whether the module was already migrated.
func (r *Result) NothingToDo() bool {
	return len(r.Changes) == 0
}

// Run migrates the module in opts.Dir.
func Run(opts Options) (*Result, error) {
	if !semver.IsValid(opts.Version) {
		return nil, fmt.Errorf("version %q is not a module version, such as v2.0.0", opts.Version)
	}
	goModPath := filepath.Join(opts.Dir, "go.mod")
	goModData, err := os.ReadFile(goModPath)
	if err != nil {
		return nil, fmt.Errorf("reading go.mod: %w; run provider-sdk migrate from the root of the module", err)
	}
	modulePath := modfile.ModulePath(goModData)
	if modulePath == "" {
		return nil, errors.New("go.mod declares no module path")
	}
	cfg, err := readConfig(opts.Dir)
	if err != nil {
		return nil, err
	}

	res := &Result{Version: opts.Version}
	if opts.CheckDependencies {
		res.checkDependencies(opts.Dir, modulePath)
	}

	files := map[string][]byte{}
	need := map[string]bool{}
	var callsStorage, callsClient bool
	goFiles, nested, err := listGoFiles(opts.Dir)
	if err != nil {
		return nil, err
	}
	for _, dir := range nested {
		data, err := os.ReadFile(filepath.Join(opts.Dir, dir, "go.mod"))
		if err == nil && !bytes.Contains(data, []byte(OldCoreModule)) && !bytes.Contains(data, []byte(OldSDKModule)) {
			continue
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s holds a module of its own, which was not migrated: run provider-sdk migrate there too", dir))
	}
	for _, rel := range goFiles {
		src, err := os.ReadFile(filepath.Join(opts.Dir, rel))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		gf := migrateGoFile(rel, src, modulePath, opts.Version)
		res.Problems = append(res.Problems, gf.problems...)
		res.References = append(res.References, gf.references...)
		for mod := range gf.modules {
			need[mod] = true
		}
		callsStorage = callsStorage || gf.callsBackupStorageS3 || gf.callsNewS3Client
		callsClient = callsClient || gf.callsNewS3Client
		if gf.changed {
			files[rel] = gf.out
			res.Changes = append(res.Changes, Change{Path: rel, Notes: gf.notes})
		}
	}

	if callsStorage {
		need[APIModule], need[RuntimeModule], need[StorageClassesModule] = true, true, true
		res.addFile(opts.Dir, files, path.Join(compatDir, compatStorageFile), compatStorage,
			"BackupStorageS3, which Context.BackupStorageS3 was")
	}
	if callsClient {
		res.addFile(opts.Dir, files, path.Join(compatDir, compatS3ClientFile), compatS3Client,
			"NewS3Client, which controller.NewS3Client was")
	}

	gm, err := migrateGoMod(goModData, need, opts.Version)
	if err != nil {
		return nil, err
	}
	res.Problems = append(res.Problems, gm.problems...)
	if gm.changed {
		files["go.mod"] = gm.out
		res.Changes = append(res.Changes, Change{Path: "go.mod", Notes: gm.notes})
	}

	if out, changed := cfg.record(opts.Version, ModulesMigration); changed {
		files[ConfigFile] = out
		res.Changes = append(res.Changes, Change{
			Path:    ConfigFile,
			Created: cfg.missing,
			Notes:   []string{fmt.Sprintf("records the migration %s to %s", ModulesMigration, opts.Version)},
		})
	}

	for rel, data := range files {
		dest := filepath.Join(opts.Dir, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return nil, fmt.Errorf("creating the directory of %s: %w", rel, err)
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return nil, fmt.Errorf("writing %s: %w", rel, err)
		}
	}
	sort.Slice(res.Changes, func(i, j int) bool { return res.Changes[i].Path < res.Changes[j].Path })

	refs, err := findReferences(opts.Dir)
	if err != nil {
		return nil, err
	}
	res.References = append(res.References, refs...)
	sort.SliceStable(res.References, func(i, j int) bool { return res.References[i].Pos < res.References[j].Pos })

	if opts.Tidy && len(res.Problems) == 0 {
		if err := goCommand(opts.Dir, "mod", "tidy"); err != nil {
			return res, err
		}
		res.Tidied = true
		if opts.CheckDependencies {
			res.Blockers = nil
			res.checkDependencies(opts.Dir, modulePath)
		}
	}
	return res, nil
}

// addFile adds the file rel with content to files, unless it already exists:
// once written, the file is the provider's.
func (r *Result) addFile(dir string, files map[string][]byte, rel, content, what string) {
	existing, err := os.ReadFile(filepath.Join(dir, rel))
	switch {
	case err == nil && string(existing) == content:
	case err == nil:
		r.Warnings = append(r.Warnings, fmt.Sprintf("%s exists and differs from what provider-sdk migrate writes; it was left as it is", rel))
	default:
		files[rel] = []byte(content)
		r.Changes = append(r.Changes, Change{Path: rel, Created: true, Notes: []string{"implements " + what + ", on top of the APIs that replace it"}})
	}
}

// listGoFiles returns the Go files of the module in dir, relative to it, and
// the directories below it that hold modules of their own. It skips what the
// go command ignores: vendor, testdata, and directories whose name starts
// with _ or a dot.
func listGoFiles(dir string) (files, nested []string, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			name := d.Name()
			if name == "vendor" || name == "testdata" || strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				nested = append(nested, rel)
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, ".go") && d.Type().IsRegular() {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("listing the Go files of %s: %w", dir, err)
	}
	return files, nested, nil
}

// referenceExtensions are the files other than Go sources searched for names
// of the old modules: build files, scripts and CI workflows.
var referenceExtensions = []string{"", ".mk", ".sh", ".bash", ".yaml", ".yml", ".json", ".toml", ".tpl", ".txt"}

// findReferences returns the lines of files other than Go sources, go.mod and
// go.sum that name an old module, such as a Makefile reading the CRDs from
// core's module directory.
func findReferences(dir string) ([]Problem, error) {
	var refs []Problem
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != dir && (name == "vendor" || name == "bin" || name == ".git" || name == "node_modules" ||
				(strings.HasPrefix(name, ".") && name != ".github")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || name == "go.mod" || name == "go.sum" || name == ConfigFile ||
			!slices.Contains(referenceExtensions, filepath.Ext(name)) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1<<20 {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if msg := reference(line); msg != "" {
				refs = append(refs, Problem{Pos: fmt.Sprintf("%s:%d", filepath.ToSlash(rel), i+1), Message: msg})
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("searching %s for the old modules: %w", dir, err)
	}
	return refs, nil
}

// reference returns what to do about a line that names an old module, or ""
// when it names none.
func reference(line string) string {
	switch {
	case strings.Contains(line, oldCRDsPackage[len(OldCoreModule)+1:]) && strings.Contains(line, OldCoreModule):
		return fmt.Sprintf("reads the CRDs from %s; they are in the directory crds of %s", OldCoreModule, APIModule)
	case strings.Contains(line, OldCoreModule):
		return fmt.Sprintf("names %s; the API types and the contract are in %s, which is released with every core at the same version", OldCoreModule, APIModule)
	case rewriteCommands(line, "") != line:
		return fmt.Sprintf("runs an old command; it is %s or %s now", tools[OldSDKModule], tools[OldCoreModule+"/pkg/classgen/cmd/classgen"])
	}
	return ""
}

// checkDependencies records the dependencies of the module in dir, other than
// the old modules themselves, that require an old module.
func (r *Result) checkDependencies(dir, modulePath string) {
	out, err := goOutput(dir, "mod", "graph")
	if err != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("cannot list the module graph, so no dependency was checked for the old modules: %v. "+
			"After go mod tidy, `go mod graph | grep -E ' %s@| %s@'` lists them", err, OldCoreModule, OldSDKModule))
		return
	}
	for _, d := range oldRequirers(out, modulePath) {
		if !slices.Contains(r.Blockers, d) {
			r.Blockers = append(r.Blockers, d)
		}
	}
}

// oldRequirers returns the modules of the module graph graph, as go mod graph
// prints it, that require an old module, other than the main module and the
// old modules themselves.
func oldRequirers(graph []byte, mainModule string) []string {
	var res []string
	for _, line := range strings.Split(string(graph), "\n") {
		from, to, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || from == mainModule {
			continue
		}
		fromPath, _, _ := strings.Cut(from, "@")
		toPath, _, _ := strings.Cut(to, "@")
		if (toPath == OldCoreModule || toPath == OldSDKModule) && fromPath != OldCoreModule && fromPath != OldSDKModule {
			res = append(res, from+" requires "+to)
		}
	}
	return res
}

func goCommand(dir string, args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = os.Stderr, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func goOutput(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

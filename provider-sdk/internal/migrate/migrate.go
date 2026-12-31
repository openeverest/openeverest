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
// backupstorageclasses/v2, client/v2 and provider-sdk/v2. It also moves it
// onto the v1 versions of the API groups, which replaced v1alpha1 in place,
// and the fields the API review renamed.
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
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/openeverest/openeverest/api/v2/contract"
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
	// ModuleVersions are the versions to require some of the new modules
	// at instead, by module path: a release of OpenEverest tags provider-sdk
	// with provider-runtime, and backupstorageclasses, at its version only
	// when they changed, and otherwise keeps their previous tag.
	ModuleVersions map[string]string
	// Tidy runs go mod tidy after the migration, unless something is left
	// to fix by hand.
	Tidy bool
	// CheckDependencies runs go mod graph to find the dependencies that
	// still require the old modules.
	CheckDependencies bool
	// TypeCheck loads the packages of the module, after go mod tidy when
	// Tidy is set, to migrate the fields the v1 API renamed, which needs
	// their types.
	TypeCheck bool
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
	// APIChanges are uses of the API that v1 changed and the migration
	// could not rewrite, which the build fails on until they are fixed.
	APIChanges []Problem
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

// versionOf returns the version to require the new module mod at.
func (o Options) versionOf(mod string) string {
	if v, ok := o.ModuleVersions[mod]; ok {
		return v
	}
	return o.Version
}

// Run migrates the module in opts.Dir.
func Run(opts Options) (*Result, error) {
	if !semver.IsValid(opts.Version) {
		return nil, fmt.Errorf("version %q is not a module version, such as v2.0.0", opts.Version)
	}
	for mod, v := range opts.ModuleVersions {
		if !isNewModule(mod) {
			return nil, fmt.Errorf("%s is not a module of OpenEverest that migrate requires", mod)
		}
		if !semver.IsValid(v) {
			return nil, fmt.Errorf("version %q of %s is not a module version, such as v2.0.0", v, mod)
		}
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
		old := err != nil || bytes.Contains(data, []byte(OldCoreModule)) || bytes.Contains(data, []byte(OldSDKModule))
		// A module that requires none of the old modules can still run an
		// old command, with go run in a //go:generate directive.
		refs, err := goReferences(opts.Dir, dir)
		if err != nil {
			return nil, err
		}
		res.References = append(res.References, refs...)
		if old || len(refs) > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s holds a module of its own, which was not migrated: run provider-sdk migrate there too", dir))
		}
	}
	for _, rel := range goFiles {
		src, err := os.ReadFile(filepath.Join(opts.Dir, rel))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		gf := migrateGoFile(rel, src, modulePath, opts.versionOf(SDKModule))
		res.Problems = append(res.Problems, gf.problems...)
		res.APIChanges = append(res.APIChanges, gf.apiChanges...)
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

	gm, err := migrateGoMod(goModData, need, opts.versionOf)
	if err != nil {
		return nil, err
	}
	res.Problems = append(res.Problems, gm.problems...)
	if gm.changed {
		files["go.mod"] = gm.out
		res.Changes = append(res.Changes, Change{Path: "go.mod", Notes: gm.notes})
	}

	textFiles, err := listTextFiles(opts.Dir)
	if err != nil {
		return nil, err
	}
	for _, rel := range textFiles {
		data, err := os.ReadFile(filepath.Join(opts.Dir, rel))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		tf := migrateTextFile(rel, data)
		res.References = append(res.References, tf.references...)
		res.APIChanges = append(res.APIChanges, tf.apiChanges...)
		if tf.changed {
			files[rel] = tf.out
			res.Changes = append(res.Changes, Change{Path: rel, Notes: tf.notes})
		}
	}

	if out, changed := cfg.record(opts.Version, ModulesMigration, APIVersionsMigration); changed {
		files[ConfigFile] = out
		res.Changes = append(res.Changes, Change{
			Path:    ConfigFile,
			Created: cfg.missing,
			Notes:   []string{fmt.Sprintf("records the migrations %s and %s to %s", ModulesMigration, APIVersionsMigration, opts.Version)},
		})
	}

	if err := writeFiles(opts.Dir, files); err != nil {
		return nil, err
	}

	refs, err := findReferences(opts.Dir)
	if err != nil {
		return nil, err
	}
	res.References = append(res.References, refs...)
	sort.SliceStable(res.References, func(i, j int) bool { return posLess(res.References[i].Pos, res.References[j].Pos) })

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
	if opts.TypeCheck {
		if err := res.migrateFields(opts.Dir, modulePath); err != nil {
			return res, err
		}
	}
	sort.Slice(res.Changes, func(i, j int) bool { return res.Changes[i].Path < res.Changes[j].Path })
	sort.SliceStable(res.APIChanges, func(i, j int) bool { return posLess(res.APIChanges[i].Pos, res.APIChanges[j].Pos) })
	return res, nil
}

// migrateFields migrates the fields the v1 API renamed, with the types of
// the module in dir, and records what it changed.
func (r *Result) migrateFields(dir, modulePath string) error {
	tr := migrateFields(dir, modulePath)
	r.Warnings = append(r.Warnings, tr.warnings...)
	r.APIChanges = append(r.APIChanges, tr.apiChanges...)
	for rel := range tr.files {
		r.change(rel, tr.notes[rel])
	}
	if tr.compatTLS {
		r.addFile(dir, tr.files, path.Join(compatDir, compatTLSFile), compatTLS,
			"ConnectionTLSMode, which sets ConnectionTLS.Mode from what was ConnectionTLS.Required")
	}
	if err := writeFiles(dir, tr.files); err != nil {
		return err
	}
	if len(tr.warnings) == 0 {
		r.APIChanges = append(r.APIChanges, buildErrors(dir, append(r.APIChanges, r.Problems...))...)
	}
	return nil
}

// posLess orders positions, file:line, by file and then by line.
func posLess(a, b string) bool {
	fa, la := splitPos(a)
	fb, lb := splitPos(b)
	if fa != fb {
		return fa < fb
	}
	return la < lb
}

func splitPos(p string) (string, int) {
	file, line, ok := strings.CutLast(p, ":")
	if !ok {
		return p, 0
	}
	n, err := strconv.Atoi(line)
	if err != nil {
		return p, 0
	}
	return file, n
}

// change records notes for the file rel, adding to a change of it already
// recorded.
func (r *Result) change(rel string, notes []string) {
	for i := range r.Changes {
		if r.Changes[i].Path == rel {
			for _, n := range notes {
				if !slices.Contains(r.Changes[i].Notes, n) {
					r.Changes[i].Notes = append(r.Changes[i].Notes, n)
				}
			}
			return
		}
	}
	r.Changes = append(r.Changes, Change{Path: rel, Notes: notes})
}

// writeFiles writes files, by path relative to dir.
func writeFiles(dir string, files map[string][]byte) error {
	for rel, data := range files {
		dest := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return fmt.Errorf("creating the directory of %s: %w", rel, err)
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", rel, err)
		}
	}
	return nil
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

// reference returns what to do about a line that names an old module, an
// old command or a legacy name, or "" when it names none.
func reference(line string) string {
	switch {
	case rewriteCommands(line, "") != line:
		return fmt.Sprintf("runs an old command; it is %s or %s now", tools[OldSDKModule], tools[OldCoreModule+"/pkg/classgen/cmd/classgen"])
	case strings.Contains(line, oldCRDsPackage[len(OldCoreModule)+1:]) && strings.Contains(line, OldCoreModule):
		return fmt.Sprintf("reads the CRDs from %s; they are in the directory crds of %s, and a Go program reads them from crds.CRDs of %s", OldCoreModule, APIModule, newCRDsPackage)
	case strings.Contains(line, OldCoreModule):
		return fmt.Sprintf("names %s; the API types, the contract and the CRDs are in %s, which is released with every core at the same version. "+
			"A test that runs go list -m on it to read the CRDs reads crds.CRDs of %s instead", OldCoreModule, APIModule, newCRDsPackage)
	}
	for _, l := range legacyNames {
		if strings.Contains(line, l.value) {
			return fmt.Sprintf("names %s (contract.%s), which OpenEverest 2 no longer sets: %s. Keep it only to recognise what an older release left behind", l.value, l.name, l.now)
		}
	}
	return ""
}

// legacyNames are the names releases before OpenEverest 2 set, which
// api/v2/contract publishes so that readers recognise them, with what
// replaced each.
var legacyNames = []struct{ value, name, now string }{
	{contract.LegacyProviderFinalizer, "LegacyProviderFinalizer", "the provider runtime sets contract.ProviderFinalizer, " + contract.ProviderFinalizer},
	{contract.LegacyBackupFinalizer, "LegacyBackupFinalizer", "the provider runtime sets backup.openeverest.io/backup-cleanup on Backups"},
	{contract.LegacyRestoreFinalizer, "LegacyRestoreFinalizer", "the provider runtime sets backup.openeverest.io/restore-cleanup on Restores"},
	{contract.LegacyBackupStorageFinalizer, "LegacyBackupStorageFinalizer", "core refuses to delete a BackupStorage in use with an admission policy"},
	{contract.LegacyMonitoringDestinationFinalizer, "LegacyMonitoringDestinationFinalizer", "core refuses to delete a MonitoringDestination in use with an admission policy"},
	{contract.LegacyCRDLabel, "LegacyCRDLabel", "core labels its CRDs contract.CoreCRDLabel, " + contract.CoreCRDLabel},
	{contract.LegacyVersionLabel, "LegacyVersionLabel", "core sets contract.CoreVersionKey, " + contract.CoreVersionKey},
}

// goReferences returns the lines of the Go files of the module in the
// directory sub of dir that run an old command, such as a //go:generate
// directive that runs classgen with go run.
func goReferences(dir, sub string) ([]Problem, error) {
	var refs []Problem
	err := filepath.WalkDir(filepath.Join(dir, sub), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == "vendor" || name == "testdata" || strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if rewriteCommands(line, "") != line {
				refs = append(refs, Problem{Pos: fmt.Sprintf("%s:%d", filepath.ToSlash(rel), i+1), Message: reference(line)})
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("searching %s for the old commands: %w", sub, err)
	}
	return refs, nil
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

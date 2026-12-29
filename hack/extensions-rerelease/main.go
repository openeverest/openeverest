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

// Command extensions-rerelease re-pins every extension repository of the
// organisation to a core release and releases it again, for the "Re-release
// extensions" workflow (openeverest#4230).
//
// A final core release accepts only extensions built against it, so on the
// day of 2.0.0 every provider, monitoring integration and plugin releases
// again with the code its release candidates tested. For each repository
// of repos.yaml, in parallel but for the order its after lists give, it:
//
//  1. clones it, and skips it if its latest release was made by a run for
//     the same core tag;
//  2. runs provider-sdk migrate in every Go module that requires core, and
//     requires each core module at the version the core tag gives it, and
//     the modules of the repositories it depends on (monitoring-pmm's api)
//     at the version they were just released as; a plugin gets the npm
//     packages core carries at the tag;
//  3. runs make generate, make bump VERSION= for a provider, adds the
//     README compatibility row its release workflow checks for, builds,
//     tests, and runs provider-sdk verify --release;
//  4. commits, signed off, with the trailer OpenEverest-Release: <tag>;
//  5. unless -dry-run: pushes to the default branch (or opens a pull
//     request when the branch refuses the push), tags vX.Y.Z and the
//     modules it exports, which starts the repository's own release
//     workflows, and waits for the release to be published.
//
// It then moves the hub formulas to the releases, in one draft pull request
// to merge once every release is out, and writes report.json and a Markdown
// summary of what was released and what failed, with the log of each
// failure. Running it again resumes: what is released already is skipped.
//
//	go run ./hack/extensions-rerelease -core-tag v2.0.0 -core-dir <checkout of v2.0.0> [-dry-run=false]
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

//go:embed repos.yaml
var defaultConfig []byte

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, ghForge{owner: "openeverest"})
	stop()
	os.Exit(code)
}

// flags are the command line of a run.
type flags struct {
	opts                options
	repos, versions     string
	configPath, summary string
}

func parseFlags(args []string, stderr io.Writer) (*flags, error) {
	f := &flags{}
	fs := flag.NewFlagSet("extensions-rerelease", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.opts.coreTag, "core-tag", "", "the core release to re-pin to, such as v2.0.0")
	fs.StringVar(&f.opts.coreDir, "core-dir", "", "a checkout of core at -core-tag")
	fs.BoolVar(&f.opts.localCore, "local-core", false, "replace the core modules by the directories of -core-dir instead of requiring their tags, to rehearse before the tag exists; implies -dry-run")
	fs.BoolVar(&f.opts.dryRun, "dry-run", true, "do everything but push, tag, release and open pull requests")
	fs.StringVar(&f.repos, "repos", "", "the repositories to run, comma-separated (default: every one of repos.yaml)")
	fs.StringVar(&f.versions, "versions", "", "versions to release repositories as, in place of the computed ones: name=X.Y.Z, comma-separated")
	fs.StringVar(&f.opts.workDir, "work-dir", "extensions-rerelease", "where to clone, and to write the logs, the diffs and the report")
	fs.IntVar(&f.opts.jobs, "jobs", 4, "how many repositories to build at once")
	fs.StringVar(&f.opts.gitBase, "git-base", "https://github.com/openeverest", "where the repositories are cloned from")
	fs.StringVar(&f.opts.hubRepo, "hub", "hub", `the repository of the extension catalog, or "" to leave it`)
	fs.DurationVar(&f.opts.releaseTimeout, "release-timeout", 90*time.Minute, "how long to wait for a release after its tag is pushed")
	fs.DurationVar(&f.opts.pollInterval, "poll-interval", 30*time.Second, "how often to look for a release")
	fs.StringVar(&f.opts.gitName, "git-name", "", "the name commits are made and signed off with (default: git's)")
	fs.StringVar(&f.opts.gitEmail, "git-email", "", "the email commits are made and signed off with (default: git's)")
	fs.StringVar(&f.configPath, "config", "", "repos.yaml to use in place of the one built in")
	fs.StringVar(&f.summary, "summary", "", "a file to append the Markdown summary to, such as $GITHUB_STEP_SUMMARY")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	o := &f.opts
	if !semver.IsValid(o.coreTag) || semver.Build(o.coreTag) != "" || semver.Major(o.coreTag) != "v2" || o.coreTag != semver.Canonical(o.coreTag) && semver.Prerelease(o.coreTag) == "" {
		return nil, fmt.Errorf("-core-tag %q is not a core release tag such as v2.0.0 or v2.0.0-rc.1", o.coreTag)
	}
	if o.coreDir == "" {
		return nil, errors.New("-core-dir is required: a checkout of core at -core-tag")
	}
	if o.localCore {
		o.dryRun = true
	}
	o.versions = map[string]string{}
	for kv := range strings.SplitSeq(f.versions, ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		name, v, ok := strings.Cut(kv, "=")
		if !ok || !semver.IsValid("v"+strings.TrimPrefix(v, "v")) {
			return nil, fmt.Errorf("-versions: %q is not name=X.Y.Z", kv)
		}
		o.versions[strings.TrimSpace(name)] = strings.TrimPrefix(strings.TrimSpace(v), "v")
	}
	return f, nil
}

// run runs the command line args, and returns the exit code.
func run(ctx context.Context, args []string, stdout io.Writer, fg forge) int {
	f, err := parseFlags(args, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "extensions-rerelease:", err)
		return 2
	}
	rep, err := execute(ctx, f, fg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "extensions-rerelease:", err)
		return 1
	}
	rep.markdown(stdout)
	if f.summary != "" {
		if s, err := os.OpenFile(f.summary, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			rep.markdown(s)
			_ = s.Close()
		}
	}
	if rep.failed() {
		return 1
	}
	return 0
}

// execute runs the pipeline of the selected repositories and the hub, and
// writes report.json.
func execute(ctx context.Context, f *flags, fg forge) (*report, error) {
	data := defaultConfig
	if f.configPath != "" {
		var err error
		if data, err = os.ReadFile(f.configPath); err != nil { //nolint:gosec // the file named on the command line
			return nil, err
		}
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return nil, err
	}
	var names []string
	for n := range strings.SplitSeq(f.repos, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	repos, err := cfg.selectRepos(names)
	if err != nil {
		return nil, err
	}
	o := f.opts
	if o.workDir, err = filepath.Abs(o.workDir); err != nil {
		return nil, err
	}
	if o.coreDir, err = filepath.Abs(o.coreDir); err != nil {
		return nil, err
	}
	for _, d := range []string{"logs", "diffs", "repos", "deps", "bin"} {
		if err := os.MkdirAll(filepath.Join(o.workDir, d), 0o750); err != nil {
			return nil, err
		}
	}
	x := &runner{opts: o, cfg: cfg, forge: fg, npmChecked: map[string]error{}}
	if err := x.prepare(ctx); err != nil {
		return nil, err
	}
	results := x.runAll(ctx, repos)
	rep := &report{CoreTag: o.coreTag, DryRun: o.dryRun, Modules: x.modules, Packages: x.npm, Repos: results}
	rep.Hub = x.hub(ctx, results, repos)
	out, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(o.workDir, "report.json"), append(out, '\n'), 0o600); err != nil {
		return nil, err
	}
	return rep, nil
}

// prepare resolves the versions of the core release and builds the
// provider-sdk that migrates.
func (x *runner) prepare(ctx context.Context) error {
	sh := &shell{log: os.Stderr, env: []string{goWorkOff}}
	var err error
	if x.npm, err = pluginPackages(x.opts.coreDir); err != nil {
		return err
	}
	if x.modules, err = x.resolveModules(ctx, sh); err != nil {
		return err
	}
	// provider-sdk is built from the checkout of the tag. When its set kept
	// an earlier tag, nothing in it changed since that tag, so this is the
	// provider-sdk of that tag.
	x.sdkBin = filepath.Join(x.opts.workDir, "bin", "provider-sdk")
	_, err = sh.run(ctx, filepath.Join(x.opts.coreDir, "provider-sdk"), "go", "build", "-o", x.sdkBin, "./cmd/provider-sdk")
	return err
}

// resolveModules returns the version of each core module at the release:
// all at the tag for -local-core, otherwise from the tags of the checkout.
func (x *runner) resolveModules(ctx context.Context, sh *shell) (map[string]string, error) {
	if x.opts.localCore {
		modules := map[string]string{}
		for _, m := range coreModules() {
			modules[m.path] = x.opts.coreTag
		}
		return modules, nil
	}
	at, err := sh.run(ctx, x.opts.coreDir, "git", "tag", "--points-at", "HEAD")
	if err != nil {
		return nil, err
	}
	if !strings.Contains("\n"+at, "\n"+x.opts.coreTag+"\n") {
		return nil, fmt.Errorf("-core-dir %s is not checked out at %s", x.opts.coreDir, x.opts.coreTag)
	}
	tags, err := reachableTags(ctx, sh, x.opts.coreDir)
	if err != nil {
		return nil, err
	}
	return resolveCoreModules(x.opts.coreTag, tags)
}

// reachableTags returns the tags of the core checkout in dir that its HEAD
// contains: the module tags of the release and of every release before it
// on its line, not those of other release branches.
func reachableTags(ctx context.Context, sh *shell, dir string) ([]string, error) {
	shallow, err := sh.run(ctx, dir, "git", "rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(shallow) == "true" {
		return nil, fmt.Errorf("-core-dir %s is a shallow clone: the versions of the module sets the release kept are read from the tags its history holds, so fetch it with its full history and tags (fetch-depth: 0)", dir)
	}
	out, err := sh.run(ctx, dir, "git", "tag", "--merged", "HEAD")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

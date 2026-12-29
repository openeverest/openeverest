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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// The outcomes of a repository, in the report.
const (
	// statusReleased: tagged, and its release is published.
	statusReleased = "released"
	// statusTagged: tagged, but no release was published before the
	// timeout. Its release workflows may still be running, or have failed.
	statusTagged = "tagged"
	// statusAlreadyReleased: a release built against the core tag exists,
	// from an earlier run.
	statusAlreadyReleased = "already-released"
	// statusPushed: the commit was pushed, and the repository is never
	// tagged (release: none).
	statusPushed = "pushed"
	// statusWouldRelease: a dry run that got as far as the commit.
	statusWouldRelease = "would-release"
	// statusNeedsMerge: the default branch refused the push, so the commit
	// waits in a pull request; merge it and run again.
	statusNeedsMerge = "needs-merge"
	statusFailed     = "failed"
	// statusBlocked: a repository it depends on did not get tagged.
	statusBlocked = "blocked"
	statusSkipped = "skipped"
)

// goWorkOff runs the go command of a repository on its own go.mod, whatever
// go.work is around.
const goWorkOff = "GOWORK=off"

// The steps of the pipeline that run commands of repos.yaml.
const (
	stepGenerate = "generate"
	stepBuild    = "build"
	stepTest     = "test"
)

// releaseTrailer marks the commits the run makes with the core tag they are
// built against, which a later run reads to skip what is released already.
const releaseTrailer = "OpenEverest-Release"

// options configure a run.
type options struct {
	// coreTag is the core release to re-pin to, such as v2.0.0.
	coreTag string
	// coreDir is a checkout of core at coreTag, which the npm package
	// versions are read from.
	coreDir string
	// localCore replaces the core modules by the directories of coreDir
	// instead of requiring their tags, to rehearse before a tag exists. It
	// implies dryRun.
	localCore bool
	dryRun    bool
	// gitBase is where the repositories are cloned from, such as
	// https://github.com/openeverest.
	gitBase string
	workDir string
	jobs    int
	// versions are the versions to release repositories as, by name, in
	// place of the computed ones.
	versions map[string]string
	// releaseTimeout is how long to wait for a release to be published
	// after its tag is pushed, and pollInterval how often to look.
	releaseTimeout, pollInterval time.Duration
	// hubRepo is the repository of the extension catalog, or "" for none.
	hubRepo string
	// gitName and gitEmail sign the commits off.
	gitName, gitEmail string
}

// result is what happened to one repository.
type result struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Previous string `json:"previous,omitempty"`
	Version  string `json:"version,omitempty"`
	// Step is the step that failed, and Message why.
	Step       string   `json:"failedStep,omitempty"`
	Message    string   `json:"message,omitempty"`
	LogExcerpt string   `json:"logExcerpt,omitempty"`
	Commit     string   `json:"commit,omitempty"`
	Diffstat   string   `json:"diffstat,omitempty"`
	ReleaseURL string   `json:"releaseUrl,omitempty"`
	PRURL      string   `json:"pullRequestUrl,omitempty"`
	Notes      []string `json:"notes,omitempty"`

	// exports are the module paths of its exports, with the version they
	// are tagged at, for the repositories that require them; exportDirs are
	// their directories in the clone, which a dry run replaces them with.
	exports    map[string]string
	exportDirs map[string]string
	dir        string
	defaultRef string
}

// ok reports whether the repository got far enough for those that depend
// on it: tagged, or committed in a dry run.
func (r *result) ok() bool {
	switch r.Status {
	case statusReleased, statusTagged, statusAlreadyReleased, statusWouldRelease:
		return true
	}
	return false
}

// stepError is a failure of a step of the pipeline.
type stepError struct {
	step string
	err  error
}

func (e *stepError) Error() string { return e.step + ": " + e.err.Error() }
func (e *stepError) Unwrap() error { return e.err }

func fail(step string, err error) error { return &stepError{step: step, err: err} }

// runner runs the pipeline of every selected repository.
type runner struct {
	opts    options
	cfg     *config
	forge   forge
	modules map[string]string
	npm     map[string]string
	sdkBin  string

	mu      sync.Mutex
	results map[string]*result
	ready   map[string]chan struct{}
	// npmChecked caches whether npm serves a package version.
	npmChecked map[string]error
}

// runAll runs the pipeline of repos, in parallel but for the dependencies,
// and returns their results in the order of repos.
func (x *runner) runAll(ctx context.Context, repos []*repoConfig) []*result {
	x.results = map[string]*result{}
	x.ready = map[string]chan struct{}{}
	for _, rc := range repos {
		x.ready[rc.Name] = make(chan struct{})
	}
	jobs := max(x.opts.jobs, 1)
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for _, rc := range repos {
		wg.Go(func() {
			res := x.process(ctx, rc, sem)
			x.mu.Lock()
			x.results[rc.Name] = res
			x.mu.Unlock()
			x.markReady(rc.Name)
		})
	}
	wg.Wait()
	out := make([]*result, 0, len(repos))
	for _, rc := range repos {
		out = append(out, x.results[rc.Name])
	}
	return out
}

// markReady tells the repositories that depend on name that they may look
// at its result.
func (x *runner) markReady(name string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if ch, ok := x.ready[name]; ok {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
}

// setResult publishes a copy of res early, once its exports are tagged, so
// that dependents start while it waits for its release.
func (x *runner) setResult(res *result) {
	snapshot := *res
	x.mu.Lock()
	x.results[res.Name] = &snapshot
	x.mu.Unlock()
	x.markReady(res.Name)
}

// dependency returns the result of the repository name that rc depends on,
// once it is ready. A repository outside the run is looked up: it must have
// been released against the core tag by an earlier run.
func (x *runner) dependency(ctx context.Context, name string) *result {
	x.mu.Lock()
	ch, inRun := x.ready[name]
	x.mu.Unlock()
	if inRun {
		select {
		case <-ch:
		case <-ctx.Done():
			return &result{Name: name, Status: statusFailed, Message: ctx.Err().Error()}
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		return x.results[name]
	}
	rc := x.cfg.byName()[name]
	res := &result{Name: name, Kind: rc.Kind}
	sh := &shell{log: &bytes.Buffer{}, env: []string{goWorkOff}}
	dir := filepath.Join(x.opts.workDir, "deps", name)
	if err := x.clone(ctx, sh, rc, dir, res); err != nil {
		res.Status, res.Message = statusFailed, err.Error()
		return res
	}
	if released, err := x.releasedAlready(ctx, sh, rc, res); err != nil || !released {
		res.Status = statusFailed
		res.Message = fmt.Sprintf("it is not in this run and has no release built against %s; run it too", x.opts.coreTag)
		return res
	}
	return res
}

// process runs the pipeline of rc.
func (x *runner) process(ctx context.Context, rc *repoConfig, sem chan struct{}) *result {
	res := &result{Name: rc.Name, Kind: rc.Kind}
	if rc.Skip != "" {
		res.Status, res.Message = statusSkipped, strings.Join(strings.Fields(rc.Skip), " ")
		return res
	}
	deps := map[string]*result{}
	for _, dep := range rc.After {
		d := x.dependency(ctx, dep)
		if d == nil || !d.ok() {
			res.Status = statusBlocked
			res.Message = fmt.Sprintf("%s was not tagged: %s", dep, describe(d))
			return res
		}
		deps[dep] = d
	}
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		res.Status, res.Message = statusFailed, ctx.Err().Error()
		return res
	}
	freed := false
	defer func() {
		if !freed {
			<-sem
		}
	}()

	logPath := filepath.Join(x.opts.workDir, "logs", rc.Name+".log")
	logFile, err := os.Create(logPath) //nolint:gosec // under -work-dir
	if err != nil {
		res.Status, res.Step, res.Message = statusFailed, "log", err.Error()
		return res
	}
	defer func() { _ = logFile.Close() }()
	sh := &shell{log: logFile, env: []string{goWorkOff}}

	err = x.pipeline(ctx, sh, rc, res, deps, func() {
		// Waiting for a release needs no slot.
		<-sem
		freed = true
	})
	var se *stepError
	switch {
	case err == nil:
	case errors.As(err, &se):
		res.Status, res.Step, res.Message = statusFailed, se.step, se.err.Error()
	default:
		res.Status, res.Message = statusFailed, err.Error()
	}
	if res.Status == statusFailed {
		_ = logFile.Sync()
		res.LogExcerpt = tail(logPath, 40)
	}
	return res
}

func describe(r *result) string {
	if r == nil {
		return "not run"
	}
	if r.Message != "" {
		return r.Status + ", " + r.Message
	}
	return r.Status
}

// pipeline re-pins, regenerates, builds, tests, commits and releases one
// repository. freeSlot is called before waiting for the release.
func (x *runner) pipeline(ctx context.Context, sh *shell, rc *repoConfig, res *result, deps map[string]*result, freeSlot func()) error {
	dir := filepath.Join(x.opts.workDir, "repos", rc.Name)
	if err := x.clone(ctx, sh, rc, dir, res); err != nil {
		return err
	}
	released, err := x.releasedAlready(ctx, sh, rc, res)
	if err != nil {
		return fail("check", err)
	}
	if released {
		res.Status = statusAlreadyReleased
		x.setResult(res)
		freeSlot()
		return x.waitRelease(ctx, sh, rc, res)
	}
	if err := x.pickVersion(ctx, sh, rc, res); err != nil {
		return fail("version", err)
	}
	head, err := sh.run(ctx, dir, "git", "rev-parse", "HEAD")
	if err != nil {
		return fail("clone", err)
	}
	if err := x.prepareRelease(ctx, sh, rc, res, deps); err != nil {
		return err
	}
	if err := x.commit(ctx, sh, rc, res, strings.TrimSpace(head)); err != nil {
		return fail("commit", err)
	}
	if x.opts.dryRun {
		res.Status = statusWouldRelease
		return nil
	}
	if err := x.push(ctx, sh, rc, res); err != nil || res.Status == statusNeedsMerge {
		return err
	}
	if err := x.tag(ctx, sh, rc, res); err != nil {
		return err
	}
	if rc.Release == releaseNone {
		res.Status = statusPushed
		return nil
	}
	res.Status = statusTagged
	x.setResult(res)
	freeSlot()
	return x.waitRelease(ctx, sh, rc, res)
}

// prepareRelease re-pins the clone of rc, regenerates, stamps the version,
// builds and tests it, and checks that it may be released.
func (x *runner) prepareRelease(ctx context.Context, sh *shell, rc *repoConfig, res *result, deps map[string]*result) error {
	dir := res.dir
	replaced, err := x.repin(ctx, sh, rc, res, deps)
	if err != nil {
		return fail("repin", err)
	}
	if err := x.runCommands(ctx, sh, rc, dir, stepGenerate); err != nil {
		return err
	}
	provider := rc.Kind == kindProvider && rc.Release != releaseNone
	if provider {
		if err := sh.sh(ctx, dir, "make bump VERSION="+res.Version); err != nil {
			return fail("bump", err)
		}
	}
	if *rc.ReadmeRow {
		if err := x.readme(dir, res); err != nil {
			return fail("readme", err)
		}
	}
	for _, step := range []string{stepBuild, stepTest} {
		if err := x.runCommands(ctx, sh, rc, dir, step); err != nil {
			return err
		}
	}
	switch {
	case !provider:
	case replaced:
		res.Notes = append(res.Notes, "provider-sdk verify --release did not run: this dry run replaces modules that have no tag yet")
	default:
		if err := sh.sh(ctx, dir, fmt.Sprintf("go tool provider-sdk verify --release --version %s --chart-dir charts/%s", res.Version, rc.Chart)); err != nil {
			return fail("verify", err)
		}
	}
	return nil
}

// runCommands runs the commands of step for rc in dir.
func (x *runner) runCommands(ctx context.Context, sh *shell, rc *repoConfig, dir, step string) error {
	for _, c := range x.commands(rc, step) {
		if err := sh.sh(ctx, dir, c); err != nil {
			return fail(step, err)
		}
	}
	return nil
}

// clone clones rc into dir with its tags, and records its default branch.
func (x *runner) clone(ctx context.Context, sh *shell, rc *repoConfig, dir string, res *result) error {
	if err := os.RemoveAll(dir); err != nil {
		return fail("clone", err)
	}
	url := x.opts.gitBase + "/" + rc.Name + ".git"
	if _, err := sh.run(ctx, "", "git", "clone", "--quiet", "--filter=blob:none", url, dir); err != nil {
		return fail("clone", err)
	}
	ref, err := sh.run(ctx, dir, "git", "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return fail("clone", err)
	}
	for _, kv := range [][2]string{{"user.name", x.opts.gitName}, {"user.email", x.opts.gitEmail}} {
		if kv[1] == "" {
			continue
		}
		if _, err := sh.run(ctx, dir, "git", "config", kv[0], kv[1]); err != nil {
			return fail("clone", err)
		}
	}
	res.dir, res.defaultRef = dir, strings.TrimSpace(ref)
	return nil
}

// tags returns the tags of the clone dir that match pattern.
func tags(ctx context.Context, sh *shell, dir, pattern string) ([]string, error) {
	out, err := sh.run(ctx, dir, "git", "tag", "--list", pattern)
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// releasedAlready reports whether the latest release of rc was made by a
// run for the core tag, and records it in res.
func (x *runner) releasedAlready(ctx context.Context, sh *shell, rc *repoConfig, res *result) (bool, error) {
	all, err := tags(ctx, sh, res.dir, "v*")
	if err != nil {
		return false, err
	}
	latest := latestRelease(all)
	res.Previous = strings.TrimPrefix(latest, "v")
	if latest == "" {
		return false, nil
	}
	// The release workflow of some repositories commits on top of the run's
	// commit before tagging, so look a few commits back.
	msgs, err := sh.run(ctx, res.dir, "git", "log", "-n", "3", "--format=%B", latest)
	if err != nil {
		return false, err
	}
	annotation, err := sh.run(ctx, res.dir, "git", "tag", "--list", "--format=%(contents)", latest)
	if err != nil {
		return false, err
	}
	msgs += "\n" + annotation
	if !slices.Contains(trailerValues(msgs, releaseTrailer), x.opts.coreTag) {
		return false, nil
	}
	res.Version, res.Previous = res.Previous, ""
	x.setExports(rc, res)
	return true, nil
}

// trailerValues returns the values of the trailer key in msgs.
func trailerValues(msgs, key string) []string {
	var res []string
	for line := range strings.SplitSeq(msgs, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+":"); ok {
			res = append(res, strings.TrimSpace(v))
		}
	}
	return res
}

// setExports records the modules rc exports, at the version of res.
func (x *runner) setExports(rc *repoConfig, res *result) {
	res.exports, res.exportDirs = map[string]string{}, map[string]string{}
	for _, d := range rc.Exports {
		data, err := os.ReadFile(filepath.Join(res.dir, d, "go.mod")) //nolint:gosec // an export of repos.yaml
		if err != nil {
			continue
		}
		mod := modfile.ModulePath(data)
		res.exports[mod] = "v" + res.Version
		res.exportDirs[mod] = filepath.Join(res.dir, d)
	}
}

// pickVersion sets the version rc is released as.
func (x *runner) pickVersion(ctx context.Context, sh *shell, rc *repoConfig, res *result) error {
	v := x.opts.versions[rc.Name]
	if v == "" {
		var err error
		if v, err = nextVersion(prefixV(res.Previous), rc.GAVersion, x.opts.coreTag); err != nil {
			return err
		}
	}
	if !semver.IsValid("v" + v) {
		return fmt.Errorf("%q is not a version such as 0.8.0", v)
	}
	existing, err := tags(ctx, sh, res.dir, "v"+v)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return fmt.Errorf("v%s exists already, and is not built against %s: give the version to release as in versions", v, x.opts.coreTag)
	}
	res.Version = v
	x.setExports(rc, res)
	return nil
}

func prefixV(v string) string {
	if v == "" {
		return ""
	}
	return "v" + v
}

// commands returns the commands of step for rc: its own, or its kind's.
func (x *runner) commands(rc *repoConfig, step string) []string {
	own := map[string][]string{stepGenerate: rc.Generate, stepBuild: rc.Build, stepTest: rc.Test}[step]
	if own != nil {
		return own
	}
	switch rc.Kind {
	case kindProvider, kindMonitoring:
		switch step {
		case stepGenerate:
			return []string{"make generate"}
		case stepBuild:
			return []string{"make build"}
		case stepTest:
			return []string{"if grep -q '^test-unit:' Makefile; then make test-unit; else make test; fi"}
		}
	case kindPlugin:
		switch step {
		case stepBuild:
			return []string{"if [ -f package.json ]; then npm run build --if-present; fi", forEachModule("go build ./...")}
		case stepTest:
			return []string{"if [ -f package.json ]; then npm test --if-present; fi", forEachModule("go test ./...")}
		}
	}
	return nil
}

// forEachModule returns a command line that runs command in the directory
// of every Go module of the repository.
func forEachModule(command string) string {
	return `git ls-files -- '*go.mod' ':!:**/testdata/**' | while read -r f; do (cd "$(dirname "$f")" && ` + command + `) || exit 1; done`
}

// readme adds the compatibility row of the release to the README.
func (x *runner) readme(dir string, res *result) error {
	path := filepath.Join(dir, "README.md")
	data, err := os.ReadFile(path) //nolint:gosec // the README of the clone
	if err != nil {
		return err
	}
	minor := strings.TrimPrefix(semver.MajorMinor("v"+res.Version), "v")
	out, changed, err := addCompatRow(string(data), minor, strings.TrimPrefix(x.opts.coreTag, "v"))
	if err != nil {
		return err
	}
	if changed {
		res.Notes = append(res.Notes, fmt.Sprintf("added the README compatibility row for %s.x, copied from the latest row: check its operator and Kubernetes versions", minor))
		return os.WriteFile(path, []byte(out), 0o600) //nolint:gosec // the README of the clone, which keeps its mode
	}
	return nil
}

// commit commits what the pipeline changed, if anything, and records the
// diff of the run since head.
func (x *runner) commit(ctx context.Context, sh *shell, rc *repoConfig, res *result, head string) error {
	dir := res.dir
	if _, err := sh.run(ctx, dir, "git", "add", "--all"); err != nil {
		return err
	}
	if _, err := sh.run(ctx, dir, "git", "diff", "--cached", "--quiet"); err == nil {
		res.Notes = append(res.Notes, "nothing to change: the default branch is built against "+x.opts.coreTag+" already, so the release commit is empty")
	}
	// The commit is made even when empty: its trailer is what a later run
	// reads to tell that this release is built against the core tag.
	msg := fmt.Sprintf("chore: build against OpenEverest %s\n\n"+
		"Release %s %s built against\n"+
		"OpenEverest %s: the Re-release extensions workflow of\n"+
		"openeverest/openeverest re-pinned the OpenEverest modules and\n"+
		"regenerated (openeverest/openeverest#4230).\n\n"+
		"%s: %s", x.opts.coreTag, rc.Name, res.Version, x.opts.coreTag, releaseTrailer, x.opts.coreTag)
	if _, err := sh.run(ctx, dir, "git", "commit", "--quiet", "--allow-empty", "--signoff", "--message", msg); err != nil {
		return err
	}
	sha, err := sh.run(ctx, dir, "git", "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	res.Commit = strings.TrimSpace(sha)
	stat, err := sh.run(ctx, dir, "git", "diff", "--stat", head, "HEAD")
	if err != nil {
		return err
	}
	res.Diffstat = strings.TrimSpace(stat)
	diff, err := sh.run(ctx, dir, "git", "diff", head, "HEAD")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(x.opts.workDir, "diffs", rc.Name+".diff"), []byte(diff), 0o600)
}

// releaseBranch is the branch of a commit the default branch refused.
func (x *runner) releaseBranch() string {
	return "openeverest-" + x.opts.coreTag
}

// push pushes the commit to the default branch. When the branch refuses it,
// the commit goes to a pull request instead.
func (x *runner) push(ctx context.Context, sh *shell, rc *repoConfig, res *result) error {
	if _, err := sh.run(ctx, res.dir, "git", "push", "--quiet", "origin", "HEAD:refs/heads/"+res.defaultRef); err == nil {
		return nil
	}
	branch := x.releaseBranch()
	if _, err := sh.run(ctx, res.dir, "git", "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return fail("push", err)
	}
	url, err := x.forge.pullRequest(ctx, rc.Name, pullRequest{
		head:  branch,
		base:  res.defaultRef,
		title: "chore: build against OpenEverest " + x.opts.coreTag,
		body: fmt.Sprintf("The Re-release extensions workflow of openeverest/openeverest could not push to `%s`, so this pull request carries its commit: it re-pins the OpenEverest modules to %s to release %s %s. Merge it, then run the workflow again for this repository: it tags the merged commit.\n\nRefs openeverest/openeverest#4230",
			res.defaultRef, x.opts.coreTag, rc.Name, res.Version),
	})
	if err != nil {
		return fail("push", err)
	}
	res.Status, res.PRURL = statusNeedsMerge, url
	res.Message = "the default branch refused the push; merge the pull request and run again"
	return nil
}

// tag tags the commit and its exports, or starts the release workflow
// that tags it.
func (x *runner) tag(ctx context.Context, sh *shell, rc *repoConfig, res *result) error {
	var refs []string
	msg := fmt.Sprintf("%s %s, built against OpenEverest %s\n\n%s: %s", rc.Name, res.Version, x.opts.coreTag, releaseTrailer, x.opts.coreTag)
	names := make([]string, 0, len(rc.Exports)+1)
	for _, d := range rc.Exports {
		names = append(names, d+"/v"+res.Version)
	}
	if rc.Release == releaseTag {
		names = append(names, "v"+res.Version)
	}
	for _, n := range names {
		if _, err := sh.run(ctx, res.dir, "git", "tag", "--annotate", "--message", msg, n); err != nil {
			return fail("tag", err)
		}
		refs = append(refs, "refs/tags/"+n)
	}
	if len(refs) > 0 {
		args := append([]string{"push", "--quiet", "--atomic", "origin"}, refs...)
		if _, err := sh.run(ctx, res.dir, "git", args...); err != nil {
			return fail("tag", err)
		}
	}
	if rc.Release == releaseDispatch {
		if err := x.forge.dispatch(ctx, rc.Name, "release.yaml", res.defaultRef, map[string]string{"version": res.Version}); err != nil {
			return fail("release", err)
		}
	}
	return nil
}

// waitRelease waits until the release of res is published, or the timeout.
func (x *runner) waitRelease(ctx context.Context, sh *shell, rc *repoConfig, res *result) error {
	if x.opts.dryRun || rc.Release == releaseNone {
		return nil
	}
	deadline := time.Now().Add(x.opts.releaseTimeout)
	tag := "v" + res.Version
	for {
		var url string
		var err error
		if rc.Release == releaseDispatch {
			// Its workflow releases the chart under a name of its own, and
			// tags last.
			var out string
			out, err = sh.run(ctx, res.dir, "git", "ls-remote", "--tags", "origin", "refs/tags/"+tag)
			if strings.TrimSpace(out) != "" {
				url = x.opts.gitBase + "/" + rc.Name + "/releases/tag/" + tag
			}
		} else {
			url, err = x.forge.release(ctx, rc.Name, tag)
		}
		if err != nil {
			return fail("release", err)
		}
		if url != "" {
			res.ReleaseURL = url
			if res.Status != statusAlreadyReleased {
				res.Status = statusReleased
			}
			return nil
		}
		if time.Now().After(deadline) {
			res.Status = statusTagged
			res.Message = fmt.Sprintf("no release %s after %s: look at its release workflows", tag, x.opts.releaseTimeout)
			return nil
		}
		select {
		case <-ctx.Done():
			return fail("release", ctx.Err())
		case <-time.After(x.opts.pollInterval):
		}
	}
}

// commandPin matches a command of provider-sdk/v2 run at a version, as in
// the generate directive of a Go source or in a Makefile.
var commandPin = regexp.MustCompile(`(` + regexp.QuoteMeta(sdkModule) + `/cmd/[a-z-]+)@v[0-9A-Za-z.+-]+`)

// repin moves every Go module of the repository that requires a core module
// to the core release, and a plugin's npm packages to those of the core
// release. It reports whether a dry run replaced a module by a directory.
func (x *runner) repin(ctx context.Context, sh *shell, rc *repoConfig, res *result, deps map[string]*result) (bool, error) {
	replaced := x.opts.localCore
	mods, err := goModules(res.dir)
	if err != nil {
		return false, err
	}
	for _, m := range mods {
		r, err := x.repinModule(ctx, sh, rc, filepath.Join(res.dir, m), deps)
		if err != nil {
			return false, fmt.Errorf("%s: %w", filepath.Join(m, "go.mod"), err)
		}
		replaced = replaced || r
	}
	if !x.opts.localCore {
		if err := rewritePins(res.dir, x.modules[sdkModule]); err != nil {
			return false, err
		}
	}
	if rc.Kind == kindPlugin {
		if err := x.repinNPM(ctx, sh, res.dir); err != nil {
			return false, err
		}
	}
	return replaced, nil
}

// goModules returns the directories of the go.mod files of the repository
// in dir, relative to it, but those of testdata and vendored code.
func goModules(dir string) ([]string, error) {
	var res []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && p != dir && (name == "testdata" || name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".")) {
			return filepath.SkipDir
		}
		if !d.IsDir() && name == "go.mod" {
			rel, err := filepath.Rel(dir, filepath.Dir(p))
			if err != nil {
				return err
			}
			res = append(res, rel)
		}
		return nil
	})
	return res, err
}

// The modules before core split its repository, which migrate moves from.
const (
	oldCoreModule = coreRepo + "/v2"
	oldSDKModule  = "github.com/openeverest/provider-sdk"
)

// repinModule re-pins the Go module in dir. It reports whether it replaced
// a module by a directory.
func (x *runner) repinModule(ctx context.Context, sh *shell, rc *repoConfig, dir string, deps map[string]*result) (bool, error) {
	f, err := readModFile(dir)
	if err != nil {
		return false, err
	}
	core, own := requirements(f, rc)
	if !core && !own {
		return false, nil
	}
	if core {
		out, err := sh.run(ctx, dir, x.sdkBin, x.migrateArgs()...)
		if err != nil {
			return false, fmt.Errorf("provider-sdk migrate: %w", err)
		}
		if strings.Contains(out, "Review by hand") {
			fmt.Fprintln(sh.log, "provider-sdk migrate left lines to review by hand, listed above")
		}
	}
	if f, err = readModFile(dir); err != nil {
		return false, err
	}
	edits, replaced, err := x.pins(f, rc, deps)
	if err != nil {
		return false, err
	}
	if len(edits) > 0 {
		if _, err := sh.run(ctx, dir, "go", append([]string{"mod", "edit"}, edits...)...); err != nil {
			return false, err
		}
	}
	if _, err := sh.run(ctx, dir, "go", "mod", "tidy"); err != nil {
		return false, err
	}
	return replaced, nil
}

// migrateArgs returns the arguments of provider-sdk migrate: the core
// release as the version, and each module whose set the release kept at an
// earlier tag at that tag, as migrate would otherwise require it at a
// version that does not exist.
func (x *runner) migrateArgs() []string {
	args := []string{"migrate", "--version", x.opts.coreTag}
	for _, m := range coreModules() {
		if v := x.modules[m.path]; v != "" && v != x.opts.coreTag {
			args = append(args, "--module-version", m.path+"@"+v)
		}
	}
	return args
}

// pins returns the go mod edit flags that require the modules f requires
// at the versions of the run: the core modules at those of the core tag,
// those of repositories rc depends on at the version they are released as.
// It reports whether a flag replaces a module by a directory.
func (x *runner) pins(f *modfile.File, rc *repoConfig, deps map[string]*result) ([]string, bool, error) {
	var edits []string
	replaced := false
	for _, m := range coreModules() {
		if x.opts.localCore {
			// Every core module, required or not: those it requires, such as
			// provider-sdk, require the others at versions that only exist
			// in core's tree.
			edits = append(edits, "-replace="+m.path+"="+filepath.Join(x.opts.coreDir, m.dir))
			replaced = true
		}
		switch {
		case !requires(f, m.path):
		case x.opts.localCore:
			edits = append(edits, "-require="+m.path+"@"+x.opts.coreTag)
		default:
			edits = append(edits, "-require="+m.path+"@"+x.modules[m.path])
		}
	}
	for mod, from := range rc.Requires {
		if !requires(f, mod) {
			continue
		}
		dep := deps[from]
		if dep == nil || dep.exports[mod] == "" {
			return nil, false, fmt.Errorf("%s does not export %s", from, mod)
		}
		edits = append(edits, "-require="+mod+"@"+dep.exports[mod])
		if dep.Status == statusWouldRelease {
			edits = append(edits, "-replace="+mod+"="+dep.exportDirs[mod])
			replaced = true
		}
	}
	return edits, replaced, nil
}

// requirements reports whether f requires a module of core, old or new,
// and whether it requires a module of a repository rc depends on.
func requirements(f *modfile.File, rc *repoConfig) (bool, bool) {
	core, own := false, false
	for _, r := range f.Require {
		p := r.Mod.Path
		core = core || p == oldCoreModule || p == oldSDKModule || strings.HasPrefix(p, coreRepo+"/")
		_, req := rc.Requires[p]
		own = own || req
	}
	return core, own
}

func readModFile(dir string) (*modfile.File, error) {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod")) //nolint:gosec // a go.mod of the clone
	if err != nil {
		return nil, err
	}
	return modfile.Parse("go.mod", data, nil)
}

func requires(f *modfile.File, path string) bool {
	return slices.ContainsFunc(f.Require, func(r *modfile.Require) bool { return r.Mod.Path == path })
}

// rewritePins sets the version of every command of provider-sdk/v2 run at
// a version, in the Go sources, Makefiles, scripts and workflows of the
// repository in dir, to version.
func rewritePins(dir, version string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != dir && (name == "node_modules" || name == "vendor" || name == "testdata" || name == ".git" || name == "bin") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(name)
		if name != "Makefile" && !slices.Contains([]string{".go", ".mk", ".sh", ".yaml", ".yml"}, ext) {
			return nil
		}
		data, err := os.ReadFile(p) //nolint:gosec // a file of the clone
		if err != nil {
			return err
		}
		out := commandPin.ReplaceAll(data, []byte("${1}@"+version))
		if bytes.Equal(out, data) {
			return nil
		}
		return os.WriteFile(p, out, 0o600) //nolint:gosec // a file of the clone; an existing file keeps its mode
	})
}

// repinNPM moves the plugin's dependencies on the npm packages core
// publishes to the versions of the core release, and installs.
func (x *runner) repinNPM(ctx context.Context, sh *shell, dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, "package.json")) //nolint:gosec // the package.json of the clone
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var pj struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(data, &pj); err != nil {
		return fmt.Errorf("package.json: %w", err)
	}
	var prod, dev []string
	for _, pkg := range []string{pluginSDKPackage, pluginThemePackage} {
		want := "^" + x.npm[pkg]
		for _, d := range []struct {
			have map[string]string
			list *[]string
		}{{pj.Dependencies, &prod}, {pj.DevDependencies, &dev}} {
			have, ok := d.have[pkg]
			if !ok || have == want {
				continue
			}
			if err := x.npmServes(ctx, sh, dir, pkg, x.npm[pkg]); err != nil {
				return err
			}
			*d.list = append(*d.list, pkg+"@"+want)
		}
	}
	if len(prod) == 0 && len(dev) == 0 {
		_, err := sh.run(ctx, dir, "npm", "ci", "--no-audit", "--no-fund")
		return err
	}
	if len(prod) > 0 {
		if _, err := sh.run(ctx, dir, "npm", append([]string{"install", "--no-audit", "--no-fund", "--save"}, prod...)...); err != nil {
			return err
		}
	}
	if len(dev) > 0 {
		if _, err := sh.run(ctx, dir, "npm", append([]string{"install", "--no-audit", "--no-fund", "--save-dev"}, dev...)...); err != nil {
			return err
		}
	}
	return nil
}

// npmServes returns an error unless the npm registry serves version of pkg.
func (x *runner) npmServes(ctx context.Context, sh *shell, dir, pkg, version string) error {
	key := pkg + "@" + version
	x.mu.Lock()
	err, ok := x.npmChecked[key]
	x.mu.Unlock()
	if ok {
		return err
	}
	out, err := sh.run(ctx, dir, "npm", "view", key, "version")
	if err == nil && strings.TrimSpace(out) != version {
		err = errors.New("not found")
	}
	if err != nil {
		err = fmt.Errorf("core %s carries %s, which npm does not serve: publish it first (%w)", x.opts.coreTag, key, err)
	}
	x.mu.Lock()
	x.npmChecked[key] = err
	x.mu.Unlock()
	return err
}

// tail returns the last n lines of the file at path.
func tail(path string, n int) string {
	data, err := os.ReadFile(path) //nolint:gosec // a log under -work-dir
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeForge is GitHub in memory: every tag has its release at once.
type fakeForge struct {
	mu         sync.Mutex
	dispatched []string
	prs        []pullRequest
}

func (f *fakeForge) release(_ context.Context, repo, tag string) (string, error) {
	return "https://example.com/" + repo + "/releases/" + tag, nil
}

func (f *fakeForge) dispatch(_ context.Context, repo, workflow, _ string, inputs map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dispatched = append(f.dispatched, repo+" "+workflow+" "+inputs["version"])
	return nil
}

func (f *fakeForge) pullRequest(_ context.Context, repo string, pr pullRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs = append(f.prs, pr)
	return "https://example.com/" + repo + "/pull/1", nil
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "init.defaultBranch=main"}, args...)...) //nolint:gosec // git, in a test
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Run(), "git %v: %s", args, out.String())
	return strings.TrimSpace(out.String())
}

// remote creates the bare repository base/name.git holding files, tagged
// with tags.
func remote(t *testing.T, base, name string, files map[string]string, tags ...string) {
	t.Helper()
	work := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.MkdirAll(work, 0o750))
	git(t, work, "init", "--quiet")
	for rel, data := range files {
		p := filepath.Join(work, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
	}
	git(t, work, "add", "--all")
	git(t, work, "commit", "--quiet", "--message", "initial")
	for _, tag := range tags {
		git(t, work, "tag", tag)
	}
	git(t, base, "clone", "--quiet", "--bare", work, name+".git")
}

const fixtureConfig = `repositories:
  - name: lib
    kind: plugin
    exports: [api]
    test: ["test -f api/go.mod"]
    build: ["true"]
  - name: app
    kind: plugin
    after: [lib]
    requires:
      example.com/lib/api: lib
    test: ["go build ./..."]
    build: ["true"]
  - name: alone
    kind: plugin
    release: dispatch
    test: ["true"]
    build: ["true"]
  - name: broken
    kind: plugin
    test: ["echo the test failed; exit 1"]
  - name: after-broken
    kind: plugin
    after: [broken]
`

// fixture creates the remotes of fixtureConfig and a runner over them.
func fixture(t *testing.T, dryRun bool) (*runner, []*repoConfig, string, *fakeForge) {
	t.Helper()
	base := t.TempDir()
	remote(t, base, "lib", map[string]string{
		"README.md":  "lib\n",
		"api/go.mod": "module example.com/lib/api\n\ngo 1.24\n",
		"api/api.go": "package api\n\nconst Name = \"lib\"\n",
	}, "v0.1.0", "api/v0.1.0")
	remote(t, base, "app", map[string]string{
		"go.mod":                 "module example.com/app\n\ngo 1.24\n\nrequire example.com/lib/api v0.1.0\n\nreplace example.com/lib/api => ./third_party/api\n",
		"main.go":                "package main\n\nimport \"example.com/lib/api\"\n\nfunc main() { println(api.Name) }\n",
		"third_party/api/go.mod": "module example.com/lib/api\n\ngo 1.24\n",
		"third_party/api/api.go": "package api\n\nconst Name = \"vendored\"\n",
	}, "v0.3.2")
	remote(t, base, "alone", map[string]string{"README.md": "alone\n"})
	remote(t, base, "broken", map[string]string{"README.md": "broken\n"}, "v0.1.0")
	remote(t, base, "after-broken", map[string]string{"README.md": "x\n"})

	cfg, err := parseConfig([]byte(fixtureConfig))
	require.NoError(t, err)
	repos, err := cfg.selectRepos(nil)
	require.NoError(t, err)
	work := t.TempDir()
	for _, d := range []string{"logs", "diffs", "repos", "deps", "bin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(work, d), 0o750))
	}
	ff := &fakeForge{}
	x := &runner{
		opts: options{
			coreTag: "v2.0.0", dryRun: dryRun, gitBase: base, workDir: work, jobs: 2,
			releaseTimeout: time.Second, pollInterval: 10 * time.Millisecond,
			gitName: "Release Bot", gitEmail: "bot@example.com",
		},
		cfg: cfg, forge: ff, modules: map[string]string{}, npm: map[string]string{}, npmChecked: map[string]error{},
		sdkBin: "false",
	}
	return x, repos, base, ff
}

func byName(results []*result) map[string]*result {
	m := map[string]*result{}
	for _, r := range results {
		m[r.Name] = r
	}
	return m
}

func TestRunReleases(t *testing.T) {
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	x, repos, base, ff := fixture(t, false)
	results := byName(x.runAll(t.Context(), repos))

	lib := results["lib"]
	assert.Equal(t, statusReleased, lib.Status, lib.Message+"\n"+lib.LogExcerpt)
	assert.Equal(t, "0.1.0", lib.Previous)
	assert.Equal(t, "0.2.0", lib.Version)
	assert.Equal(t, "https://example.com/lib/releases/v0.2.0", lib.ReleaseURL)
	tags := git(t, filepath.Join(base, "lib.git"), "tag", "--list")
	assert.Contains(t, tags, "v0.2.0")
	assert.Contains(t, tags, "api/v0.2.0", "the exported module is tagged with the release")

	app := results["app"]
	require.Equal(t, statusReleased, app.Status, app.Message+"\n"+app.LogExcerpt)
	assert.Equal(t, "0.4.0", app.Version)
	goMod := git(t, filepath.Join(base, "app.git"), "show", "main:go.mod")
	assert.Contains(t, goMod, "require example.com/lib/api v0.2.0", "it requires the module at the release just tagged")
	msg := git(t, filepath.Join(base, "app.git"), "log", "-1", "--format=%B", "v0.4.0")
	assert.Contains(t, msg, "chore: build against OpenEverest v2.0.0")
	assert.Contains(t, msg, "OpenEverest-Release: v2.0.0")
	assert.Contains(t, msg, "Signed-off-by: Release Bot <bot@example.com>")

	alone := results["alone"]
	assert.Equal(t, "0.1.0", alone.Version, "a repository never released starts at 0.1.0")
	assert.Equal(t, []string{"alone release.yaml 0.1.0"}, ff.dispatched)
	assert.Equal(t, statusTagged, alone.Status, "its workflow never tagged, so the run gave up waiting")
	assert.Contains(t, alone.Message, "no release v0.1.0")

	broken := results["broken"]
	assert.Equal(t, statusFailed, broken.Status)
	assert.Equal(t, "test", broken.Step)
	assert.Contains(t, broken.LogExcerpt, "the test failed")
	assert.NotContains(t, git(t, filepath.Join(base, "broken.git"), "tag", "--list"), "v0.2.0", "nothing is tagged after a failure")

	assert.Equal(t, statusBlocked, results["after-broken"].Status)
	assert.Contains(t, results["after-broken"].Message, "broken was not tagged")

	// A second run skips what it released.
	x2, repos2, _, _ := fixture(t, false)
	x2.opts.gitBase = base
	again := byName(x2.runAll(t.Context(), repos2))
	assert.Equal(t, statusAlreadyReleased, again["lib"].Status)
	assert.Equal(t, "0.2.0", again["lib"].Version)
	assert.Equal(t, statusAlreadyReleased, again["app"].Status)
	assert.Equal(t, "0.4.0", again["app"].Version)
}

func TestRunDry(t *testing.T) {
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	x, repos, base, ff := fixture(t, true)
	results := byName(x.runAll(t.Context(), repos[:2]))
	for _, name := range []string{"lib", "app"} {
		assert.Equal(t, statusWouldRelease, results[name].Status, results[name].LogExcerpt)
	}
	assert.Equal(t, "0.4.0", results["app"].Version)
	assert.NotContains(t, git(t, filepath.Join(base, "lib.git"), "tag", "--list"), "v0.2.0", "a dry run pushes nothing")
	assert.Empty(t, ff.dispatched)
	diff, err := os.ReadFile(filepath.Join(x.opts.workDir, "diffs", "app.diff"))
	require.NoError(t, err)
	assert.Contains(t, string(diff), "+require example.com/lib/api v0.2.0")
	assert.Contains(t, string(diff), "example.com/lib/api => "+filepath.Join(x.opts.workDir, "repos", "lib", "api"),
		"a dry run builds against the clone of the module it depends on, which has no tag yet")
}

func TestRunNeedsMerge(t *testing.T) {
	t.Parallel()
	x, repos, base, ff := fixture(t, false)
	hook := filepath.Join(base, "alone.git", "hooks", "pre-receive")
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nwhile read old new ref; do [ \"$ref\" = refs/heads/main ] && { echo protected; exit 1; }; done\nexit 0\n"), 0o700)) //nolint:gosec // a hook must be executable
	results := byName(x.runAll(t.Context(), []*repoConfig{repos[2]}))
	alone := results["alone"]
	assert.Equal(t, statusNeedsMerge, alone.Status, alone.LogExcerpt)
	assert.Equal(t, "https://example.com/alone/pull/1", alone.PRURL)
	require.Len(t, ff.prs, 1)
	assert.Equal(t, "openeverest-v2.0.0", ff.prs[0].head)
	assert.Equal(t, "main", ff.prs[0].base)
	assert.Empty(t, ff.dispatched, "nothing is released before the merge")
	assert.Contains(t, git(t, filepath.Join(base, "alone.git"), "branch", "--list"), "openeverest-v2.0.0")
}

func TestReport(t *testing.T) {
	t.Parallel()
	rep := &report{CoreTag: "v2.0.0", DryRun: true, Repos: []*result{
		{Name: "a", Status: statusWouldRelease, Previous: "0.1.0", Version: "0.2.0", Notes: []string{"a | note"}},
		{Name: "b", Status: statusFailed, Step: "test", Message: "exit 1", LogExcerpt: "FAIL"},
	}, Hub: &hubResult{Status: statusWouldRelease, Bumps: []bump{{Repository: "a", Formula: "f.yaml", From: "0.1.0", To: "0.2.0"}}}}
	var b bytes.Buffer
	rep.markdown(&b)
	out := b.String()
	assert.Contains(t, out, "(dry run: nothing was pushed, tagged or released)")
	assert.Contains(t, out, "1 would-release, 1 failed.")
	assert.Contains(t, out, "| a | would-release | 0.1.0 → 0.2.0 |  | a \\| note |")
	assert.Contains(t, out, "| b | failed |  | test | exit 1 |")
	assert.Contains(t, out, "<details><summary>b: test failed</summary>")
	assert.Contains(t, out, "- a: `f.yaml` 0.1.0 → 0.2.0")
	assert.True(t, rep.failed())
	rep.Repos = rep.Repos[:1]
	assert.False(t, rep.failed())
}

func TestHub(t *testing.T) {
	t.Parallel()
	x, repos, base, ff := fixture(t, false)
	remote(t, base, "hub", map[string]string{
		"extensions/plugins/lib/formula.yaml":   "spec:\n  artifacts:\n    chart:\n      channels:\n        stable:\n          ref: " + chartRegistry + "lib\n          version: \"0.1.0\"\n",
		"extensions/plugins/other/formula.yaml": "spec:\n  artifacts:\n    chart:\n      channels:\n        stable:\n          ref: " + chartRegistry + "other\n          version: \"1.0.0\"\n",
	})
	x.opts.hubRepo = "hub"
	results := []*result{
		{Name: "lib", Status: statusReleased, Version: "0.2.0"},
		{Name: "app", Status: statusTagged, Version: "0.4.0"},
		{Name: "alone", Status: statusReleased, Version: "0.1.0"},
		{Name: "broken", Status: statusFailed},
	}
	hr := x.hub(t.Context(), results, repos)
	require.Equal(t, "opened", hr.Status, hr.Message)
	assert.Equal(t, []bump{{Repository: "lib", Formula: "extensions/plugins/lib/formula.yaml", From: "0.1.0", To: "0.2.0"}}, hr.Bumps)
	assert.Equal(t, []string{"alone (no formula references " + chartRegistry + "alone)", "app (its release is not out)"}, hr.Left)
	require.Len(t, ff.prs, 1)
	assert.Contains(t, ff.prs[0].body, "**Merge only once every release below is out**")
	formula := git(t, filepath.Join(base, "hub.git"), "show", "openeverest-v2.0.0:extensions/plugins/lib/formula.yaml")
	assert.Contains(t, formula, `version: "0.2.0"`)
	assert.Contains(t, git(t, filepath.Join(base, "hub.git"), "show", "main:extensions/plugins/lib/formula.yaml"), `version: "0.1.0"`, "main is left to the pull request")
}

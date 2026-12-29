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
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// chartRegistry is where the extensions of the organisation publish their
// charts, which the hub formulas reference.
const chartRegistry = "oci://ghcr.io/openeverest/charts/"

// hubResult is what the run did to the extension catalog.
type hubResult struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	PRURL   string `json:"pullRequestUrl,omitempty"`
	Bumps   []bump `json:"bumps,omitempty"`
	// Left are the repositories released without a formula to bump, or
	// whose formula was not bumped because their release is not out.
	Left []string `json:"left,omitempty"`
}

// bump is the move of one formula to a release.
type bump struct {
	Repository string `json:"repository"`
	Formula    string `json:"formula"`
	From       string `json:"from"`
	To         string `json:"to"`
}

// hub moves the formula of every repository released to its release, in
// one draft pull request to the catalog, to merge once every release is
// out. A dry run only writes the diff.
func (x *runner) hub(ctx context.Context, results []*result, repos []*repoConfig) *hubResult {
	hr := &hubResult{}
	if x.opts.hubRepo == "" {
		hr.Status = statusSkipped
		return hr
	}
	logFile, err := os.Create(filepath.Join(x.opts.workDir, "logs", x.opts.hubRepo+".log"))
	if err != nil {
		hr.Status, hr.Message = statusFailed, err.Error()
		return hr
	}
	defer func() { _ = logFile.Close() }()
	sh := &shell{log: logFile}
	versions, charts := releasedCharts(results, repos, hr)
	if len(versions) == 0 {
		hr.Status, hr.Message = statusSkipped, "no repository released"
		return hr
	}
	hubConfig := &repoConfig{Name: x.opts.hubRepo}
	res := &result{Name: x.opts.hubRepo}
	if err := x.clone(ctx, sh, hubConfig, filepath.Join(x.opts.workDir, "repos", x.opts.hubRepo), res); err != nil {
		hr.Status, hr.Message = statusFailed, err.Error()
		return hr
	}
	found, err := bumpFormulas(res.dir, versions, charts, hr)
	if err != nil {
		hr.Status, hr.Message = statusFailed, err.Error()
		return hr
	}
	for ref, name := range charts {
		if !found[ref] {
			hr.Left = append(hr.Left, name+" (no formula references "+ref+")")
		}
	}
	sort.Strings(hr.Left)
	sort.Slice(hr.Bumps, func(i, j int) bool { return hr.Bumps[i].Repository < hr.Bumps[j].Repository })
	if len(hr.Bumps) == 0 {
		hr.Status, hr.Message = statusSkipped, "no formula to move"
		return hr
	}
	if err := x.hubCommit(ctx, sh, res, hr); err != nil {
		hr.Status, hr.Message = statusFailed, err.Error()
	}
	return hr
}

// releasedCharts returns the version of the chart of each repository
// released, by chart reference, and the repository of each, and records in
// hr those whose release is not out.
func releasedCharts(results []*result, repos []*repoConfig, hr *hubResult) (map[string]string, map[string]string) {
	byName := map[string]*repoConfig{}
	for _, rc := range repos {
		byName[rc.Name] = rc
	}
	versions := map[string]string{} // chart reference -> version
	charts := map[string]string{}   // chart reference -> repository
	for _, r := range results {
		rc := byName[r.Name]
		if rc == nil || rc.Release == releaseNone {
			continue
		}
		switch r.Status {
		case statusReleased, statusAlreadyReleased, statusWouldRelease:
			ref := chartRegistry + rc.Chart
			versions[ref], charts[ref] = r.Version, r.Name
		case statusTagged:
			hr.Left = append(hr.Left, r.Name+" (its release is not out)")
		}
	}
	return versions, charts
}

// bumpFormulas moves the formulas of the catalog in dir that reference a
// chart of versions to that version, records the moves in hr, and returns
// the chart references some formula has.
func bumpFormulas(dir string, versions, charts map[string]string, hr *hubResult) (map[string]bool, error) {
	found := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(dir, "extensions"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "formula.yaml" {
			return err
		}
		data, err := os.ReadFile(p) //nolint:gosec // a formula of the clone
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		changed := false
		for ref, version := range versions {
			out, from, ok := bumpFormula(data, ref, version)
			if !ok {
				continue
			}
			found[ref] = true
			if from == version {
				continue
			}
			data, changed = out, true
			hr.Bumps = append(hr.Bumps, bump{Repository: charts[ref], Formula: filepath.ToSlash(rel), From: from, To: version})
		}
		if !changed {
			return nil
		}
		return os.WriteFile(p, data, 0o600) //nolint:gosec // a formula of the clone, which keeps its mode
	})
	return found, err
}

func (x *runner) hubCommit(ctx context.Context, sh *shell, res *result, hr *hubResult) error {
	head, err := sh.run(ctx, res.dir, "git", "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	title := "chore: move the extensions to their releases for OpenEverest " + x.opts.coreTag
	if _, err := sh.run(ctx, res.dir, "git", "commit", "--quiet", "--all", "--signoff", "--message",
		title+"\n\nMade by the Re-release extensions workflow of openeverest/openeverest\n(openeverest/openeverest#4230)."); err != nil {
		return err
	}
	diff, err := sh.run(ctx, res.dir, "git", "diff", strings.TrimSpace(head), "HEAD")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(x.opts.workDir, "diffs", x.opts.hubRepo+".diff"), []byte(diff), 0o600); err != nil {
		return err
	}
	if x.opts.dryRun {
		hr.Status = statusWouldRelease
		return nil
	}
	branch := x.releaseBranch()
	if _, err := sh.run(ctx, res.dir, "git", "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return err
	}
	var body strings.Builder
	fmt.Fprintf(&body, "Moves each extension the Re-release extensions workflow of openeverest/openeverest released for OpenEverest %s to that release. **Merge only once every release below is out** and the workflow's report shows nothing left to fix: before that, the catalog would offer a mix of builds for different cores.\n\n", x.opts.coreTag)
	body.WriteString("| Repository | Formula | From | To |\n| --- | --- | --- | --- |\n")
	for _, b := range hr.Bumps {
		fmt.Fprintf(&body, "| %s | `%s` | `%s` | `%s` |\n", b.Repository, b.Formula, b.From, b.To)
	}
	if len(hr.Left) > 0 {
		fmt.Fprintf(&body, "\nNot moved: %s.\n", strings.Join(hr.Left, ", "))
	}
	body.WriteString("\nRefs openeverest/openeverest#4230\n")
	url, err := x.forge.pullRequest(ctx, x.opts.hubRepo, pullRequest{head: branch, base: res.defaultRef, title: title, body: body.String()})
	if err != nil {
		return err
	}
	hr.Status, hr.PRURL = "opened", url
	return nil
}

// bumpFormula sets the version of the chart channel of a formula whose
// ref is ref to version, keeping the rest of the file as it is. It returns
// the formula, the version it had, and whether it references ref.
func bumpFormula(data []byte, ref, version string) ([]byte, string, bool) {
	lines := bytes.Split(data, []byte("\n"))
	armed, found := false, false
	from := ""
	for i, line := range lines {
		s := strings.TrimSpace(string(line))
		if v, ok := strings.CutPrefix(s, "ref:"); ok {
			armed = strings.Trim(strings.TrimSpace(v), `"'`) == ref
			found = found || armed
			continue
		}
		if !armed {
			continue
		}
		if v, ok := strings.CutPrefix(s, "version:"); ok {
			from = strings.Trim(strings.TrimSpace(v), `"'`)
			indent := line[:len(line)-len(bytes.TrimLeft(line, " \t"))]
			lines[i] = []byte(string(indent) + `version: "` + version + `"`)
			armed = false
			continue
		}
		if s == "" || strings.HasSuffix(s, ":") {
			armed = false
		}
	}
	return bytes.Join(lines, []byte("\n")), from, found
}

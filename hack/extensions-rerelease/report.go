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
	"fmt"
	"io"
	"strings"
)

// report is the outcome of a run, written as report.json.
type report struct {
	CoreTag  string            `json:"coreTag"`
	DryRun   bool              `json:"dryRun"`
	Modules  map[string]string `json:"modules"`
	Packages map[string]string `json:"npmPackages,omitempty"`
	Repos    []*result         `json:"repositories"`
	Hub      *hubResult        `json:"hub,omitempty"`
}

// failed reports whether anything is left to fix by hand.
func (r *report) failed() bool {
	for _, res := range r.Repos {
		switch res.Status {
		case statusFailed, statusBlocked, statusNeedsMerge, statusTagged:
			return true
		}
	}
	return r.Hub != nil && r.Hub.Status == statusFailed
}

// markdown writes the report as the summary of the workflow run.
func (r *report) markdown(w io.Writer) {
	mode := ""
	if r.DryRun {
		mode = " (dry run: nothing was pushed, tagged or released)"
	}
	fmt.Fprintf(w, "## Re-release of the extensions for OpenEverest %s%s\n\n", r.CoreTag, mode)
	counts := map[string]int{}
	for _, res := range r.Repos {
		counts[res.Status]++
	}
	var parts []string
	for _, s := range []string{statusReleased, statusAlreadyReleased, statusWouldRelease, statusPushed, statusTagged, statusNeedsMerge, statusFailed, statusBlocked, statusSkipped} {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
		}
	}
	fmt.Fprintf(w, "%s.\n\n", strings.Join(parts, ", "))
	fmt.Fprintln(w, "| Repository | Status | Version | Failed step | Details |")
	fmt.Fprintln(w, "| --- | --- | --- | --- | --- |")
	for _, res := range r.Repos {
		fmt.Fprintln(w, res.row())
	}
	r.hubMarkdown(w)
	for _, res := range r.Repos {
		if res.LogExcerpt == "" {
			continue
		}
		fmt.Fprintf(w, "\n<details><summary>%s: %s failed</summary>\n\n```\n%s\n```\n\n</details>\n", res.Name, res.Step, res.LogExcerpt)
	}
	fmt.Fprintln(w, "\nThe full logs and the diff of each repository are in the run's artifact. Fix a failure by hand, then run again for that repository: what is released already is skipped.")
}

// row returns the line of the summary table for res.
func (res *result) row() string {
	version := res.Version
	if res.Previous != "" && version != "" {
		version = res.Previous + " → " + version
	}
	var details []string
	for _, u := range []string{res.ReleaseURL, res.PRURL} {
		if u != "" {
			details = append(details, u)
		}
	}
	if res.Message != "" {
		details = append(details, cell(res.Message))
	}
	for _, n := range res.Notes {
		details = append(details, cell(n))
	}
	return fmt.Sprintf("| %s | %s | %s | %s | %s |", res.Name, res.Status, version, res.Step, strings.Join(details, "<br>"))
}

// hubMarkdown writes the part of the summary about the hub formulas.
func (r *report) hubMarkdown(w io.Writer) {
	if r.Hub != nil {
		fmt.Fprintf(w, "\n### Hub formulas\n\n%s", r.Hub.Status)
		if r.Hub.PRURL != "" {
			fmt.Fprintf(w, ": %s", r.Hub.PRURL)
		}
		if r.Hub.Message != "" {
			fmt.Fprintf(w, ": %s", r.Hub.Message)
		}
		fmt.Fprintln(w)
		for _, b := range r.Hub.Bumps {
			fmt.Fprintf(w, "- %s: `%s` %s → %s\n", b.Repository, b.Formula, b.From, b.To)
		}
		for _, l := range r.Hub.Left {
			fmt.Fprintf(w, "- not moved: %s\n", l)
		}
	}
}

// cell makes s fit a cell of a Markdown table.
func cell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", `\|`), "\n", " ")
}

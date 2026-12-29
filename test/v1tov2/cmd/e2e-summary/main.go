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

// Command e2e-summary turns the `go test -json` output of the
// openeverest-v1-to-v2 e2e suite into a Markdown table, one row per scenario
// and assertion (test and subtest), with the first lines of each failure,
// for a GitHub job summary.
//
//	go test -json ... | tee results.json
//	go run ./test/v1tov2/cmd/e2e-summary -title "PR smoke" < results.json >> "$GITHUB_STEP_SUMMARY"
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// event is a line of `go test -json`.
//
//nolint:tagliatelle // test2json's names.
type event struct {
	Action  string  `json:"Action"`
	Test    string  `json:"Test"`
	Output  string  `json:"Output"`
	Elapsed float64 `json:"Elapsed"`
}

// test2json actions a test ends with.
const (
	actionPass = "pass"
	actionFail = "fail"
	actionSkip = "skip"
)

type result struct {
	name    string
	action  string
	elapsed float64
	output  []string
}

// maxFailureLines bounds the failure output shown per test.
const maxFailureLines = 12

func main() {
	title := flag.String("title", "openeverest-v1-to-v2 e2e", "heading of the summary")
	flag.Parse()
	if err := summarize(os.Stdin, os.Stdout, *title); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func summarize(in io.Reader, out io.Writer, title string) error {
	order, results, pkgOutput, err := parse(in)
	if err != nil {
		return err
	}
	render(out, title, order, results, pkgOutput)
	return nil
}

// parse reads test2json events: the tests in the order they started, their
// results, and the output of the package outside any test.
func parse(in io.Reader) ([]string, map[string]*result, []string, error) {
	var order []string
	results := make(map[string]*result)
	var pkgOutput []string
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		var ev event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			// Not test2json: build output, or a line the suite logged.
			continue
		}
		if ev.Test == "" {
			if ev.Action == "output" {
				pkgOutput = append(pkgOutput, ev.Output)
			}
			continue
		}
		r, ok := results[ev.Test]
		if !ok {
			r = &result{name: ev.Test}
			results[ev.Test] = r
			order = append(order, ev.Test)
		}
		switch ev.Action {
		case "output":
			if strings.TrimSpace(ev.Output) != "" && !strings.HasPrefix(strings.TrimSpace(ev.Output), "=== ") {
				r.output = append(r.output, strings.TrimRight(ev.Output, "\n"))
			}
		case actionPass, actionFail, actionSkip:
			r.action, r.elapsed = ev.Action, ev.Elapsed
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("read the test events: %w", err)
	}
	return order, results, pkgOutput, nil
}

func render(out io.Writer, title string, order []string, results map[string]*result, pkgOutput []string) {
	fmt.Fprintf(out, "### %s\n\n", title)
	if len(order) == 0 {
		fmt.Fprintln(out, "No test ran: the suite failed to set up. Its log:")
		fmt.Fprintln(out, "\n```")
		fmt.Fprint(out, tail(pkgOutput, 30))
		fmt.Fprintln(out, "```")
		return
	}
	fmt.Fprintln(out, "| Scenario | Assertion | Result | Time |")
	fmt.Fprintln(out, "|---|---|---|---|")
	var failed []*result
	for _, name := range order {
		r := results[name]
		scenario, assertion, _ := strings.Cut(name, "/")
		fmt.Fprintf(out, "| %s | %s | %s | %.0fs |\n", scenario, strings.ReplaceAll(assertion, "_", " "), icon(r.action), r.elapsed)
		if r.action == actionFail && len(r.output) > 0 {
			failed = append(failed, r)
		}
	}
	for _, r := range failed {
		fmt.Fprintf(out, "\n<details><summary>%s</summary>\n\n```\n%s\n```\n</details>\n", r.name, head(r.output, maxFailureLines))
	}
}

func icon(action string) string {
	switch action {
	case actionPass:
		return "✅ pass"
	case actionFail:
		return "❌ fail"
	case actionSkip:
		return "⏭️ skip"
	}
	return "⚠️ did not finish"
}

func head(lines []string, n int) string {
	if len(lines) > n {
		lines = append(lines[:n:n], fmt.Sprintf("… %d more lines in the job log", len(lines)-n))
	}
	return strings.Join(lines, "\n")
}

func tail(lines []string, n int) string {
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "")
}

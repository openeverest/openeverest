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

// Command migrate-consumers runs provider-sdk migrate, from this checkout, on
// the branch of each consumer consumers.yaml lists, a provider or an
// integration of the organization, against this checkout's modules. It fails
// a consumer when:
//
//   - migrate leaves something to fix by hand that consumers.yaml doesn't
//     expect for it;
//   - a second run of migrate changes anything, or reports something else;
//   - go build, compiling the tests or go vet fails anywhere migrate didn't
//     report as left to fix by hand.
//
// An expected item migrate no longer reports is only a warning: the consumer
// fixed it, and consumers.yaml should drop it.
//
// Run it from the provider-sdk module root, as make migrate-consumers does:
//
//	go run ./hack/migrate-consumers [-only repository[/dir],...] [-work dir]
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/provider-sdk/v2/internal/migrate"
)

// version is the version migrate requires the OpenEverest modules at. Every
// one of them is replaced by this checkout's, so it only has to be valid.
const version = "v2.0.0-local"

// modules returns the directories of this checkout's modules, by module
// path, that every consumer is built against.
func modules() map[string]string {
	return map[string]string{
		migrate.APIModule:            "api",
		migrate.StorageClassesModule: "backupstorageclasses",
		migrate.ClientModule:         "client",
		migrate.RuntimeModule:        "provider-runtime",
		migrate.SDKModule:            "provider-sdk",
	}
}

// List is the content of consumers.yaml.
type List struct {
	Consumers []Consumer `json:"consumers"`
}

// Consumer is a Go module of another repository to migrate.
type Consumer struct {
	// Repository is the GitHub repository, owner/name. It must be public.
	Repository string `json:"repository"`
	// Ref is the branch to check out; main when empty.
	Ref string `json:"ref,omitempty"`
	// Dir is the directory of the module in the repository; the root
	// when empty.
	Dir string `json:"dir,omitempty"`
	// FixByHand are the items migrate is expected to leave to fix by hand,
	// as Items formats them.
	FixByHand []string `json:"fixByHand,omitempty"`
}

// Name names the consumer: its repository, and the directory of a nested
// module.
func (c Consumer) Name() string {
	if c.Dir == "" || c.Dir == "." {
		return c.Repository
	}
	return c.Repository + "/" + c.Dir
}

func main() {
	listPath := flag.String("list", "hack/migrate-consumers/consumers.yaml", "consumers to migrate")
	work := flag.String("work", "", "directory to clone the consumers into; a temporary one, removed afterwards, when empty")
	only := flag.String("only", "", "comma-separated names of the consumers to migrate (repository, or repository/dir); all when empty")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	log := logger{w: os.Stdout, actions: os.Getenv("GITHUB_ACTIONS") == "true"}
	err := run(ctx, log, *listPath, *work, *only)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log logger, listPath, work, only string) error {
	selected, err := readList(listPath, only)
	if err != nil {
		return err
	}
	root, err := filepath.Abs("..")
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "provider-sdk", "go.mod")); err != nil {
		return fmt.Errorf("run it from the provider-sdk module of a checkout of OpenEverest: %w", err)
	}
	if work == "" {
		if work, err = os.MkdirTemp("", "migrate-consumers-"); err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(work) }()
	}
	// The consumers build with their own go.mod, never a workspace, as
	// in their own CI.
	if err := os.Setenv("GOWORK", "off"); err != nil {
		return err
	}

	var failed []string
	for i, c := range selected {
		log.groupf("%s", c.Name())
		dir := filepath.Join(work, fmt.Sprintf("%02d-%s", i, strings.ReplaceAll(c.Name(), "/", "-")))
		r := check(ctx, log, c, root, dir)
		log.endGroup()
		for _, w := range r.warnings {
			log.annotatef("warning", "%s: %s", c.Name(), w)
		}
		for _, e := range r.errors {
			log.annotatef("error", "%s: %s", c.Name(), e)
		}
		status := "ok  "
		if len(r.errors) > 0 {
			failed = append(failed, c.Name())
			status = "FAIL"
		}
		log.printf("%s %s\n", status, c.Name())
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d consumers failed: %s", len(failed), len(selected), strings.Join(failed, ", "))
	}
	return nil
}

// readList returns the consumers of the list in listPath that only names, or
// all of them when only is empty.
func readList(listPath, only string) ([]Consumer, error) {
	data, err := os.ReadFile(listPath) //nolint:gosec // the list named on the command line
	if err != nil {
		return nil, err
	}
	var list List
	if err := yaml.UnmarshalStrict(data, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", listPath, err)
	}
	var selected []Consumer
	for _, c := range list.Consumers {
		if only == "" || slices.Contains(strings.Split(only, ","), c.Name()) {
			selected = append(selected, c)
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no consumer of %s is named %q", listPath, only)
	}
	return selected, nil
}

// result is what is wrong with a consumer.
type result struct {
	errors   []string
	warnings []string
}

func (r *result) errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

// check clones c into dir, migrates it against the modules of the checkout
// in root, and builds it, compiles its tests and vets it.
func check(ctx context.Context, log logger, c Consumer, root, dir string) result {
	var r result
	mod, err := checkout(ctx, log, c, root, dir)
	if err != nil {
		r.errorf("%v", err)
		return r
	}
	first := migrateTwice(log, c, mod, &r)
	if first == nil {
		return r
	}
	// migrate runs go mod tidy unless something is left to fix by hand. Only
	// a Problem, a use of the old module, makes tidy require it again.
	if !first.Tidied && len(first.Problems) == 0 {
		if out, err := command(ctx, mod, "go", "mod", "tidy"); err != nil {
			r.errorf("go mod tidy: %v\n%s", err, out)
			return r
		}
	}
	reported := Positions(first)
	for _, step := range buildSteps() {
		out, err := command(ctx, mod, "go", step...)
		if err == nil {
			continue
		}
		log.printf("go %s fails:\n%s", step[0], out)
		pos := ErrorPositions(out, mod)
		if len(pos) == 0 {
			r.errorf("go %s fails: %v", step[0], err)
			continue
		}
		for _, p := range pos {
			if !reported[p] {
				r.errorf("go %s fails at %s, which migrate didn't report", step[0], p)
				// The next steps fail there too.
				reported[p] = true
			}
		}
	}
	return r
}

// buildSteps build the consumer, compile its tests and vet it. They must
// name every error, also in a package that has an error migrate expects:
// -gcflags=-e lifts the compiler's limit of ten errors a package, and go
// vet, which stops at the first, comes last, for its own checks. The tests
// are compiled, not run: -exec=true runs true instead of each test binary,
// so not even a TestMain runs.
func buildSteps() [][]string {
	const all = "./..."
	return [][]string{
		{"build", "-gcflags=-e", all},
		{"test", "-gcflags=-e", "-exec=true", all},
		{"vet", all},
	}
}

// checkout clones c into dir and replaces the OpenEverest modules with those
// of the checkout in root. It returns the directory of the module.
func checkout(ctx context.Context, log logger, c Consumer, root, dir string) (string, error) {
	ref := c.Ref
	if ref == "" {
		ref = "main"
	}
	url := "https://github.com/" + c.Repository + ".git"
	if out, err := command(ctx, ".", "git", "clone", "--quiet", "--depth=1", "--branch="+ref, url, dir); err != nil {
		return "", fmt.Errorf("cloning %s at %s: %w\n%s", url, ref, err, out)
	}
	if sha, err := command(ctx, dir, "git", "rev-parse", "HEAD"); err == nil {
		log.printf("%s at %s (%s)\n", c.Repository, ref, strings.TrimSpace(string(sha)))
	}
	mod := filepath.Join(dir, filepath.FromSlash(c.Dir))
	args := []string{"mod", "edit"}
	for path, d := range modules() {
		args = append(args, "-replace="+path+"="+filepath.Join(root, d))
	}
	if out, err := command(ctx, mod, "go", args...); err != nil {
		return "", fmt.Errorf("replacing the OpenEverest modules with this checkout's: %w\n%s", err, out)
	}
	return mod, nil
}

// migrateTwice migrates the module in mod, checks what it leaves to fix by
// hand against c, and checks that a second run has nothing to do. It
// returns the result of the first run, or nil when migrate fails.
func migrateTwice(log logger, c Consumer, mod string, r *result) *migrate.Result {
	opts := migrate.Options{Dir: mod, Version: version, Tidy: true, CheckDependencies: true, TypeCheck: true}
	first, err := migrate.Run(opts)
	if err != nil {
		r.errorf("migrate: %v", err)
		return nil
	}
	log.report(first)
	items := Items(first)
	unexpected, stale := Compare(items, c.FixByHand)
	for _, it := range unexpected {
		r.errorf("migrate leaves this to fix by hand, which consumers.yaml doesn't expect: %s", it)
	}
	for _, it := range stale {
		r.warnings = append(r.warnings, "consumers.yaml expects this to fix by hand, which migrate no longer reports; drop it: "+it)
	}

	second, err := migrate.Run(opts)
	if err != nil {
		r.errorf("migrate, run again: %v", err)
		return first
	}
	for _, ch := range second.Changes {
		r.errorf("migrate, run again, changed %s: it must have nothing left to do", ch.Path)
	}
	if again := Items(second); !slices.Equal(again, items) {
		r.errorf("migrate, run again, reports %q to fix by hand, not %q", again, items)
	}
	return first
}

// line is the line, and column, a position ends with.
var line = regexp.MustCompile(`(:\d+)+$`)

// Items returns what res leaves to fix by hand, as consumers.yaml lists it: the
// file and the message of each problem, without the line, so that an
// unrelated change to the file keeps it, and each dependency that still
// requires an old module. They are sorted, without duplicates.
func Items(res *migrate.Result) []string {
	items := make([]string, 0, len(res.Problems)+len(res.APIChanges)+len(res.Blockers))
	for _, p := range slices.Concat(res.Problems, res.APIChanges) {
		items = append(items, line.ReplaceAllString(p.Pos, "")+": "+p.Message)
	}
	for _, b := range res.Blockers {
		items = append(items, "dependency: "+b)
	}
	slices.Sort(items)
	return slices.Compact(items)
}

// Compare returns the items that aren't expected, and the expected items that
// aren't there.
func Compare(items, expected []string) ([]string, []string) {
	var unexpected, stale []string
	for _, it := range items {
		if !slices.Contains(expected, it) {
			unexpected = append(unexpected, it)
		}
	}
	for _, it := range expected {
		if !slices.Contains(items, it) {
			stale = append(stale, it)
		}
	}
	return unexpected, stale
}

// Positions returns the file:line of each problem res leaves to fix by hand.
func Positions(res *migrate.Result) map[string]bool {
	pos := map[string]bool{}
	for _, p := range slices.Concat(res.Problems, res.APIChanges) {
		pos[p.Pos] = true
	}
	return pos
}

// errorPosition is the position an error of the go command starts with, after
// vet's prefix.
var errorPosition = regexp.MustCompile(`(?m)^(?:vet: )?(\S+\.go):(\d+)(?::\d+)?: `)

// ErrorPositions returns the file:line, relative to the module root mod, of
// each error out, the output of go build, go test or go vet, reports.
func ErrorPositions(out []byte, mod string) []string {
	var pos []string
	for _, m := range errorPosition.FindAllSubmatch(out, -1) {
		file := string(m[1])
		if filepath.IsAbs(file) {
			if rel, err := filepath.Rel(mod, file); err == nil {
				file = rel
			}
		}
		p := filepath.ToSlash(filepath.Clean(file)) + ":" + string(m[2])
		if !slices.Contains(pos, p) {
			pos = append(pos, p)
		}
	}
	return pos
}

// command runs name with args in dir and returns its combined output.
func command(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // git and go, on the consumers of the list
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.Bytes(), err
}

// logger prints the log of a run. In GitHub Actions, the log folds groups
// and the run's summary shows annotations.
type logger struct {
	w       io.Writer
	actions bool
}

func (l logger) printf(format string, args ...any) {
	fmt.Fprintf(l.w, format, args...)
}

func (l logger) groupf(format string, args ...any) {
	if l.actions {
		l.printf("::group::"+format+"\n", args...)
	} else {
		l.printf("--- "+format+"\n", args...)
	}
}

func (l logger) endGroup() {
	if l.actions {
		l.printf("::endgroup::\n")
	}
}

// annotatef prints a message at level, error or warning.
func (l logger) annotatef(level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if l.actions {
		// An annotation is one line: workflow commands escape newlines.
		msg = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(msg)
		l.printf("::%s::%s\n", level, msg)
		return
	}
	l.printf("%s: %s\n", level, msg)
}

// report prints what migrate left to do.
func (l logger) report(res *migrate.Result) {
	l.printf("migrate: %d files changed, tidied: %t\n", len(res.Changes), res.Tidied)
	for _, w := range res.Warnings {
		l.printf("  warning: %s\n", w)
	}
	for _, p := range res.References {
		l.printf("  review by hand: %s\n", p)
	}
	for _, it := range Items(res) {
		l.printf("  fix by hand: %s\n", it)
	}
}

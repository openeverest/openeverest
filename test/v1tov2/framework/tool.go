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

package framework

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/netretry"
)

// BuildTool builds openeverest-v1-to-v2 from the repository into dir, the way
// `make build-v1-to-v2` does, and returns its path.
func BuildTool(ctx context.Context, repoRoot, dir string) (string, error) {
	out := filepath.Join(dir, "openeverest-v1-to-v2")
	Logf("building openeverest-v1-to-v2")
	cmd := exec.CommandContext(ctx, "make", "-C", repoRoot, "build-v1-to-v2", "LOCALBIN="+dir) //nolint:gosec // paths of the suite.
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("make build-v1-to-v2: %w: %s", err, stderr.String())
	}
	return out, nil
}

// Tool runs openeverest-v1-to-v2 against a cluster.
type Tool struct {
	// Path is the binary.
	Path string
	// Cluster is the cluster it upgrades.
	Cluster *Cluster
	// Workdir is its work directory, --workdir.
	Workdir string
	// Args are arguments of every run, e.g. --release. The suite runs the
	// tool as a user would, with the defaults, unless a scenario says
	// otherwise.
	Args []string
	// Env is the environment of every run, besides the suite's own.
	Env []string
	// Index is --index of the phases that take it; empty reads the live
	// Plugin Hub index.
	Index string
	// Charts is --charts of the phases that take it, the directory of the
	// provider charts to read; empty pulls them from their registry.
	Charts string
	// Timeout bounds a run; 0 means DefaultToolTimeout.
	Timeout time.Duration

	runs int
}

// DefaultToolTimeout bounds a run of the tool, so that a hung tool fails
// its test well before the job's timeout.
const DefaultToolTimeout = 20 * time.Minute

// indexPhases are the phases that choose the provider releases, and take
// --index and --charts: run, as it plans when prepare hasn't run.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var indexPhases = map[string]bool{"assess": true, "plan": true, "run": true}

// FaultEnv returns the environment variable that injects a fault into the
// tool's step engine: crash-after:<phase>/<step>, fail-before:<phase>/<step>
// or crash-mid:<phase>/<step>.
func FaultEnv(spec string) string {
	return "OPENEVEREST_V1TOV2_FAULT=" + spec
}

// Result is the outcome of a run of the tool.
type Result struct {
	Args     []string
	Stdout   string
	Stderr   string
	ExitCode int
}

// String describes the run, for failure messages.
func (r *Result) String() string {
	why := ""
	if w := r.Why(); w != "" {
		why = "\nwhy:\n" + w
	}
	return fmt.Sprintf("openeverest-v1-to-v2 %s: exit status %d%s\nstdout:\n%s\nstderr:\n%s",
		strings.Join(r.Args, " "), r.ExitCode, why, r.Stdout, r.Stderr,
	)
}

// Why returns, for a run that didn't succeed, what the tool said stopped
// it, ahead of its whole output: the blockers of the report, each after
// its database, and the last line of its standard error, as "precondition
// not met: ..." or "the upgrade is blocked (...)".
func (r *Result) Why() string {
	if r.ExitCode == 0 {
		return ""
	}
	var lines []string
	database := ""
	for line := range strings.SplitSeq(r.Stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Database "):
			database = strings.TrimSuffix(strings.TrimPrefix(line, "Database "), ":")
		case strings.HasPrefix(trimmed, "blocker "):
			lines = append(lines, "  "+database+": "+trimmed)
		}
	}
	errLines := strings.Split(strings.TrimSpace(r.Stderr), "\n")
	if last := strings.TrimSpace(errLines[len(errLines)-1]); last != "" {
		lines = append(lines, "  "+last)
	}
	return strings.Join(lines, "\n")
}

// Run runs a phase of the tool with args. It returns an error only when the
// tool couldn't run: its exit status is in the Result.
func (t *Tool) Run(ctx context.Context, args ...string) (*Result, error) {
	return t.RunEnv(ctx, nil, args...)
}

// RunEnv runs a phase of the tool with args and more environment variables,
// e.g. FaultEnv.
func (t *Tool) RunEnv(ctx context.Context, env []string, args ...string) (*Result, error) {
	phase := ""
	if len(args) > 0 {
		phase = args[0]
	}
	args = t.commandArgs(args)
	env = append(append(os.Environ(), t.Env...), env...)
	timeout := t.Timeout
	if timeout == 0 {
		timeout = DefaultToolTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	Logf("openeverest-v1-to-v2 %s", strings.Join(args, " "))
	cmd := exec.CommandContext(ctx, t.Path, args...) //nolint:gosec // the tool under test.
	cmd.Env = env
	// Keep stderr in the workdir as it comes, so that a run that hangs
	// leaves its log in the artifacts.
	t.runs++
	logPath := filepath.Join(t.Workdir, fmt.Sprintf("run-%02d-%s.stderr", t.runs, phase))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if f, err := os.Create(logPath); err == nil { //nolint:gosec // a path of the suite.
		defer f.Close() //nolint:errcheck // a log.
		cmd.Stderr = io.MultiWriter(&stderr, f)
	}
	err := cmd.Run()
	r := &Result{Args: args, Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: ExitCode(err)}
	if ctx.Err() != nil {
		return r, fmt.Errorf("openeverest-v1-to-v2 %s didn't finish in %s; its log: %s", phase, timeout, logPath)
	}
	if r.ExitCode < 0 {
		return r, fmt.Errorf("run openeverest-v1-to-v2: %w", err)
	}
	return r, nil
}

// commandArgs returns the arguments of a run of the tool with args, whose
// first is the phase: args, then --index and --charts when the phase takes
// them, the arguments of every run, and the cluster and work directory.
func (t *Tool) commandArgs(args []string) []string {
	out := slices.Clone(args)
	if len(args) > 0 && indexPhases[args[0]] {
		if t.Index != "" {
			out = append(out, "--index", t.Index)
		}
		if t.Charts != "" {
			out = append(out, "--charts", t.Charts)
		}
	}
	return append(append(out, t.Args...), "--context", t.Cluster.Context, "--workdir", t.Workdir)
}

// DecodeJSON decodes the tool's stdout into out.
func (r *Result) DecodeJSON(out any) error {
	if err := json.Unmarshal([]byte(r.Stdout), out); err != nil {
		return fmt.Errorf("decode the output of openeverest-v1-to-v2 %s: %w", strings.Join(r.Args, " "), err)
	}
	return nil
}

// everestctlSHA256 holds the SHA-256 of the v1 everestctl binaries the
// suite runs, by version and platform: v1 releases publish no checksums.
// Add a version here before the suite can install it.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var everestctlSHA256 = map[string]string{
	"1.17.1/linux-amd64":  "d7abce0d982e0ec2171c6513b32ab5b4ae1ff6a8b62efc07970fe3a21d66cd71",
	"1.17.1/linux-arm64":  "8762ff6e2cbac95b71621db5aec80a80e27484e187248a1b2daa77cd25ad2ee2",
	"1.17.1/darwin-amd64": "8c32765dd81cdbcc8a029b7449a6787e43c92be502546a65959214330ff65a28",
	"1.17.1/darwin-arm64": "9cd13a29d80d6c5525271ce4f821292a3c66e727ba969583069f678afe65b6a7",
	"1.18.0/linux-amd64":  "44810ead2066c4fbd06a10582d79caf65719538c8c3fe0861764e1d632c35521",
	"1.18.0/linux-arm64":  "ac89cbb99522260d5b65f1dfcc29a44a3f342c5df4ea50873e4dc5dfd37899d1",
	"1.18.0/darwin-amd64": "7fe07b296ae415d75b8e028170553fc6485bf860c4d5b726d73cc9a6569e1d10",
	"1.18.0/darwin-arm64": "8e3100030865b81a38c8727c054fdf3e9a97b8210400898ced71f0dbb9d740fa",
}

// Everestctl returns the path of the v1 everestctl of a release,
// downloading it into the user's cache directory once and checking it
// against everestctlSHA256.
func Everestctl(ctx context.Context, version string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	want, ok := everestctlSHA256[version+"/"+platform]
	if !ok {
		return "", fmt.Errorf("no checksum of everestctl %s for %s in the suite (everestctlSHA256)", version, platform)
	}
	dir := filepath.Join(cache, "openeverest-v1tov2-e2e")
	path := filepath.Join(dir, "everestctl-"+version)
	if raw, err := os.ReadFile(path); err == nil { //nolint:gosec // a path of the suite.
		if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) == want {
			return path, nil
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	url := fmt.Sprintf("https://github.com/openeverest/openeverest/releases/download/v%s/everestctl-%s", version, platform)
	if err := download(ctx, url, dir, path, want); err != nil {
		return "", fmt.Errorf("download everestctl %s for %s: %w", version, platform, err)
	}
	return path, nil
}

// download downloads url to path, through a temporary file in dir, and
// checks that its SHA-256 is want. It retries a download that fails on
// something that passes, such as GitHub's 504s.
func download(ctx context.Context, url, dir, path, want string) error {
	Logf("downloading %s", url)
	return netretry.Do(ctx, netretry.Default, func(ctx context.Context) error {
		return downloadOnce(ctx, url, dir, path, want)
	})
}

func downloadOnce(ctx context.Context, url, dir, path, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body.
	if err := netretry.CheckStatus(url, resp); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "everestctl-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone once renamed.
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, sum), resp.Body); err != nil {
		_ = tmp.Close()
		return err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != want {
		_ = tmp.Close()
		return fmt.Errorf("SHA-256 %s, want %s", got, want)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o750); err != nil { //nolint:gosec // an executable.
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return nil
}

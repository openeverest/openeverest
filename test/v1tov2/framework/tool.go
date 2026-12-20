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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// BuildTool builds everest-v1-to-v2 from the repository into dir, the way
// `make build-v1-to-v2` does, and returns its path.
func BuildTool(ctx context.Context, repoRoot, dir string) (string, error) {
	out := filepath.Join(dir, "everest-v1-to-v2")
	Logf("building everest-v1-to-v2")
	cmd := exec.CommandContext(ctx, "make", "-C", repoRoot, "build-v1-to-v2", "LOCALBIN="+dir) //nolint:gosec // paths of the suite.
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("make build-v1-to-v2: %w: %s", err, stderr.String())
	}
	return out, nil
}

// Tool runs everest-v1-to-v2 against a cluster.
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
}

// FaultEnv returns the environment variable that injects a fault into the
// tool's step engine: crash-after:<phase>/<step>, fail-before:<phase>/<step>
// or crash-mid:<phase>/<step>.
func FaultEnv(spec string) string {
	return "EVEREST_V1TOV2_FAULT=" + spec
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
	return fmt.Sprintf("everest-v1-to-v2 %s: exit status %d\nstdout:\n%s\nstderr:\n%s",
		strings.Join(r.Args, " "), r.ExitCode, r.Stdout, r.Stderr,
	)
}

// Run runs a phase of the tool with args. It returns an error only when the
// tool couldn't run: its exit status is in the Result.
func (t *Tool) Run(ctx context.Context, args ...string) (*Result, error) {
	return t.RunEnv(ctx, nil, args...)
}

// RunEnv runs a phase of the tool with args and more environment variables,
// e.g. FaultEnv.
func (t *Tool) RunEnv(ctx context.Context, env []string, args ...string) (*Result, error) {
	args = append(append(args, t.Args...), "--context", t.Cluster.Context, "--workdir", t.Workdir)
	env = append(append(os.Environ(), t.Env...), env...)
	Logf("everest-v1-to-v2 %s", strings.Join(args, " "))
	cmd := exec.CommandContext(ctx, t.Path, args...) //nolint:gosec // the tool under test.
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	r := &Result{Args: args, Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: ExitCode(err)}
	if r.ExitCode < 0 {
		return r, fmt.Errorf("run everest-v1-to-v2: %w", err)
	}
	return r, nil
}

// DecodeJSON decodes the tool's stdout into out.
func (r *Result) DecodeJSON(out any) error {
	if err := json.Unmarshal([]byte(r.Stdout), out); err != nil {
		return fmt.Errorf("decode the output of everest-v1-to-v2 %s: %w", strings.Join(r.Args, " "), err)
	}
	return nil
}

// Everestctl returns the path of the v1 everestctl of a release,
// downloading it into the user's cache directory once.
func Everestctl(ctx context.Context, version string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	dir := filepath.Join(cache, "openeverest-v1tov2-e2e")
	path := filepath.Join(dir, "everestctl-"+version)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	url := fmt.Sprintf("https://github.com/openeverest/openeverest/releases/download/v%s/everestctl-%s-%s",
		version, runtime.GOOS, runtime.GOARCH,
	)
	Logf("downloading %s", url)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("download everestctl: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download everestctl: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body.
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", url, resp.Status)
	}
	tmp, err := os.CreateTemp(dir, "everestctl-*")
	if err != nil {
		return "", fmt.Errorf("download everestctl: %w", err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone once renamed.
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("download everestctl: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("download everestctl: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o750); err != nil { //nolint:gosec // an executable.
		return "", fmt.Errorf("download everestctl: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("download everestctl: %w", err)
	}
	return path, nil
}

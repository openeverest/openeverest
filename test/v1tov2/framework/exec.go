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
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Logf logs a line of the suite's progress, with the time.
func Logf(format string, args ...any) {
	log.Printf(format, args...)
}

// Run runs a command and returns its stdout. The error carries its stderr.
func Run(ctx context.Context, name string, args ...string) (string, error) {
	return RunStdin(ctx, nil, name, args...)
}

// RunStdin runs a command with stdin and returns its stdout. The error
// carries its stderr.
func RunStdin(ctx context.Context, stdin io.Reader, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // running tools is the suite's job.
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%s %s: %w: %s",
			name, strings.Join(redact(args), " "), err, strings.TrimSpace(stderr.String()),
		)
	}
	return stdout.String(), nil
}

// ExitCode returns the exit status of the command an error of Run comes
// from, 0 for no error and -1 when the command didn't run to its end.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode()
	}
	return -1
}

// redact hides the values of password-like arguments in errors.
func redact(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		k, _, isEnv := strings.Cut(a, "=")
		switch {
		case i > 0 && (args[i-1] == "-p" || args[i-1] == "--password"):
			out[i] = "<redacted>"
		case isEnv && (strings.Contains(k, "PWD") || strings.Contains(k, "PASSWORD") ||
			strings.HasSuffix(k, "Password") || strings.HasSuffix(k, "password")):
			out[i] = k + "=<redacted>"
		default:
			out[i] = a
		}
	}
	return out
}

// Warnf logs a warning that must not go unseen: on GitHub Actions also as
// a workflow annotation, and as a line of the job summary.
func Warnf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	Logf("WARNING: %s", msg)
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		return
	}
	fmt.Fprintf(os.Stdout, "\n::warning title=openeverest-v1-to-v2 e2e::%s\n", msg)
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the runner's file.
		if err != nil {
			Logf("write the job summary: %v", err)
			return
		}
		defer f.Close() //nolint:errcheck // a summary line.
		fmt.Fprintf(f, "> [!WARNING]\n> %s\n\n", msg)
	}
}

// permanentError is an error Eventually doesn't retry.
type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

// Permanent wraps err so that Eventually returns it at once.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// Eventually calls fn every interval until it returns nil, and returns
// fn's last error once timeout has passed or ctx is done, or at once when
// fn returns a Permanent error.
func Eventually(ctx context.Context, timeout, interval time.Duration, what string, fn func() error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	lastLog := start
	for {
		err := fn()
		if err == nil {
			return nil
		}
		if p := (permanentError{}); errors.As(err, &p) {
			return fmt.Errorf("%s: %w", what, p.error)
		}
		if time.Since(lastLog) > time.Minute {
			Logf("waiting for %s (%s): %v", what, time.Since(start).Round(time.Second), err)
			lastLog = time.Now()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: not done after %s: %w", what, time.Since(start).Round(time.Second), err)
		case <-time.After(interval):
		}
	}
}

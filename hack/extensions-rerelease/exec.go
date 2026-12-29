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
	"io"
	"os"
	"os/exec"
	"strings"
)

// shell runs the commands of one repository, and writes what they print to
// its log.
type shell struct {
	log io.Writer
	env []string
}

// run runs name with args in dir, and returns its standard output.
func (s *shell) run(ctx context.Context, dir, name string, args ...string) (string, error) {
	fmt.Fprintf(s.log, "$ %s %s\n", name, strings.Join(args, " "))
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // the commands of repos.yaml and of the pipeline
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), s.env...)
	var out bytes.Buffer
	cmd.Stdout = io.MultiWriter(&out, s.log)
	cmd.Stderr = s.log
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out.String(), nil
}

// sh runs a command line with sh -c in dir.
func (s *shell) sh(ctx context.Context, dir, command string) error {
	_, err := s.run(ctx, dir, "sh", "-c", command)
	return err
}

// forge is what the run asks of GitHub.
type forge interface {
	// release returns the URL of the published release tag of repo, or ""
	// while there is none.
	release(ctx context.Context, repo, tag string) (string, error)
	// dispatch runs the workflow of repo on ref with inputs.
	dispatch(ctx context.Context, repo, workflow, ref string, inputs map[string]string) error
	// pullRequest opens a draft pull request of head into base in repo, or
	// finds the one open already, and returns its URL.
	pullRequest(ctx context.Context, repo string, pr pullRequest) (string, error)
}

type pullRequest struct {
	head, base, title, body string
}

// ghForge talks to GitHub with the gh command, as the token in GH_TOKEN.
type ghForge struct {
	owner string
}

func (g ghForge) gh(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...) //nolint:gosec // gh, with arguments of the pipeline
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (g ghForge) release(ctx context.Context, repo, tag string) (string, error) {
	out, err := g.gh(ctx, "", "api", fmt.Sprintf("repos/%s/%s/releases/tags/%s", g.owner, repo, tag))
	if err != nil {
		if strings.Contains(err.Error(), "HTTP 404") {
			return "", nil
		}
		return "", err
	}
	var rel struct {
		Draft   bool   `json:"draft"`
		HTMLURL string `json:"html_url"` //nolint:tagliatelle // GitHub's name
	}
	if err := json.Unmarshal([]byte(out), &rel); err != nil {
		return "", fmt.Errorf("reading the release %s of %s: %w", tag, repo, err)
	}
	if rel.Draft {
		return "", nil
	}
	return rel.HTMLURL, nil
}

func (g ghForge) dispatch(ctx context.Context, repo, workflow, ref string, inputs map[string]string) error {
	args := make([]string, 0, 7+2*len(inputs))
	args = append(args, "workflow", "run", workflow, "--repo", g.owner+"/"+repo, "--ref", ref)
	for k, v := range inputs {
		args = append(args, "-f", k+"="+v)
	}
	_, err := g.gh(ctx, "", args...)
	return err
}

func (g ghForge) pullRequest(ctx context.Context, repo string, pr pullRequest) (string, error) {
	full := g.owner + "/" + repo
	out, err := g.gh(ctx, "", "pr", "list", "--repo", full, "--head", pr.head, "--state", "open", "--json", "url", "--jq", ".[0].url // empty")
	if err != nil {
		return "", err
	}
	if url := strings.TrimSpace(out); url != "" {
		_, err := g.gh(ctx, pr.body, "pr", "edit", url, "--title", pr.title, "--body-file", "-")
		return url, err
	}
	out, err = g.gh(ctx, pr.body, "pr", "create", "--repo", full, "--draft", "--base", pr.base, "--head", pr.head, "--title", pr.title, "--body-file", "-")
	if err != nil {
		return "", err
	}
	url := strings.TrimSpace(out)
	if url == "" {
		return "", errors.New("gh pr create printed no URL")
	}
	return url, nil
}

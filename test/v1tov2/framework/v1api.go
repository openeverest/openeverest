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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// V1API is a client of the v1 HTTP API, the one v1's UI uses. It reaches
// the server through a port-forward: the Kubernetes API server's service
// proxy drops the Authorization header the API needs.
type V1API struct {
	base    string
	token   string
	forward *exec.Cmd
}

// ErrConflict is returned when the object to create already exists.
var ErrConflict = errors.New("already exists")

var forwardingRe = regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+)`)

// LoginV1 logs in to the v1 API as user. Close the client when done.
func LoginV1(ctx context.Context, c *Cluster, user, password string) (*V1API, error) {
	cmd := exec.CommandContext(ctx, "kubectl", "--context", c.Context, //nolint:gosec // the suite's cluster.
		"-n", SystemNamespace, "port-forward", "svc/everest", ":8080",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("port-forward to the v1 API: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("port-forward to the v1 API: %w", err)
	}
	a := &V1API{forward: cmd}
	port := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if m := forwardingRe.FindStringSubmatch(sc.Text()); m != nil {
				port <- m[1]
			}
		}
		close(port)
	}()
	select {
	case p, ok := <-port:
		if !ok {
			a.Close()
			return nil, errors.New("port-forward to the v1 API exited")
		}
		a.base = "http://127.0.0.1:" + p
	case <-time.After(30 * time.Second):
		a.Close()
		return nil, errors.New("port-forward to the v1 API: no port after 30s")
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := a.Do(ctx, http.MethodPost, "/v1/session",
		map[string]string{"username": user, "password": password}, &out,
	); err != nil {
		a.Close()
		return nil, fmt.Errorf("log in to v1 as %s: %w", user, err)
	}
	a.token = out.Token
	return a, nil
}

// Close stops the port-forward.
func (a *V1API) Close() {
	if a.forward != nil && a.forward.Process != nil {
		_ = a.forward.Process.Kill()
		_ = a.forward.Wait()
	}
}

// Do sends a request to the v1 API and decodes its response into out,
// when out isn't nil.
func (a *V1API) Do(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode the request: %w", err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, r)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body.
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s %s: read the response: %w", method, path, err)
	}
	switch {
	// v1 answers 409, 400 or 500 for an object that already exists,
	// depending on the kind.
	case resp.StatusCode == http.StatusConflict,
		resp.StatusCode >= http.StatusBadRequest && strings.Contains(string(raw), "already exists"):
		return fmt.Errorf("%s %s: %w: %s", method, path, ErrConflict, raw)
	case resp.StatusCode >= http.StatusBadRequest:
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, raw)
	case out == nil:
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode the response of %s %s: %w", method, path, err)
	}
	return nil
}

// Get sends a GET to the v1 API and returns the status code of the
// answer, and decodes a 200's body into out when out isn't nil. An error
// is one of the request, not an answer of the API.
func (a *V1API) Get(ctx context.Context, path string, out any) (int, error) {
	return GetJSON(ctx, a.base+path, a.token, out)
}

// GetJSON sends a GET to url with the bearer token and returns the status
// code of the answer, and decodes a 200's body into out when out isn't
// nil. An error is one of the request, not an answer of the API.
func GetJSON(ctx context.Context, url, token string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("GET %s: %w", url, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("GET %s: %w", url, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body.
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, fmt.Errorf("GET %s: read the response: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK || out == nil {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return 0, fmt.Errorf("decode the response of GET %s: %w", url, err)
	}
	return resp.StatusCode, nil
}

// Create posts an object to the v1 API, and does nothing when it already
// exists, which happens on a reused cluster. It says so in the log: an
// object a changed profile would create differently stays as it was. Run
// on a fresh cluster when the profile changes.
func (a *V1API) Create(ctx context.Context, path string, body any) error {
	err := a.Do(ctx, http.MethodPost, path, body, nil)
	if errors.Is(err, ErrConflict) {
		Logf("POST %s: already exists, kept as it is", path)
		return nil
	}
	return err
}

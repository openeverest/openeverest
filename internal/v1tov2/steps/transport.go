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

package steps

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/rest"
)

// Transport wraps the transport of every request the tool makes to the API
// server, through controller-runtime's client and the Helm SDK alike. It
// logs each request to the debug log, never with its body, and counts the
// mutating requests of the current step, which is what crash-mid faults
// crash after.
type Transport struct {
	faults Faults
	log    *DebugLog
	// exit and stderr are os.Exit and os.Stderr but in tests.
	exit   func(int)
	stderr io.Writer

	mu    sync.Mutex
	step  string
	count int
}

// NewTransport returns a transport that logs to log, which may be nil, and
// injects the crash-mid faults of faults.
func NewTransport(faults Faults, log *DebugLog, exit func(int), stderr io.Writer) *Transport {
	return &Transport{faults: faults, log: log, exit: exit, stderr: stderr}
}

// Wrap returns a copy of cfg whose requests go through t.
func (t *Transport) Wrap(cfg *rest.Config) *rest.Config {
	cfg = rest.CopyConfig(cfg)
	inner := cfg.WrapTransport
	cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		if inner != nil {
			rt = inner(rt)
		}
		return &roundTripper{t: t, next: rt}
	}
	return cfg
}

// SetStep sets the full ID of the step running, "" between steps, and
// resets the count of mutating requests.
func (t *Transport) SetStep(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.step, t.count = id, 0
}

// Mutations returns the number of mutating requests of the current step.
func (t *Transport) Mutations() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.count
}

type roundTripper struct {
	t    *Transport
	next http.RoundTripper
}

func (r *roundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := r.next.RoundTrip(req)
	var status string
	if err != nil {
		status = "error: " + err.Error()
	} else {
		status = strconv.Itoa(resp.StatusCode)
	}
	r.t.log.Printf("%s %s %s %s", req.Method, req.URL.Path, status, time.Since(start).Round(time.Millisecond))
	if err == nil && resp.StatusCode < 400 && counts(req) {
		r.t.mutated(req)
	}
	return resp, err //nolint:wrapcheck // a transport returns its transport's errors as they are.
}

func (t *Transport) mutated(req *http.Request) {
	t.mu.Lock()
	if t.step == "" {
		t.mu.Unlock()
		return
	}
	t.count++
	step, n := t.step, t.count
	t.mu.Unlock()
	if want := t.faults.CrashMid(step); want > 0 && n == want {
		msg := fmt.Sprintf("fault injection: crash in %s after mutating request %d (%s %s)", step, n, req.Method, req.URL.Path)
		t.log.Printf("%s", msg)
		_ = t.log.Close()
		fmt.Fprintln(t.stderr, msg)
		t.exit(ExitCrash)
	}
}

// counts reports whether req is a mutating request a step made. The
// tool's own bookkeeping, the Lease and the progress record, doesn't
// count, nor do dry runs.
func counts(req *http.Request) bool {
	switch req.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return false
	}
	if req.URL.Query().Get("dryRun") != "" {
		return false
	}
	p := req.URL.Path
	// The record is created before the first step runs, so a step only
	// ever updates it.
	return !strings.Contains(p, "/apis/coordination.k8s.io/") &&
		!strings.HasSuffix(p, "/configmaps/everest-v1-to-v2-progress")
}

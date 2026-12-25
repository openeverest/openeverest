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

// Package pmm asks a PMM server its version, as v1 does, to tell PMM 2 from
// PMM 3. v1 1.17 and 1.18 neither record the version in the
// MonitoringConfig's status nor set the databases' PMM clients up after it,
// so assess asks the server.
package pmm

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// Timeout bounds a request: a server that doesn't answer in time is
	// one assess warns about, and assess must not hang on it.
	Timeout = 10 * time.Second
	// maxResponse bounds what is read of an answer, which is a few hundred
	// bytes.
	maxResponse = 1 << 20
)

// Server is a PMM server, as a v1 MonitoringConfig describes it.
type Server struct {
	// URL is spec.pmm.url.
	URL string
	// APIKey is the apiKey of the MonitoringConfig's credentials Secret: a
	// PMM 2 API key or a PMM 3 service account token.
	APIKey string
	// VerifyTLS is spec.verifyTLS: whether to verify the server's
	// certificate.
	VerifyTLS bool
	// Address, when set, is the host:port to connect to instead of the
	// URL's, without a proxy: the local end of a port-forward to a server
	// inside the cluster. The request, and the verification of the
	// server's certificate, still name the URL's host.
	Address string
}

// ErrNoAPIKey is the error of Version for a Server without an API key.
var ErrNoAPIKey = errors.New("no API key")

// ErrNoAnswer marks the errors of Version that got no answer from the
// server: the connection failed, or broke before an answer, as through a
// proxy or a port-forward that can't reach the server. A wrong answer, a
// certificate the tool can't verify or a redirect it won't follow is not
// one.
var ErrNoAnswer = errors.New("no answer")

// noAnswerError is an error of a request that got no answer.
type noAnswerError struct{ err error }

func (e noAnswerError) Error() string        { return e.err.Error() }
func (e noAnswerError) Unwrap() error        { return e.err }
func (e noAnswerError) Is(target error) bool { return target == ErrNoAnswer }

// Version asks s its version, e.g. 3.4.1: GET <url>/v1/version, with the
// API key as a bearer token, as v1 does. It only reads. It honours the
// proxy environment variables (HTTPS_PROXY, HTTP_PROXY, NO_PROXY), and
// gives up after Timeout. With s.Address, it connects there instead. Its
// errors say whether it connected directly or through a proxy, and which.
func Version(ctx context.Context, s Server) (string, error) {
	c := newClient(s)
	defer c.CloseIdleConnections()
	return version(ctx, c, s)
}

// Redact returns rawURL without the password it may hold, as reports may
// show it.
func Redact(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.User == nil {
		return rawURL
	}
	return u.Redacted()
}

func newClient(s Server) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // the standard library's
	transport.Proxy = http.ProxyFromEnvironment
	transport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS12,
		// v1 skips verification when the MonitoringConfig says so.
		InsecureSkipVerify: !s.VerifyTLS, //nolint:gosec // as the v1 MonitoringConfig is set up
	}
	c := &http.Client{Timeout: Timeout, Transport: transport}
	if s.Address != "" {
		transport.Proxy = nil
		dialer := &net.Dialer{Timeout: Timeout}
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, s.Address)
		}
		// Every connection goes to Address, whatever a redirect names.
		c.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
			return fmt.Errorf("the server redirects to %s, %w; set the MonitoringConfig's URL to it",
				req.URL.Redacted(), errRedirect,
			)
		}
	}
	return c
}

const (
	// maxDials bounds the addresses a request's errors show.
	maxDials = 4
	// directly is the route of a request without a proxy.
	directly = "directly"
)

// dials are the addresses a request connected to, or tried to.
type dials struct {
	mu    sync.Mutex
	addrs []string
}

// String is " to <address>[, <address>…]", or "" with none.
func (d *dials) String() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.addrs) == 0 {
		return ""
	}
	return " to " + strings.Join(d.addrs, ", ")
}

func (d *dials) add(addr string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.addrs) < maxDials && !slices.Contains(d.addrs, addr) {
		d.addrs = append(d.addrs, addr)
	}
}

// errRedirect is the error of a redirect the tool doesn't follow.
var errRedirect = errors.New("which the tool can't follow through a port-forward")

// route says how client sends req: directly, or through which proxy, its
// password redacted.
func route(client *http.Client, req *http.Request) string {
	t, ok := client.Transport.(*http.Transport)
	if !ok || t.Proxy == nil {
		return directly
	}
	switch proxy, err := t.Proxy(req); {
	case err != nil:
		// The error would show the proxy's URL, password included.
		return "through a proxy whose URL in the environment is wrong"
	case proxy == nil:
		return directly
	default:
		return "through proxy " + proxy.Redacted()
	}
}

func version(ctx context.Context, client *http.Client, s Server) (string, error) {
	if s.APIKey == "" {
		return "", ErrNoAPIKey
	}
	target := strings.TrimRight(s.URL, "/") + "/v1/version"
	shown := Redact(target)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", shown, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.APIKey)
	var dialed dials
	if s.Address == "" {
		r := route(client, req)
		if r == directly {
			// Say where the name led, which may not be where the URL
			// means: a VPN's DNS may resolve a cluster's names too.
			req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				ConnectStart: func(_, addr string) { dialed.add(addr) },
			}))
		}
		shown += ", " + r
	}
	resp, err := client.Do(req)
	shown += dialed.String()
	if err != nil {
		// The URL is in shown already, with its password redacted.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		if _, unverified := errors.AsType[*tls.CertificateVerificationError](err); !unverified && !errors.Is(err, errRedirect) {
			err = noAnswerError{err}
		}
		return "", fmt.Errorf("GET %s: %w", shown, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", shown, err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", shown, resp.Status)
	}
	var answer struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("GET %s: read the answer: %w", shown, err)
	}
	if answer.Version == "" {
		return "", fmt.Errorf("GET %s: the answer has no version", shown)
	}
	return answer.Version, nil
}

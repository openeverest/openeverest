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
	"net/url"
	"strings"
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

// Version asks s its version, e.g. 3.4.1: GET <url>/v1/version, with the
// API key as a bearer token, as v1 does. It only reads. It honours the
// proxy environment variables (HTTPS_PROXY, HTTP_PROXY, NO_PROXY), and
// gives up after Timeout. With s.Address, it connects there instead.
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
			return fmt.Errorf("the server redirects to %s, which the tool can't follow through a port-forward; "+
				"set the MonitoringConfig's URL to it", req.URL.Redacted(),
			)
		}
	}
	return c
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
	resp, err := client.Do(req)
	if err != nil {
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

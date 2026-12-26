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

package pmm

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const apiKey = "glsa_0123"

// pmmServer answers GET /v1/version as a PMM server of version does, to the
// API key only, and records the requests it gets.
type pmmServer struct {
	version string
	mu      sync.Mutex
	methods []string
}

func (s *pmmServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.methods = append(s.methods, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	switch {
	case r.Header.Get("Authorization") != "Bearer "+apiKey:
		http.Error(w, `{"code":16,"message":"Unauthorized"}`, http.StatusUnauthorized)
	case r.Method != http.MethodGet || r.URL.Path != "/v1/version":
		http.NotFound(w, r)
	default:
		_, _ = w.Write([]byte(`{"version":"` + s.version + `","server":{"version":"` + s.version + `"},"managed":{}}`))
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()

	pmm2 := &pmmServer{version: "2.44.1"}
	pmm3 := &pmmServer{version: "3.4.1"}
	plain := httptest.NewServer(pmm2)
	t.Cleanup(plain.Close)
	tlsServer := httptest.NewTLSServer(pmm3)
	t.Cleanup(tlsServer.Close)
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	t.Cleanup(empty.Close)
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) }))
	t.Cleanup(html.Close)

	testCases := []struct {
		name    string
		server  Server
		want    string
		wantErr string
	}{
		{name: "PMM 2", server: Server{URL: plain.URL, APIKey: apiKey, VerifyTLS: true}, want: "2.44.1"},
		{name: "a URL with a trailing slash", server: Server{URL: plain.URL + "/", APIKey: apiKey}, want: "2.44.1"},
		{name: "PMM 3, without verifying TLS as the MonitoringConfig says", server: Server{URL: tlsServer.URL, APIKey: apiKey}, want: "3.4.1"},
		{
			name:    "PMM 3, verifying TLS",
			server:  Server{URL: tlsServer.URL, APIKey: apiKey, VerifyTLS: true},
			wantErr: "certificate",
		},
		{name: "a wrong API key", server: Server{URL: plain.URL, APIKey: "nope"}, wantErr: "401 Unauthorized"},
		{name: "no API key", server: Server{URL: plain.URL}, wantErr: ErrNoAPIKey.Error()},
		{name: "no version", server: Server{URL: empty.URL, APIKey: apiKey}, wantErr: "the answer has no version"},
		{name: "not JSON", server: Server{URL: html.URL, APIKey: apiKey}, wantErr: "read the answer"},
		{name: "a bad URL", server: Server{URL: "://", APIKey: apiKey}, wantErr: "missing protocol scheme"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Version(t.Context(), tc.server)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.NotContains(t, err.Error(), apiKey, "errors don't show the API key")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("through a port-forward", func(t *testing.T) {
		t.Parallel()
		// The URL names a Service of the cluster, which doesn't resolve
		// here; Address is the local end of the port-forward.
		got, err := Version(t.Context(), Server{
			URL: "https://monitoring-service.pmm.svc.cluster.local", APIKey: apiKey, VerifyTLS: true,
			Address: strings.TrimPrefix(tlsServer.URL, "https://"),
		})
		// The test server's certificate names 127.0.0.1 and example.com,
		// not the Service: verification still names the URL's host.
		require.ErrorContains(t, err, "monitoring-service.pmm.svc.cluster.local")
		assert.Empty(t, got)

		got, err = Version(t.Context(), Server{
			URL: "https://monitoring-service.pmm.svc.cluster.local", APIKey: apiKey,
			Address: strings.TrimPrefix(tlsServer.URL, "https://"),
		})
		require.NoError(t, err)
		assert.Equal(t, "3.4.1", got)
	})

	t.Run("reads only", func(t *testing.T) {
		t.Parallel()
		s := &pmmServer{version: "3.4.1"}
		srv := httptest.NewServer(s)
		t.Cleanup(srv.Close)
		_, err := Version(t.Context(), Server{URL: srv.URL, APIKey: apiKey})
		require.NoError(t, err)
		s.mu.Lock()
		defer s.mu.Unlock()
		assert.Equal(t, []string{"GET /v1/version"}, s.methods)
	})
}

func TestVersionGivesUp(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })

	// A short timeout of the client stands in for Timeout.
	client := newClient(Server{VerifyTLS: true})
	client.Timeout = 50 * time.Millisecond
	start := time.Now()
	_, err := version(t.Context(), client, Server{URL: srv.URL, APIKey: apiKey})
	require.Error(t, err)
	assert.Less(t, time.Since(start), 5*time.Second)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = Version(ctx, Server{URL: srv.URL, APIKey: apiKey})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestNewClient(t *testing.T) {
	t.Parallel()

	forwarded := newClient(Server{Address: "127.0.0.1:1"})
	tr, ok := forwarded.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Nil(t, tr.Proxy, "a port-forward is reached directly")
	for _, verify := range []bool{true, false} {
		c := newClient(Server{VerifyTLS: verify})
		assert.Equal(t, Timeout, c.Timeout)
		tr, ok := c.Transport.(*http.Transport)
		require.True(t, ok)
		assert.Equal(t, reflect.ValueOf(http.ProxyFromEnvironment).Pointer(), reflect.ValueOf(tr.Proxy).Pointer(),
			"honours HTTPS_PROXY, HTTP_PROXY and NO_PROXY",
		)
		assert.Equal(t, !verify, tr.TLSClientConfig.InsecureSkipVerify)
	}
	assert.LessOrEqual(t, Timeout, 10*time.Second, "a short timeout")
}

func TestVersionShowsNoSecret(t *testing.T) {
	t.Parallel()

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The API key is right, and the server fails all the same.
		assert.Equal(t, "Bearer "+apiKey, r.Header.Get("Authorization"))
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)

	_, err := Version(t.Context(), Server{URL: failing.URL, APIKey: apiKey})
	require.ErrorContains(t, err, "500 Internal Server Error")
	assert.NotContains(t, err.Error(), apiKey)

	withPassword := strings.Replace(failing.URL, "http://", "http://admin:s3cret@", 1)
	_, err = Version(t.Context(), Server{URL: withPassword, APIKey: apiKey})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "s3cret", "the URL's password is redacted")
	assert.Contains(t, err.Error(), "admin:xxxxx@")

	assert.Equal(t, "https://pmm.example.com", Redact("https://pmm.example.com"))
	assert.Equal(t, "https://admin:xxxxx@pmm.example.com", Redact("https://admin:pw@pmm.example.com"))
	assert.Equal(t, "::", Redact("::"))
}

func TestVersionReadsAMiBAtMost(t *testing.T) {
	t.Parallel()

	huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"3.4.1","padding":"` + strings.Repeat("x", 2*maxResponse) + `"}`))
	}))
	t.Cleanup(huge.Close)

	_, err := Version(t.Context(), Server{URL: huge.URL, APIKey: apiKey})
	require.ErrorContains(t, err, "read the answer")
}

func TestVersionDoesntFollowRedirectsThroughAPortForward(t *testing.T) {
	t.Parallel()

	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://monitoring-service.pmm.svc.cluster.local/v1/version", http.StatusMovedPermanently)
	}))
	t.Cleanup(redirecting.Close)

	_, err := Version(t.Context(), Server{
		URL: "http://monitoring-service.pmm.svc.cluster.local", APIKey: apiKey,
		Address: strings.TrimPrefix(redirecting.URL, "http://"),
	})
	require.ErrorContains(t, err, "the server redirects to https://monitoring-service.pmm.svc.cluster.local/v1/version, "+
		"which the tool can't follow through a port-forward",
	)
}

// hangUp listens for connections and closes each on its request, as a
// proxy that can't reach the server does. It returns the address.
func hangUp(t *testing.T) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			// Hang up on the request, read whole: a close with unread
			// data would be a reset, not EOF.
			_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			_, _ = io.Copy(io.Discard, conn)
			_ = conn.Close()
		}
	}()
	return l.Addr().String()
}

// TestVersionSaysHowItConnects says, when the server doesn't answer,
// whether the request went directly or through a proxy, and which, and
// marks the errors that got no answer.
func TestVersionSaysHowItConnects(t *testing.T) {
	t.Parallel()

	down := hangUp(t)
	s := Server{URL: "http://monitoring-service.pmm.svc.cluster.local", APIKey: apiKey}

	// Directly: the name doesn't resolve here, or the connection fails.
	direct := newClient(s)
	direct.Transport.(*http.Transport).Proxy = nil //nolint:forcetypeassert // newClient's
	_, err := version(t.Context(), direct, Server{URL: "http://" + down, APIKey: apiKey})
	require.EqualError(t, err, "GET http://"+down+"/v1/version, directly to "+down+": EOF")
	require.ErrorIs(t, err, ErrNoAnswer)

	// Through a proxy that can't reach the server, its password redacted.
	proxied := newClient(s)
	proxyURL := &url.URL{Scheme: "http", User: url.UserPassword("user", "s3cret"), Host: down}
	proxied.Transport.(*http.Transport).Proxy = http.ProxyURL(proxyURL) //nolint:forcetypeassert // newClient's
	_, err = version(t.Context(), proxied, s)
	require.EqualError(t, err, "GET http://monitoring-service.pmm.svc.cluster.local/v1/version, through proxy http://user:xxxxx@"+down+": EOF")
	require.ErrorIs(t, err, ErrNoAnswer)
	assert.NotContains(t, err.Error(), "s3cret")

	// A proxy the environment sets wrong: its URL isn't shown.
	wrong := newClient(s)
	wrong.Transport.(*http.Transport).Proxy = func(*http.Request) (*url.URL, error) { //nolint:forcetypeassert // newClient's
		return nil, errors.New(`invalid proxy address "http://user:s3cret@%zz"`)
	}
	_, err = version(t.Context(), wrong, s)
	require.ErrorContains(t, err, "GET http://monitoring-service.pmm.svc.cluster.local/v1/version, through a proxy whose URL in the environment is wrong: ")

	// Through a port-forward: the caller says which.
	_, err = Version(t.Context(), Server{URL: s.URL, APIKey: apiKey, Address: down})
	require.EqualError(t, err, "GET http://monitoring-service.pmm.svc.cluster.local/v1/version: EOF")
	require.ErrorIs(t, err, ErrNoAnswer)
}

// TestVersionTellsAnswersFromNone marks only the errors that got no answer
// with ErrNoAnswer: a server that answers wrongly, or whose certificate
// the tool can't verify, is reached.
func TestVersionTellsAnswersFromNone(t *testing.T) {
	t.Parallel()

	plain := httptest.NewServer(&pmmServer{version: "3.4.1"})
	t.Cleanup(plain.Close)
	tlsServer := httptest.NewTLSServer(&pmmServer{version: "3.4.1"})
	t.Cleanup(tlsServer.Close)
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://pmm.example.com/v1/version", http.StatusMovedPermanently)
	}))
	t.Cleanup(redirecting.Close)

	for name, s := range map[string]Server{
		"a wrong API key":             {URL: plain.URL, APIKey: "nope"},
		"an unverifiable certificate": {URL: tlsServer.URL, APIKey: apiKey, VerifyTLS: true},
		"a redirect through a port-forward": {
			URL: "http://monitoring-service.pmm.svc", APIKey: apiKey, Address: strings.TrimPrefix(redirecting.URL, "http://"),
		},
	} {
		_, err := Version(t.Context(), s)
		require.Error(t, err, name)
		require.NotErrorIs(t, err, ErrNoAnswer, name)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Version(ctx, Server{URL: plain.URL, APIKey: apiKey})
	require.ErrorIs(t, err, context.Canceled)
}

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

package netretry_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/registry/remote/errcode"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/netretry"
)

//nolint:gochecknoglobals // a constant, which Go can't declare of a struct.
var fast = netretry.Policy{Attempts: 4, Wait: time.Millisecond, MaxWait: 5 * time.Millisecond}

// The tests ask each server with its own client, srv.Client(), rather than
// with http.DefaultClient, the default of a nil one: httptest.Server.Close
// closes the idle connections of http.DefaultTransport, and the Transport
// puts a connection back in the idle pool before it hands over an answer
// without a body. A parallel test's server closing in between breaks the
// request: "transport connection broken: http: CloseIdleConnections
// called".

// failing serves failures, the status codes in codes, before it serves
// body, and counts the requests.
func failing(t *testing.T, body string, codes ...int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if i := int(n.Add(1)) - 1; i < len(codes) {
			w.WriteHeader(codes[i])
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// TestGetDefaultsToTheDefaultClient is the one test that asks with
// http.DefaultClient, so it doesn't run in parallel with the others.
//
//nolint:paralleltest // http.DefaultTransport, which every test's server closing resets.
func TestGetDefaultsToTheDefaultClient(t *testing.T) {
	srv, requests := failing(t, "index", http.StatusBadGateway)

	data, err := netretry.GetWith(t.Context(), fast, nil, srv.URL, nil, 1<<10)
	require.NoError(t, err)
	assert.Equal(t, "index", string(data))
	assert.Equal(t, int32(2), requests.Load())
}

func TestGetRetriesAGatewayTimeout(t *testing.T) {
	t.Parallel()
	srv, requests := failing(t, "index", http.StatusGatewayTimeout, http.StatusGatewayTimeout)

	data, err := netretry.GetWith(t.Context(), fast, srv.Client(), srv.URL, nil, 1<<10)
	require.NoError(t, err)
	assert.Equal(t, "index", string(data))
	assert.Equal(t, int32(3), requests.Load())
}

func TestGetGivesUpAfterItsAttempts(t *testing.T) {
	t.Parallel()
	srv, requests := failing(t, "index",
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusGatewayTimeout,
	)

	_, err := netretry.GetWith(t.Context(), fast, srv.Client(), srv.URL, nil, 1<<10)
	require.EqualError(t, err, "GET "+srv.URL+": 504 Gateway Timeout (tried 4 times)")
	assert.Equal(t, int32(4), requests.Load())
}

func TestGetDoesNotRetryAClientError(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotImplemented} {
		t.Run(statusText(code), func(t *testing.T) {
			t.Parallel()
			srv, requests := failing(t, "index", code)

			_, err := netretry.GetWith(t.Context(), fast, srv.Client(), srv.URL, nil, 1<<10)
			require.EqualError(t, err, fmt.Sprintf("GET %s: %d %s", srv.URL, code, http.StatusText(code)))
			assert.Equal(t, int32(1), requests.Load())
		})
	}
}

func TestGetRetriesADroppedConnection(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if assert.NoError(t, err) {
				_ = conn.Close()
			}
			return
		}
		_, _ = io.WriteString(w, "index")
	}))
	t.Cleanup(srv.Close)

	data, err := netretry.GetWith(t.Context(), fast, srv.Client(), srv.URL, nil, 1<<10)
	require.NoError(t, err)
	assert.Equal(t, "index", string(data))
	assert.Equal(t, int32(2), n.Load())
}

func TestGetCapsRetryAfterAtMaxWait(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "index")
	}))
	t.Cleanup(srv.Close)

	start := time.Now()
	_, err := netretry.GetWith(t.Context(), fast, srv.Client(), srv.URL, nil, 1<<10)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), time.Second, "an hour's Retry-After is capped at MaxWait")
}

func TestGetRefusesALargerBody(t *testing.T) {
	t.Parallel()
	srv, requests := failing(t, "0123456789")

	_, err := netretry.GetWith(t.Context(), fast, srv.Client(), srv.URL, nil, 4)
	require.EqualError(t, err, "GET "+srv.URL+": larger than 4 bytes")
	assert.Equal(t, int32(1), requests.Load())
}

func TestDoStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	badGateway := &netretry.StatusError{URL: "u", Code: http.StatusBadGateway, Status: "502 Bad Gateway"}
	hour := netretry.Policy{Attempts: 5, Wait: time.Hour, MaxWait: time.Hour}

	t.Run("while op runs", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		runs := 0
		err := netretry.Do(ctx, hour, func(context.Context) error {
			runs++
			cancel()
			return badGateway
		})
		require.EqualError(t, err, "GET u: 502 Bad Gateway")
		assert.Equal(t, 1, runs)
	})
	t.Run("while Do waits", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		runs := 0
		start := time.Now()
		err := netretry.Do(ctx, hour, func(context.Context) error {
			runs++
			time.AfterFunc(10*time.Millisecond, cancel)
			return badGateway
		})
		require.ErrorIs(t, err, context.Canceled, "an interrupt doesn't read as the server's error")
		require.ErrorIs(t, err, badGateway, "which it still names")
		require.EqualError(t, err, "context canceled while waiting to retry; try 1 failed: GET u: 502 Bad Gateway")
		assert.Equal(t, 1, runs)
		assert.Less(t, time.Since(start), time.Minute)
	})
}

func TestDoWaitsWhatRetryAfterAsks(t *testing.T) {
	t.Parallel()
	answers := []string{"7", "", "99999999999999999", ""}
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		i := int(n.Add(1)) - 1
		if i >= len(answers) {
			_, _ = io.WriteString(w, "index")
			return
		}
		if answers[i] != "" {
			w.Header().Set("Retry-After", answers[i])
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	var waits []time.Duration
	p := netretry.WithSleep(netretry.Policy{Attempts: 5, Wait: time.Second, MaxWait: 30 * time.Second},
		func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		},
	)
	data, err := netretry.GetWith(t.Context(), p, srv.Client(), srv.URL, nil, 1<<10)
	require.NoError(t, err)
	assert.Equal(t, "index", string(data))
	want := []time.Duration{
		7 * time.Second,  // as asked
		2 * time.Second,  // the backoff, doubled
		30 * time.Second, // a Retry-After that would overflow, capped at MaxWait
		8 * time.Second,
	}
	assert.Equal(t, want, waits)
}

func TestDoRetriesWhatRetryableTells(t *testing.T) {
	t.Parallel()
	flaky := errors.New("flaky")
	p := fast
	p.Retryable = func(err error) bool { return errors.Is(err, flaky) }
	runs := 0
	err := netretry.Do(t.Context(), p, func(context.Context) error {
		runs++
		if runs < 3 {
			return flaky
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 3, runs)

	runs = 0
	err = netretry.Do(t.Context(), p, func(context.Context) error {
		runs++
		return &netretry.StatusError{URL: "u", Code: http.StatusBadGateway, Status: "502 Bad Gateway"}
	})
	require.Error(t, err)
	assert.Equal(t, 1, runs, "Retryable replaces Transient")
}

func TestTransient(t *testing.T) {
	t.Parallel()
	status := func(code int) error {
		return fmt.Errorf("pull: %w", &netretry.StatusError{Code: code, Status: statusText(code)})
	}
	tests := map[string]struct {
		err  error
		want bool
	}{
		"500":                  {status(http.StatusInternalServerError), true},
		"502":                  {status(http.StatusBadGateway), true},
		"503":                  {status(http.StatusServiceUnavailable), true},
		"504":                  {status(http.StatusGatewayTimeout), true},
		"429":                  {status(http.StatusTooManyRequests), true},
		"408":                  {status(http.StatusRequestTimeout), true},
		"400":                  {status(http.StatusBadRequest), false},
		"401":                  {status(http.StatusUnauthorized), false},
		"404":                  {status(http.StatusNotFound), false},
		"501":                  {status(http.StatusNotImplemented), false},
		"a registry's 503":     {fmt.Errorf("pull: %w", &errcode.ErrorResponse{StatusCode: http.StatusServiceUnavailable}), true},
		"a registry's 404":     {fmt.Errorf("pull: %w", &errcode.ErrorResponse{StatusCode: http.StatusNotFound}), false},
		"a connection reset":   {&url.Error{Op: "Get", URL: "u", Err: &net.OpError{Op: "read", Err: syscall.ECONNRESET}}, true},
		"a connection refused": {&url.Error{Op: "Get", URL: "u", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}, true},
		"an early EOF":         {&url.Error{Op: "Get", URL: "u", Err: io.EOF}, true},
		"a cut body":           {io.ErrUnexpectedEOF, true},
		"a client timeout":     {&url.Error{Op: "Get", URL: "u", Err: timeoutError{}}, true},
		"a DNS timeout":        {&net.DNSError{Err: "timeout", IsTimeout: true}, true},
		"no such host":         {&net.DNSError{Err: "no such host", IsNotFound: true}, false},
		"a cancelled context":  {fmt.Errorf("get: %w", context.Canceled), false},
		"anything else":        {errors.New("x509: certificate signed by unknown authority"), false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, netretry.Transient(tc.err))
		})
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "Client.Timeout exceeded while awaiting headers" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func statusText(code int) string {
	return fmt.Sprintf("%d %s", code, http.StatusText(code))
}

func TestDropped(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		err  error
		want bool
	}{
		"a connection reset":  {&url.Error{Op: "Get", URL: "u", Err: &net.OpError{Op: "read", Err: syscall.ECONNRESET}}, true},
		"a cut blob":          {fmt.Errorf("pull: %w", io.ErrUnexpectedEOF), true},
		"an early EOF":        {&url.Error{Op: "Get", URL: "u", Err: io.EOF}, true},
		"a registry's 503":    {fmt.Errorf("pull: %w", &errcode.ErrorResponse{StatusCode: http.StatusServiceUnavailable}), false},
		"a 429":               {&netretry.StatusError{Code: http.StatusTooManyRequests}, false},
		"a client timeout":    {&url.Error{Op: "Get", URL: "u", Err: timeoutError{}}, false},
		"a cancelled context": {fmt.Errorf("pull: %w", context.Canceled), false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, netretry.Dropped(tc.err))
		})
	}
}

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

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	echomiddleware "github.com/labstack/echo/v4/middleware"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	eventsv1 "k8s.io/api/events/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/internal/server/inflight"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const (
	testEventsPath = "/v1/clusters/main/events"
	// testPluginHeader names the plugin a test request acts for with a
	// delegated token of its user.
	testPluginHeader = "X-Test-Plugin"
)

var errWatchFailed = errors.New("watch failed")

// eventStreamFixture serves /events, through its generated wrapper, behind
// the stream limit. Each stream it opens watches a fake watcher of its own.
type eventStreamFixture struct {
	echo    *echo.Echo
	limiter *inflight.Limiter
	metrics *apiMetrics
	clock   *clocktesting.FakeClock
	handler *handlers.MockHandler
	// watches receives the watcher of each stream the handler opens.
	watches chan *watch.FakeWatcher
}

func newEventStreamFixture(t *testing.T, limit int) *eventStreamFixture {
	t.Helper()
	swagger, err := api.GetSpec()
	require.NoError(t, err)
	f := &eventStreamFixture{
		echo:    echo.New(),
		limiter: inflight.New(limit),
		metrics: newAPIMetrics(),
		clock:   clocktesting.NewFakeClock(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)),
		handler: &handlers.MockHandler{},
		watches: make(chan *watch.FakeWatcher, 16),
	}
	f.handler.On("ListEvents", mock.Anything, "main", []string(nil), int64(100), "").
		Return(&eventsv1.EventList{}, nil)
	f.handler.On("WatchEvents", mock.Anything, "main", []string(nil), "").
		Return(func(context.Context, string, []string, string) (watch.Interface, error) {
			source := watch.NewFake()
			f.watches <- source
			return source, nil
		})
	srv := &EverestServer{
		handler: f.handler, clock: f.clock, tokenBlocklist: fakeTokenBlocklist{},
		l: zap.NewNop().Sugar(), authorizer: noRevisions(),
	}
	// As in production, so a panic is answered 500 after the limiter's
	// deferred release ran.
	f.echo.Pre(echomiddleware.RecoverWithConfig(echomiddleware.RecoverConfig{
		LogErrorFunc: func(echo.Context, error, []byte) error {
			return echo.NewHTTPError(http.StatusInternalServerError)
		},
	}))
	g := f.echo.Group("/v1", authenticateStreamCaller(f.clock), limitEventStreamsPerCaller(
		f.limiter, newOperationIndex(swagger, "/v1"), f.metrics,
	))
	api.RegisterHandlers(g, srv)
	return f
}

// authenticateStreamCaller stands in for the JWT and delegated token
// middlewares: it stores a token for the subject the test header names,
// expiring a minute after clock's time, delegated to the plugin the plugin
// header names, if any.
func authenticateStreamCaller(clock *clocktesting.FakeClock) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			subject := c.Request().Header.Get(testUserHeader)
			if subject == "" {
				return next(c)
			}
			claims := jwt.MapClaims{
				"sub": subject, "iss": session.SessionManagerClaimsIssuer,
				"exp": float64(clock.Now().Add(time.Minute).Unix()),
			}
			ctx := c.Request().Context()
			if plugin := c.Request().Header.Get(testPluginHeader); plugin != "" {
				claims[plugintoken.PrincipalTypeClaim] = plugintoken.PrincipalTypeDelegated
				claims[plugintoken.ActClaim] = map[string]any{
					"sub":                      plugintoken.PluginRef{Cluster: "main", Name: plugin}.Subject(),
					plugintoken.PluginUIDClaim: "uid-" + plugin,
				}
				ctx = rbac.WithDelegation(ctx, rbac.Delegation{})
			}
			c.SetRequest(c.Request().WithContext(withToken(ctx, claims)))
			return next(c)
		}
	}
}

// eventStreamRequest is a request of user, acting through plugin if set, to
// /events with query.
type eventStreamRequest struct {
	user, plugin, query string
}

// serve sends r and returns its response once the handler returned.
func (f *eventStreamFixture) serve(ctx context.Context, r eventStreamRequest) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, testEventsPath+"?"+r.query, nil)
	if r.user != "" {
		req.Header.Set(testUserHeader, r.user)
	}
	if r.plugin != "" {
		req.Header.Set(testPluginHeader, r.plugin)
	}
	rec := httptest.NewRecorder()
	f.echo.ServeHTTP(rec, req)
	return rec
}

// openStream serves r, a stream, in the background until ctx is cancelled
// or the stream ends. It returns once the stream has opened its watch, with
// the watch and the response, delivered once the stream ended.
func (f *eventStreamFixture) openStream(ctx context.Context, t *testing.T, r eventStreamRequest) (*watch.FakeWatcher, <-chan *httptest.ResponseRecorder) {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.serve(ctx, r) }()
	select {
	case source := <-f.watches:
		// Returns once the stream has received it, so its timers are running.
		ev := kubeEvent("db1.created", "41", "Instance", "Created", time.Now())
		source.Add(&ev)
		return source, done
	case rec := <-done:
		require.FailNow(t, "the stream did not open", "%d %s", rec.Code, rec.Body.String())
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the stream did not open")
	}
	return nil, nil
}

func waitForResponse(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-done:
		return rec
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the stream did not end")
	}
	return nil
}

func TestLimitEventStreamsPerCaller(t *testing.T) {
	t.Parallel()

	const limit = 2
	alice := eventStreamRequest{user: "alice", query: "watch=true"}
	tests := []struct {
		name string
		// request is sent while alice holds limit streams.
		request eventStreamRequest
		// opens is whether request opens a stream.
		opens    bool
		wantCode int
	}{
		{name: "same user above the limit", request: alice, wantCode: http.StatusTooManyRequests},
		{
			name:     "same user, watch=1 is a stream too",
			request:  eventStreamRequest{user: "alice", query: "watch=1"},
			wantCode: http.StatusTooManyRequests,
		},
		{
			name:     "another user",
			request:  eventStreamRequest{user: "bob", query: "watch=true"},
			opens:    true,
			wantCode: http.StatusOK,
		},
		{
			name:     "a plugin acting for the same user",
			request:  eventStreamRequest{user: "alice", plugin: "audit", query: "watch=true"},
			opens:    true,
			wantCode: http.StatusOK,
		},
		{name: "same user listing", request: eventStreamRequest{user: "alice"}, wantCode: http.StatusOK},
		{
			name:     "same user listing with watch=false",
			request:  eventStreamRequest{user: "alice", query: "watch=false"},
			wantCode: http.StatusOK,
		},
		{
			name:     "unauthenticated caller is left to the handler",
			request:  eventStreamRequest{query: "watch=true"},
			wantCode: http.StatusUnauthorized,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newEventStreamFixture(t, limit)
			ctx, cancel := context.WithCancel(t.Context())
			held := make([]<-chan *httptest.ResponseRecorder, 0, limit)
			for range limit {
				_, done := f.openStream(ctx, t, alice)
				held = append(held, done)
			}
			assert.Equal(t, limit, f.limiter.InFlight("alice"))

			var rec *httptest.ResponseRecorder
			if tt.opens {
				streamCtx, endStream := context.WithCancel(t.Context())
				_, done := f.openStream(streamCtx, t, tt.request)
				endStream()
				rec = waitForResponse(t, done)
			} else {
				rec = f.serve(t.Context(), tt.request)
			}
			assert.Equal(t, tt.wantCode, rec.Code, rec.Body.String())

			wantThrottled := 0.0
			if tt.wantCode == http.StatusTooManyRequests {
				wantThrottled = 1
				assert.Equal(t, eventStreamRetryAfterSeconds, rec.Header().Get("Retry-After"))
				var body apiErrorBody
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, string(metav1.StatusReasonTooManyRequests), body.Reason)
				assert.Contains(t, body.Message, "too many event streams")
			} else {
				assert.Empty(t, rec.Header().Get("Retry-After"))
			}
			assert.InDelta(t, wantThrottled, testutil.ToFloat64(f.metrics.eventStreamsThrottled), 0)
			// A refused stream opened no watch.
			wantWatches := limit
			if tt.opens {
				wantWatches++
			}
			f.handler.AssertNumberOfCalls(t, "WatchEvents", wantWatches)

			cancel()
			for _, done := range held {
				waitForResponse(t, done)
			}
			assert.Equal(t, 0, f.limiter.Keys())
			// alice can stream again once her streams ended.
			streamCtx, endStream := context.WithCancel(t.Context())
			_, done := f.openStream(streamCtx, t, alice)
			endStream()
			assert.Equal(t, http.StatusOK, waitForResponse(t, done).Code)
		})
	}
}

// TestLimitEventStreamsPerCallerReleases checks a stream gives its slot back
// however it ends.
func TestLimitEventStreamsPerCallerReleases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// end ends the stream, open on source with its request cancelled by
		// cancel.
		end func(f *eventStreamFixture, source *watch.FakeWatcher, cancel context.CancelFunc)
	}{
		{
			name: "the token expires",
			end: func(f *eventStreamFixture, _ *watch.FakeWatcher, _ context.CancelFunc) {
				f.clock.Step(time.Minute)
			},
		},
		{
			name: "the client goes away",
			end: func(_ *eventStreamFixture, _ *watch.FakeWatcher, cancel context.CancelFunc) {
				cancel()
			},
		},
		{
			name: "the watch closes",
			end: func(_ *eventStreamFixture, source *watch.FakeWatcher, _ context.CancelFunc) {
				source.Stop()
			},
		},
		{
			name: "the watch fails",
			end: func(_ *eventStreamFixture, source *watch.FakeWatcher, _ context.CancelFunc) {
				source.Error(&metav1.Status{Code: http.StatusGone, Reason: metav1.StatusReasonExpired})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newEventStreamFixture(t, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			source, done := f.openStream(ctx, t, eventStreamRequest{user: "alice", query: "watch=true"})
			assert.Equal(t, 1, f.limiter.InFlight("alice"), "the slot is held while the stream is open")

			tt.end(f, source, cancel)
			waitForResponse(t, done)
			assert.Equal(t, 0, f.limiter.Keys(), "the slot is released")
		})
	}

	for name, watchEvents := range map[string]func(context.Context, string, []string, string) (watch.Interface, error){
		"the watch can't be opened": func(context.Context, string, []string, string) (watch.Interface, error) {
			return nil, errWatchFailed
		},
		"the handler panics": func(context.Context, string, []string, string) (watch.Interface, error) {
			panic("watch panicked")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newEventStreamFixture(t, 1)
			f.handler.ExpectedCalls = nil
			f.handler.On("WatchEvents", mock.Anything, "main", []string(nil), "").Return(watchEvents)

			rec := f.serve(t.Context(), eventStreamRequest{user: "alice", query: "watch=true"})
			assert.Equal(t, http.StatusInternalServerError, rec.Code)
			assert.Equal(t, 0, f.limiter.Keys(), "the slot is released")
		})
	}
}

func TestWatchRequested(t *testing.T) {
	t.Parallel()

	for query, want := range map[string]bool{
		"":              false,
		"watch=true":    true,
		"watch=1":       true,
		"watch=false":   false,
		"watch=0":       false,
		"watch=maybe":   false,
		"limit=5":       false,
		"watch=TRUE":    true,
		"since=4&watch": false,
	} {
		t.Run(strconv.Quote(query), func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, testEventsPath+"?"+query, nil)
			c := echo.New().NewContext(req, httptest.NewRecorder())
			assert.Equal(t, want, watchRequested(c))
		})
	}
}

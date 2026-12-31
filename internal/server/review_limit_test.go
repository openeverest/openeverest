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
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	echomiddleware "github.com/labstack/echo/v4/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/inflight"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const (
	testReviewPath = "/v1/self-access-reviews"
	testOtherPath  = "/v1/other"
	testUserHeader = "X-Test-User"
)

// reviewLimitFixture is an API with a limited review route, whose handler
// runs the request's behaviour, and a route that isn't limited.
type reviewLimitFixture struct {
	echo    *echo.Echo
	limiter *inflight.Limiter
	metrics *apiMetrics
}

func newReviewLimitFixture(limit int, review echo.HandlerFunc) *reviewLimitFixture {
	f := &reviewLimitFixture{
		echo:    echo.New(),
		limiter: inflight.New(limit),
		metrics: newAPIMetrics(),
	}
	// As in production, so a panic is answered 500 after the limiter's
	// deferred release ran.
	f.echo.Pre(echomiddleware.RecoverWithConfig(echomiddleware.RecoverConfig{
		LogErrorFunc: func(echo.Context, error, []byte) error {
			return echo.NewHTTPError(http.StatusInternalServerError)
		},
	}))
	index := operationIndex{
		http.MethodPost + " " + testReviewPath: reviewOperation,
		http.MethodPost + " " + testOtherPath:  "createOther",
	}
	g := f.echo.Group("/v1", authenticateTestUser, limitInFlightPerCaller(f.limiter, index, []string{reviewOperation}, f.metrics))
	g.POST("/self-access-reviews", review)
	g.POST("/other", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	return f
}

// authenticateTestUser stands in for the JWT middleware: it stores a token
// for the subject the test header names.
func authenticateTestUser(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if subject := c.Request().Header.Get(testUserHeader); subject != "" {
			claims := jwt.MapClaims{"sub": subject, "iss": session.SessionManagerClaimsIssuer}
			c.SetRequest(c.Request().WithContext(withToken(c.Request().Context(), claims)))
		}
		return next(c)
	}
}

// serve sends a request of user to path and returns its response once the
// handler returned.
func (f *reviewLimitFixture) serve(ctx context.Context, user, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, nil)
	if user != "" {
		req.Header.Set(testUserHeader, user)
	}
	rec := httptest.NewRecorder()
	f.echo.ServeHTTP(rec, req)
	return rec
}

// blockingReview is a review handler that reports each request it starts on
// started and holds it until release is closed.
func blockingReview(started chan<- struct{}, release <-chan struct{}) echo.HandlerFunc {
	return func(c echo.Context) error {
		started <- struct{}{}
		<-release
		return c.NoContent(http.StatusOK)
	}
}

func TestLimitInFlightPerCaller(t *testing.T) {
	t.Parallel()

	const limit = 2
	tests := []struct {
		name string
		// user and path are of the request sent while alice has limit
		// reviews in flight.
		user     string
		path     string
		wantCode int
	}{
		{name: "same user above the limit", user: "alice", path: testReviewPath, wantCode: http.StatusTooManyRequests},
		{name: "another user", user: "bob", path: testReviewPath, wantCode: http.StatusOK},
		{name: "same user, operation not limited", user: "alice", path: testOtherPath, wantCode: http.StatusOK},
		{name: "unauthenticated caller is left to the handler", path: testReviewPath, wantCode: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			started := make(chan struct{})
			release := make(chan struct{})
			reviewsHeld := make([]chan struct{}, 0, limit)
			f := newReviewLimitFixture(limit, func(c echo.Context) error {
				if c.Request().Header.Get(testUserHeader) != "alice" {
					return c.NoContent(http.StatusOK)
				}
				return blockingReview(started, release)(c)
			})

			for range limit {
				done := make(chan struct{})
				reviewsHeld = append(reviewsHeld, done)
				go func() {
					defer close(done)
					f.serve(context.Background(), "alice", testReviewPath)
				}()
				<-started
			}

			rec := f.serve(context.Background(), tt.user, tt.path)
			assert.Equal(t, tt.wantCode, rec.Code)

			wantThrottled := 0.0
			if tt.wantCode == http.StatusTooManyRequests {
				wantThrottled = 1
				assert.Equal(t, "1", rec.Header().Get("Retry-After"))
				var body apiErrorBody
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, string(metav1.StatusReasonTooManyRequests), body.Reason)
			} else {
				assert.Empty(t, rec.Header().Get("Retry-After"))
			}
			assert.InDelta(t, wantThrottled, testutil.ToFloat64(f.metrics.throttled.WithLabelValues(reviewOperation)), 0)
			assert.InDelta(t, float64(limit), testutil.ToFloat64(f.metrics.inFlight), 0, "alice's reviews are in flight")

			close(release)
			for _, done := range reviewsHeld {
				<-done
			}
			assert.Equal(t, 0, f.limiter.Keys())
			assert.InDelta(t, 0, testutil.ToFloat64(f.metrics.inFlight), 0)
			// Every review the limit let through is timed: alice's, and
			// bob's.
			wantTimed := uint64(limit)
			if tt.user == "bob" {
				wantTimed++
			}
			assert.Equal(t, wantTimed, sampleCount(t, f.metrics.registry, "openeverest_rbac_review_duration_seconds", reviewOperation))
			assert.Equal(t, http.StatusOK, f.serve(context.Background(), "alice", testOtherPath).Code)
		})
	}
}

// TestLimitInFlightPerCallerReleases checks a review gives its slot back
// however it ends.
func TestLimitInFlightPerCallerReleases(t *testing.T) {
	t.Parallel()

	errReview := errors.New("review failed")
	tests := []struct {
		name string
		// review handles the review; started is closed once it runs.
		review func(c echo.Context, started chan<- struct{}) error
		// disconnect cancels the request once the review started, as the
		// server does when the client goes away.
		disconnect bool
		wantCode   int
	}{
		{
			name: "success",
			review: func(c echo.Context, started chan<- struct{}) error {
				close(started)
				return c.NoContent(http.StatusOK)
			},
			wantCode: http.StatusOK,
		},
		{
			name: "error",
			review: func(_ echo.Context, started chan<- struct{}) error {
				close(started)
				return errReview
			},
			wantCode: http.StatusInternalServerError,
		},
		{
			name: "panic",
			review: func(_ echo.Context, started chan<- struct{}) error {
				close(started)
				panic("review panicked")
			},
			wantCode: http.StatusInternalServerError,
		},
		{
			name: "client disconnect",
			review: func(c echo.Context, started chan<- struct{}) error {
				close(started)
				<-c.Request().Context().Done()
				return c.Request().Context().Err()
			},
			disconnect: true,
			wantCode:   http.StatusInternalServerError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			started := make(chan struct{})
			f := newReviewLimitFixture(1, func(c echo.Context) error {
				return tt.review(c, started)
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan *httptest.ResponseRecorder)
			go func() { done <- f.serve(ctx, "alice", testReviewPath) }()
			<-started
			if tt.disconnect {
				assert.Equal(t, 1, f.limiter.InFlight("alice"), "the slot is held while the review runs")
				cancel()
			}
			rec := <-done

			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Equal(t, 0, f.limiter.Keys(), "the slot is released")
		})
	}
}

func TestInFlightKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		a, b rbac.User
		same bool
	}{
		{
			name: "a user's sessions and API tokens share a budget",
			a:    rbac.User{Subject: "alice", Groups: []string{"dev"}},
			b:    rbac.User{Subject: "alice"},
			same: true,
		},
		{
			name: "users have their own budgets",
			a:    rbac.User{Subject: "alice"},
			b:    rbac.User{Subject: "bob"},
		},
		{
			name: "a plugin acting for a user has its own budget",
			a:    rbac.User{Subject: "alice"},
			b:    rbac.User{Subject: "alice", Kind: rbac.PrincipalDelegated, Actor: "plugin:audit"},
		},
		{
			name: "plugins acting for a user have their own budgets",
			a:    rbac.User{Subject: "alice", Kind: rbac.PrincipalDelegated, Actor: "plugin:audit"},
			b:    rbac.User{Subject: "alice", Kind: rbac.PrincipalDelegated, Actor: "plugin:backup"},
		},
		{
			name: "a plugin acting for two users",
			a:    rbac.User{Subject: "alice", Kind: rbac.PrincipalDelegated, Actor: "plugin:audit"},
			b:    rbac.User{Subject: "bob", Kind: rbac.PrincipalDelegated, Actor: "plugin:audit"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.same, inFlightKey(tt.a) == inFlightKey(tt.b))
		})
	}
}

// sampleCount returns the number of observations the histogram name of
// registry has for operation.
func sampleCount(t *testing.T, registry *prometheus.Registry, name, operation string) uint64 {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "operation" && label.GetValue() == operation {
					return metric.GetHistogram().GetSampleCount()
				}
			}
		}
	}
	return 0
}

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
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v4"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/inflight"
)

// reviewOperation is the operation of POST /self-access-reviews (#3811).
// Its requests in flight are limited per caller: a review matches up to 256
// items against the caller's rules, and one caller must not be able to tie
// up the server with them. Authorization dry runs of writes
// (dryRun=Authorization, #3818) ask the same kind of question and share the
// limit. Attach another operation by listing it where the middleware is
// wired.
const reviewOperation = "createSelfAccessReview"

// retryAfterSeconds is the Retry-After of a request refused for its caller
// having too many in flight: by then a review in flight has usually ended.
const retryAfterSeconds = "1"

// limitInFlightPerCaller answers 429 to a request to one of operations, or
// to an authorization dry run of any operation, while its caller has
// limiter's limit of them in flight, and counts it in metrics. It must run
// after authentication, which tells the caller.
func limitInFlightPerCaller(
	limiter *inflight.Limiter,
	index operationIndex,
	operations []string,
	metrics *apiMetrics,
) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			operation := index.of(c)
			if !slices.Contains(operations, operation) && !authorizationDryRunRequested(c.Request()) {
				return next(c)
			}
			user, err := rbac.GetUser(c.Request().Context())
			if err != nil {
				// The handler refuses an unknown caller itself.
				return next(c)
			}
			release, ok := limiter.Acquire(inFlightKey(user))
			if !ok {
				metrics.throttled.WithLabelValues(operation).Inc()
				return tooManyInFlight(c, retryAfterSeconds, "too many requests in flight; retry after "+retryAfterSeconds+"s")
			}
			// Deferred, so the slot is released and the request counted however
			// the handler ends: an error, a panic, or a client that went away.
			metrics.inFlight.Inc()
			start := time.Now()
			defer func() {
				metrics.reviewDuration.WithLabelValues(operation).Observe(time.Since(start).Seconds())
				metrics.inFlight.Dec()
				release()
			}()
			return next(c)
		}
	}
}

// tooManyInFlight answers 429 with message and a Retry-After of
// retryAfter seconds to a request refused for its caller having too many in
// flight.
func tooManyInFlight(c echo.Context, retryAfter, message string) error {
	c.Response().Header().Set("Retry-After", retryAfter)
	return c.JSON(http.StatusTooManyRequests, apiErrorBody{
		Message: message,
		Reason:  string(metav1.StatusReasonTooManyRequests),
	})
}

// inFlightKey is whose budget of requests in flight a request of user
// counts against. It is the RBAC subject, which every token of a person
// carries: their sessions, SSO or not, and their API tokens share one budget.
// A plugin calling with a delegated token of the user gets a budget of its
// own, so a busy plugin backend can't starve the user's UI; plugins are
// installed by an administrator, so this adds a bounded number of budgets.
func inFlightKey(user rbac.User) string {
	if user.Actor == "" {
		return user.Subject
	}
	// NUL appears in neither a subject nor a plugin name.
	return user.Subject + "\x00" + user.Actor
}

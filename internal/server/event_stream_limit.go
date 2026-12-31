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
	"strconv"

	"github.com/labstack/echo/v4"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/inflight"
)

// eventsOperation is the operation of GET /clusters/{cluster}/events. With
// watch=true it streams the events, and each stream holds a Kubernetes watch
// on the cluster until it ends. Opening one needs no grant, so the streams a
// caller holds at once are limited (#3947).
const eventsOperation = "listEvents"

// eventStreamRetryAfterSeconds is the Retry-After of a stream refused for its
// caller holding too many: a slot frees when one of its streams ends, such as
// when a tab closes, and retrying sooner only adds load.
const eventStreamRetryAfterSeconds = "5"

// limitEventStreamsPerCaller answers 429 to a request to stream events while
// its caller holds limiter's limit of streams open, before any watch is
// opened, and counts it in metrics. Listing events is not limited. It must
// run after authentication, which tells the caller.
func limitEventStreamsPerCaller(limiter *inflight.Limiter, index operationIndex, metrics *apiMetrics) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if index.of(c) != eventsOperation || !watchRequested(c) {
				return next(c)
			}
			user, err := rbac.GetUser(c.Request().Context())
			if err != nil {
				// The handler refuses an unknown caller itself.
				return next(c)
			}
			release, ok := limiter.Acquire(inFlightKey(user))
			if !ok {
				metrics.eventStreamsThrottled.Inc()
				return tooManyInFlight(c, eventStreamRetryAfterSeconds,
					"too many event streams open; close one or retry after "+eventStreamRetryAfterSeconds+"s",
				)
			}
			// Deferred, so the slot is released however the stream ends: the
			// token expired or was revoked, the client went away, the watch
			// closed, or the handler panicked.
			defer release()
			return next(c)
		}
	}
}

// watchRequested reports whether c asks to stream rather than list. The
// request validator has already checked the parameter is a boolean.
func watchRequested(c echo.Context) bool {
	watch, err := strconv.ParseBool(c.QueryParam("watch"))
	return err == nil && watch
}

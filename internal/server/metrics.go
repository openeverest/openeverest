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
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	rbachandler "github.com/openeverest/openeverest/v2/internal/server/handlers/rbac"
)

const (
	// precheckHeader is the advisory header a client sends on a write to say
	// what the review it asked first answered: allowed, conditional, none (it
	// asked none) or error (the review failed).
	precheckHeader = contract.ClientPrecheckHeader
	// precheckNone is the precheck of a request that did not say, or said
	// something else than a precheck.
	precheckNone = "none"
	// unspecifiedCode is the code of a denial that names no cause.
	unspecifiedCode = "Unspecified"
	// unknownOperation is the operation of a route the API spec doesn't
	// declare.
	unknownOperation = "unknown"
)

// apiMetrics are the API server's Prometheus metrics, each of the replica
// serving them. Their labels are bounded: never an object name or a user.
type apiMetrics struct {
	registry *prometheus.Registry
	// denials counts the requests RBAC denied.
	denials *prometheus.CounterVec
	// throttled counts the reviews and authorization dry runs refused for
	// their caller having too many in flight.
	throttled *prometheus.CounterVec
	// eventStreamsThrottled counts the event streams refused for their
	// caller holding too many open.
	eventStreamsThrottled prometheus.Counter
	// reviewDuration times the reviews and authorization dry runs the
	// in-flight limit let through, and inFlight counts those in flight:
	// what the limit is tuned from.
	reviewDuration *prometheus.HistogramVec
	inFlight       prometheus.Gauge
	// loginsThrottled counts the password logins refused for want of a
	// password hashing slot, and passwordVerification times the password
	// verifications: what PASSWORD_HASH_CONCURRENCY is tuned from.
	loginsThrottled      prometheus.Counter
	passwordVerification prometheus.Histogram
}

func newAPIMetrics() *apiMetrics {
	m := &apiMetrics{
		registry: prometheus.NewRegistry(),
		denials: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "openeverest_rbac_denials_total",
				Help: "Requests the API denied for want of a permission, by the reason of a cause of the 403 " +
					"(a request denied for several reasons counts once for each), the OpenAPI operation, " +
					"what the client's own review answered before (OpenEverest-Client-Precheck: allowed, conditional, " +
					"none or error) and whether the request was an authorization dry run (dryRun=Authorization).",
			},
			[]string{"code", "operation", "prechecked", "preflight"},
		),
		throttled: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "openeverest_rbac_reviews_throttled_total",
				Help: "Review requests and authorization dry runs (dryRun=Authorization) answered 429 because their caller " +
					"had too many in flight, by OpenAPI operation.",
			},
			[]string{"operation"},
		),
		eventStreamsThrottled: prometheus.NewCounter(
			prometheus.CounterOpts{
				Name: "openeverest_event_streams_throttled_total",
				Help: "Event streams (listEvents with watch=true) answered 429 because their caller " +
					"held too many open on this replica.",
			},
		),
		reviewDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name: "openeverest_rbac_review_duration_seconds",
				Help: "How long review requests and authorization dry runs (dryRun=Authorization) took, from when the " +
					"per-user in-flight limit let them through until they were answered, by OpenAPI operation. " +
					"A request answered 429 is counted by openeverest_rbac_reviews_throttled_total instead.",
				Buckets: []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
			},
			[]string{"operation"},
		),
		inFlight: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "openeverest_rbac_reviews_in_flight",
				Help: "Review requests and authorization dry runs (dryRun=Authorization) in flight on this API server " +
					"replica, which the per-user in-flight limit (REVIEW_REQUESTS_IN_FLIGHT_PER_USER) let through.",
			},
		),
		loginsThrottled: prometheus.NewCounter(
			prometheus.CounterOpts{
				Name: "openeverest_logins_throttled_total",
				Help: "Password logins answered 503 because no password hashing slot (PASSWORD_HASH_CONCURRENCY) " +
					"freed up in time on this API server replica.",
			},
		),
		passwordVerification: prometheus.NewHistogram(
			prometheus.HistogramOpts{
				Name: "openeverest_password_verification_duration_seconds",
				Help: "How long password verifications took on this API server replica, from when they got a password " +
					"hashing slot. Every login attempt that reaches the accounts runs one, whoever the user is.",
				Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
			},
		),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.denials,
		m.throttled,
		m.eventStreamsThrottled,
		m.reviewDuration,
		m.inFlight,
		m.loginsThrottled,
		m.passwordVerification,
	)
	return m
}

// timedHasher returns next, observing the time of each verification in
// passwordVerification.
func (m *apiMetrics) timedHasher(next password.Hasher) *timedHasher {
	return &timedHasher{Hasher: next, verification: m.passwordVerification}
}

type timedHasher struct {
	password.Hasher

	verification prometheus.Observer
}

func (h *timedHasher) Verify(ctx context.Context, encoded, pw string) (bool, bool, error) {
	start := time.Now()
	defer func() { h.verification.Observe(time.Since(start).Seconds()) }()
	return h.Hasher.Verify(ctx, encoded, pw)
}

// handler serves the metrics at /metrics in the Prometheus exposition format.
func (m *apiMetrics) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{}))
	return mux
}

// countDenial counts the denial err of a request to operation.
func (m *apiMetrics) countDenial(err error, operation string, r *http.Request) {
	_, causes := rbachandler.Denial(err)
	codes := make([]string, 0, len(causes))
	for _, cause := range causes {
		if cause.Reason != "" && !slices.Contains(codes, cause.Reason) {
			codes = append(codes, cause.Reason)
		}
	}
	if len(codes) == 0 {
		codes = append(codes, unspecifiedCode)
	}
	prechecked := precheckOf(r)
	preflight := strconv.FormatBool(authorizationDryRunRequested(r))
	for _, code := range codes {
		m.denials.WithLabelValues(code, operation, prechecked, preflight).Inc()
	}
}

// precheckOf returns what the client said its review answered before it sent
// r. It is advisory: only the metrics read it, never a decision.
func precheckOf(r *http.Request) string {
	switch precheck := strings.ToLower(strings.TrimSpace(r.Header.Get(precheckHeader))); precheck {
	case "allowed", "conditional", "error":
		return precheck
	default:
		return precheckNone
	}
}

// countDenials counts the requests RBAC denies.
func countDenials(m *apiMetrics, operations operationIndex) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			err := next(c)
			if errors.Is(err, rbachandler.ErrInsufficientPermissions) {
				m.countDenial(err, operations.of(c), c.Request())
			}
			return err
		}
	}
}

// operationIndex maps a route, by method and echo path, to the ID of its
// OpenAPI operation.
type operationIndex map[string]string

func newOperationIndex(swagger *openapi3.T, basePath string) operationIndex {
	index := make(operationIndex)
	for path, item := range swagger.Paths.Map() {
		for method, op := range item.Operations() {
			index[method+" "+basePath+pathParam.ReplaceAllString(path, ":$1")] = declaredOperationID(op.OperationID)
		}
	}
	return index
}

// of returns the operation c's route serves.
func (index operationIndex) of(c echo.Context) string {
	if id, ok := index[c.Request().Method+" "+c.Path()]; ok {
		return id
	}
	return unknownOperation
}

// declaredOperationID returns id as http-api.yaml declares it, the form
// clients name operations by. The embedded spec has it capitalized.
func declaredOperationID(id string) string {
	if id == "" {
		return id
	}
	first, size := utf8.DecodeRuneInString(id)
	return string(unicode.ToLower(first)) + id[size:]
}

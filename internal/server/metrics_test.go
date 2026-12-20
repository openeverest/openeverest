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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	rbachandler "github.com/openeverest/openeverest/v2/internal/server/handlers/rbac"
)

func TestCountDenials(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)

	missing := handlers.Cause{Reason: handlers.ReasonMissingPermission}
	reference := handlers.Cause{Reason: handlers.ReasonReferenceNotPermitted}

	tests := []struct {
		name    string
		err     error
		target  string
		headers map[string]string
		// want are the series counted, as code,operation,prechecked,preflight.
		want []string
	}{
		{
			name:   "denial with a cause",
			err:    rbachandler.NewDeniedError(missing),
			target: "/v1/clusters/main/namespaces/ns/instances",
			want:   []string{"MissingPermission,createInstance,none,false"},
		},
		{
			name: "each reason of a denial counts once",
			err: rbachandler.NewDeniedError(missing, reference, missing,
				handlers.Cause{Reason: handlers.ReasonPluginTokenDenied},
			),
			target: "/v1/clusters/main/namespaces/ns/instances",
			want: []string{
				"MissingPermission,createInstance,none,false",
				"PluginTokenDenied,createInstance,none,false",
				"ReferenceNotPermitted,createInstance,none,false",
			},
		},
		{
			name:   "wrapped denial without causes",
			err:    fmt.Errorf("checking: %w", rbachandler.ErrInsufficientPermissions),
			target: "/v1/clusters/main/namespaces/ns/instances",
			want:   []string{"Unspecified,createInstance,none,false"},
		},
		{
			name:    "client reviewed it as allowed",
			err:     rbachandler.NewDeniedError(missing),
			target:  "/v1/clusters/main/namespaces/ns/instances",
			headers: map[string]string{precheckHeader: "allowed"},
			want:    []string{"MissingPermission,createInstance,allowed,false"},
		},
		{
			name:    "precheck is read case-insensitively",
			err:     rbachandler.NewDeniedError(missing),
			target:  "/v1/clusters/main/namespaces/ns/instances",
			headers: map[string]string{precheckHeader: " Conditional"},
			want:    []string{"MissingPermission,createInstance,conditional,false"},
		},
		{
			name:    "unknown precheck counts as none",
			err:     rbachandler.NewDeniedError(missing),
			target:  "/v1/clusters/main/namespaces/ns/instances",
			headers: map[string]string{precheckHeader: "alice/db-1"},
			want:    []string{"MissingPermission,createInstance,none,false"},
		},
		{
			name:   "authorization dry run",
			err:    rbachandler.NewDeniedError(missing),
			target: "/v1/clusters/main/namespaces/ns/instances?dryRun=Authorization",
			want:   []string{"MissingPermission,createInstance,none,true"},
		},
		{
			name:   "dry run of the write",
			err:    rbachandler.NewDeniedError(missing),
			target: "/v1/clusters/main/namespaces/ns/instances?dryRun=All",
			want:   []string{"MissingPermission,createInstance,none,false"},
		},
		{
			name:   "not a denial",
			err:    errors.New("boom"),
			target: "/v1/clusters/main/namespaces/ns/instances",
		},
		{
			name:   "no error",
			target: "/v1/clusters/main/namespaces/ns/instances",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := newAPIMetrics()
			e := echo.New()
			g := e.Group("/v1", countDenials(m, newOperationIndex(swagger, "/v1")))
			g.POST("/clusters/:cluster/namespaces/:namespace/instances", func(echo.Context) error { return tt.err })

			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, tt.target, nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			e.ServeHTTP(httptest.NewRecorder(), req)

			assert.Equal(t, len(tt.want), testutil.CollectAndCount(m.denials))
			for _, series := range tt.want {
				labels := strings.Split(series, ",")
				assert.InDelta(t, 1, testutil.ToFloat64(m.denials.WithLabelValues(labels...)), 0, series)
			}
		})
	}
}

func TestOperationIndex(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)
	index := newOperationIndex(swagger, "/v1")

	tests := []struct {
		method string
		route  string
		want   string
	}{
		{method: http.MethodPost, route: "/v1/clusters/:cluster/namespaces/:namespace/instances", want: "createInstance"},
		{method: http.MethodGet, route: "/v1/clusters/:cluster/namespaces/:namespace/instances/:instance", want: "getInstance"},
		{method: http.MethodGet, route: "/v1/version", want: "versionInfo"},
		{method: http.MethodGet, route: "/v1/not-in-the-spec", want: unknownOperation},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.route, func(t *testing.T) {
			t.Parallel()

			c := echo.New().NewContext(httptest.NewRequestWithContext(context.Background(), tt.method, "/", nil), nil)
			c.SetPath(tt.route)
			assert.Equal(t, tt.want, index.of(c))
		})
	}
}

func TestMetricsHandler(t *testing.T) {
	t.Parallel()

	m := newAPIMetrics()
	m.throttled.WithLabelValues(reviewOperation).Inc()
	m.reviewDuration.WithLabelValues(reviewOperation).Observe(0.01)

	tests := []struct {
		path     string
		wantCode int
		wantBody string
	}{
		{path: "/metrics", wantCode: http.StatusOK, wantBody: `openeverest_rbac_reviews_throttled_total{operation="createSelfAccessReview"} 1`},
		{path: "/metrics", wantCode: http.StatusOK, wantBody: `openeverest_rbac_reviews_in_flight 0`},
		{path: "/metrics", wantCode: http.StatusOK, wantBody: `# TYPE openeverest_rbac_review_duration_seconds histogram`},
		{path: "/", wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.path+" "+tt.wantBody, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			m.handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, tt.path, nil))

			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.wantBody)
		})
	}
}

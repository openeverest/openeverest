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

// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package server

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/labstack/echo/v4"
	everestv1alpha1 "github.com/percona/everest-operator/api/everest/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/rest"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
)

func TestShouldAllowRequestDuringEngineUpgrade(t *testing.T) {
	lockedAt := time.Now().Format(time.RFC3339)
	t.Parallel()
	testCases := []struct {
		description string
		objs        []ctrlclient.Object
		ctxFn       func() echo.Context
		allow       bool
	}{
		{
			description: "allow all GET requests",
			ctxFn: func() echo.Context {
				return echo.New().NewContext(
					&http.Request{
						Method: http.MethodGet,
					}, nil,
				)
			},
			allow: true,
		},
		{
			description: "allow non-target paths",
			ctxFn: func() echo.Context {
				return echo.New().NewContext(
					&http.Request{
						Method: http.MethodPost,
						URL: &url.URL{
							Path: "/api/v1/namespaces/default/monitoring-instances",
						},
					}, nil,
				)
			},
			allow: true,
		},
		{
			description: "allow target paths with no namespace",
			ctxFn: func() echo.Context {
				return echo.New().NewContext(
					&http.Request{
						Method: http.MethodPost,
						URL: &url.URL{
							Path: "/api/v1/database-clusters",
						},
					}, nil,
				)
			},
			allow: true,
		},
		{
			description: "allow target path with no lock annotation",
			ctxFn: func() echo.Context {
				ctx := echo.New().NewContext(
					&http.Request{
						Method: http.MethodDelete,
						URL: &url.URL{
							Path: "/api/v1/namespaces/default/database-clusters/1234",
						},
					}, nil,
				)
				ctx.SetParamNames("namespace")
				ctx.SetParamValues("default")
				return ctx
			},
			objs: []ctrlclient.Object{
				&everestv1alpha1.DatabaseEngine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-engine",
						Namespace: "default",
					},
				},
			},
			allow: true,
		},
		{
			description: "deny request on target path with lock annotation",
			ctxFn: func() echo.Context {
				ctx := echo.New().NewContext(
					&http.Request{
						Method: http.MethodDelete,
						URL: &url.URL{
							Path: "/api/v1/namespaces/default/database-clusters/1234",
						},
					}, nil,
				)
				ctx.SetParamNames("namespace")
				ctx.SetParamValues("default")
				return ctx
			},
			objs: []ctrlclient.Object{
				&everestv1alpha1.DatabaseEngine{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-engine",
						Namespace: "default",
						Annotations: map[string]string{
							everestv1alpha1.DatabaseOperatorUpgradeLockAnnotation: lockedAt,
						},
					},
				},
			},
			allow: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			mockClient := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(tc.objs...)
			k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(mockClient.Build())
			e := EverestServer{kubeConnector: k}
			ctx := tc.ctxFn()

			allow, err := e.shouldAllowRequestDuringEngineUpgrade(ctx)
			require.NoError(t, err)
			assert.Equal(t, tc.allow, allow)
		})
	}
}

func TestKubernetesWarnings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		method      string
		warnings    []string
		err         error
		wantCode    int
		wantHeaders []string
	}{
		{
			name:   "admitted write",
			method: http.MethodPost,
			warnings: []string{
				`secret "db-creds" named by spec.userSecretRef not found`,
				"backup class nightly not found",
				`secret "db-creds" named by spec.userSecretRef not found`,
			},
			wantCode: http.StatusCreated,
			wantHeaders: []string{
				`299 - "secret \"db-creds\" named by spec.userSecretRef not found"`,
				`299 - "backup class nightly not found"`,
			},
		},
		{
			name:     "denied write",
			method:   http.MethodPatch,
			warnings: []string{"backup class nightly not found"},
			err: k8serrors.NewInvalid(
				schema.GroupKind{Group: "core.openeverest.io", Kind: "Instance"}, "my-db",
				field.ErrorList{field.Required(field.NewPath("spec", "topology", "type"), "")},
			),
			wantCode:    http.StatusUnprocessableEntity,
			wantHeaders: []string{`299 - "backup class nightly not found"`},
		},
		{
			name:     "write without warnings",
			method:   http.MethodDelete,
			wantCode: http.StatusCreated,
		},
		{
			name:     "text a header cannot carry",
			method:   http.MethodPut,
			warnings: []string{"line one\nline two", "backup class nightly not found"},
			wantCode: http.StatusCreated,
			wantHeaders: []string{
				`299 - "backup class nightly not found"`,
			},
		},
		{
			name:        "read",
			method:      http.MethodGet,
			warnings:    []string{"core.openeverest.io/v1alpha1 Instance is deprecated"},
			wantCode:    http.StatusCreated,
			wantHeaders: []string{`299 - "core.openeverest.io/v1alpha1 Instance is deprecated"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			warningHandler := kubernetes.CollectingWarningHandler{Next: rest.NoWarnings{}}
			handler := func(c echo.Context) error {
				for _, text := range tt.warnings {
					warningHandler.HandleWarningHeaderWithContext(c.Request().Context(), 299, "-", text)
				}
				if tt.err != nil {
					return tt.err
				}
				return c.JSON(http.StatusCreated, struct{}{})
			}
			e := echo.New()
			e.HTTPErrorHandler = everestErrorHandler(e.DefaultHTTPErrorHandler)
			e.Any("/", handler, kubernetesWarnings)

			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), tt.method, "/", nil))

			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Equal(t, tt.wantHeaders, rec.Header().Values("Warning"))
		})
	}
}

func TestDryRun(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)

	const instances = "/v1/clusters/main/namespaces/ns/instances"
	tests := []struct {
		name   string
		method string
		target string
		// handlerCode is what the handler answers, 200 if unset.
		handlerCode int
		wantCode    int
		// wantDryRun and wantAuthorization are how the handler's context is
		// marked.
		wantDryRun        bool
		wantAuthorization bool
		// wantError is part of the message of a rejection.
		wantError string
	}{
		{
			name:       "dryRun=All",
			method:     http.MethodPost,
			target:     instances + "?dryRun=All",
			wantCode:   http.StatusOK,
			wantDryRun: true,
		},
		{
			name:     "operation declaring dryRun, called without it",
			method:   http.MethodPatch,
			target:   instances + "/db",
			wantCode: http.StatusOK,
		},
		{
			name:     "operation not declaring dryRun",
			method:   http.MethodGet,
			target:   instances + "/db?dryRun=All",
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "dryRun=Authorization on an operation not declaring dryRun",
			method:   http.MethodGet,
			target:   instances + "/db?dryRun=Authorization",
			wantCode: http.StatusBadRequest,
		},
		{
			name:              "dryRun=Authorization, authorized",
			method:            http.MethodPost,
			target:            instances + "?dryRun=Authorization",
			handlerCode:       http.StatusCreated,
			wantCode:          http.StatusNoContent,
			wantDryRun:        true,
			wantAuthorization: true,
		},
		{
			name:              "dryRun=Authorization, denied",
			method:            http.MethodDelete,
			target:            instances + "/db?dryRun=Authorization",
			handlerCode:       http.StatusForbidden,
			wantCode:          http.StatusForbidden,
			wantDryRun:        true,
			wantAuthorization: true,
			wantError:         "Denied by the test handler",
		},
		{
			name:      "dryRun=Authorization with dryRun=All",
			method:    http.MethodPost,
			target:    instances + "?dryRun=All&dryRun=Authorization",
			wantCode:  http.StatusBadRequest,
			wantError: "The dryRun values All and Authorization can't be combined",
		},
		{
			name:      "unknown dryRun value",
			method:    http.MethodPost,
			target:    instances + "?dryRun=Everything",
			wantCode:  http.StatusBadRequest,
			wantError: `Unsupported dryRun value \"Everything\"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ran := false
			var gotDryRun, gotAuthorization bool
			handler := func(c echo.Context) error {
				ran = true
				gotDryRun = kubernetes.IsDryRun(c.Request().Context())
				gotAuthorization = handlers.IsAuthorizationDryRun(c.Request().Context())
				if tt.handlerCode == http.StatusForbidden {
					return c.JSON(tt.handlerCode, api.Error{Message: new("denied by the test handler")})
				}
				return c.JSON(cmp.Or(tt.handlerCode, http.StatusOK), map[string]string{"stored": "yes"})
			}
			e := echo.New()
			g := e.Group("/v1", dryRun(swagger, "/v1"))
			g.GET("/clusters/:cluster/namespaces/:namespace/instances/:instance", handler)
			g.POST("/clusters/:cluster/namespaces/:namespace/instances", handler)
			g.PATCH("/clusters/:cluster/namespaces/:namespace/instances/:instance", handler)
			g.DELETE("/clusters/:cluster/namespaces/:namespace/instances/:instance", handler)

			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), tt.method, tt.target, nil))

			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.wantError)
			if tt.wantCode == http.StatusBadRequest {
				assert.False(t, ran, "the handler must not run")
				return
			}
			require.True(t, ran)
			assert.Equal(t, tt.wantDryRun, gotDryRun, "dry run")
			assert.Equal(t, tt.wantAuthorization, gotAuthorization, "authorization dry run")
			if tt.wantCode == http.StatusNoContent {
				assert.Empty(t, rec.Body.String())
				assert.Empty(t, rec.Header().Get(echo.HeaderContentType))
			}
		})
	}
}

// TestDryRunDecidedForEveryWrite makes every write declare the dryRun
// parameter with both of its values, and checks the dryRun middleware runs
// each value as what it is on every write's route. A write is any operation
// but a GET that takes the caller's credentials: the session endpoints,
// which declare no security, have no caller to authorize and store no
// resource.
func TestDryRunDecidedForEveryWrite(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)

	type write struct {
		method, route, operation string
	}
	var writes []write
	var undeclared []string
	for path, item := range swagger.Paths.Map() {
		for method, op := range item.Operations() {
			if method == http.MethodGet || (op.Security != nil && len(*op.Security) == 0) {
				continue
			}
			param := op.Parameters.GetByInAndName(openapi3.ParameterInQuery, "dryRun")
			if param == nil {
				undeclared = append(undeclared, op.OperationID)
				continue
			}
			assert.ElementsMatch(t,
				[]any{string(api.DryRunAll), string(api.DryRunAuthorization)},
				param.Schema.Value.Enum,
				"%s must take both dryRun values", op.OperationID,
			)
			writes = append(writes, write{method: method, route: "/v1" + pathParam.ReplaceAllString(path, ":$1"), operation: op.OperationID})
		}
	}
	slices.Sort(undeclared)
	assert.Empty(t, undeclared, "writes that don't declare dryRun")
	require.NotEmpty(t, writes)

	e := echo.New()
	g := e.Group("", dryRun(swagger, "/v1"))
	marks := make(map[string][2]bool)
	for _, w := range writes {
		g.Add(w.method, w.route, func(c echo.Context) error {
			ctx := c.Request().Context()
			marks[c.Request().Method+" "+c.Path()+" "+c.QueryParam("dryRun")] = [2]bool{
				kubernetes.IsDryRun(ctx), handlers.IsAuthorizationDryRun(ctx),
			}
			return c.NoContent(http.StatusOK)
		})
	}
	for _, w := range writes {
		target := strings.NewReplacer(":", "").Replace(w.route)
		for value, want := range map[api.DryRun][2]bool{
			api.DryRunAll:           {true, false},
			api.DryRunAuthorization: {true, true},
		} {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), w.method, target+"?dryRun="+string(value), nil))
			assert.Less(t, rec.Code, http.StatusBadRequest, "%s with dryRun=%s", w.operation, value)
			assert.Equal(t, want, marks[w.method+" "+w.route+" "+string(value)], "%s with dryRun=%s: dry run, authorization dry run", w.operation, value)
		}
	}
}

func TestRequestBodyLimit(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)
	const testLimit int64 = 128

	newServer := func(handler echo.HandlerFunc) *echo.Echo {
		e := echo.New()
		e.HTTPErrorHandler = everestErrorHandler(e.DefaultHTTPErrorHandler)
		g := e.Group("/v1", requestBodyLimit(testLimit), requestValidator(swagger))
		g.POST("/auth/token", handler)
		return e
	}

	okHandler := func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	}

	t.Run("rejects declared Content-Length over limit before handler runs", func(t *testing.T) {
		t.Parallel()
		called := false
		e := newServer(func(c echo.Context) error {
			called = true
			return c.NoContent(http.StatusOK)
		})
		payload := `{"grant_type":"password","username":"a","password":"` + strings.Repeat("x", int(testLimit)) + `"}`
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/auth/token", strings.NewReader(payload))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		assert.False(t, called)
	})

	t.Run("rejects chunked body over limit during OpenAPI validation with 413", func(t *testing.T) {
		t.Parallel()
		called := false
		e := newServer(func(c echo.Context) error {
			called = true
			return c.NoContent(http.StatusOK)
		})
		payload := `{"grant_type":"password","username":"a","password":"` + strings.Repeat("x", int(testLimit)) + `"}`
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/auth/token", bytes.NewReader([]byte(payload)))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		// Simulate chunked transfer / unknown Content-Length.
		req.ContentLength = -1
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		assert.False(t, called)
	})

	t.Run("allows valid JSON body within limit", func(t *testing.T) {
		t.Parallel()
		e := newServer(okHandler)
		payload := `{"grant_type":"password","username":"admin","password":"secret"}`
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/auth/token", strings.NewReader(payload))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("maps direct handler MaxBytesError to 413", func(t *testing.T) {
		t.Parallel()
		e := echo.New()
		e.HTTPErrorHandler = everestErrorHandler(e.DefaultHTTPErrorHandler)
		e.POST("/raw", func(c echo.Context) error {
			_, err := io.ReadAll(c.Request().Body)
			return err
		}, requestBodyLimit(testLimit))
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/raw", strings.NewReader(strings.Repeat("x", int(testLimit)+1)))
		req.ContentLength = -1
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	})
}

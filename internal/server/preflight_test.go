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
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/internal/server/handlers/preflight"
	rbachandler "github.com/openeverest/openeverest/v2/internal/server/handlers/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/inflight"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// preflightPolicy grants alice everything, bob only reading instances,
// carol creating instances without the objects an instance may refer to,
// and dave what carol has, the monitoring destination pmm and reading, but
// not using, the Secret creds.
const preflightPolicy = `p, role:admin, *, *, *
p, role:admin, *, *, */*
p, role:admin, *, *, */*/*
g, alice, role:admin
p, role:reader, instances, read, main/*/*
g, bob, role:reader
p, role:creator, instances, create, main/ns/*
g, carol, role:creator
p, role:secret-reader, monitoring-destinations, read, main/ns/pmm
p, role:secret-reader, secrets, read, main/ns/creds
g, dave, role:creator
g, dave, role:secret-reader`

// heldInstance is the instance whose read the fixture holds until released.
const heldInstance = "held"

// writeTrap is the handler after the preflight handler. A write it receives
// is recorded; a read answers not found, except a held one.
type writeTrap struct {
	*handlers.MockHandler

	mu     sync.Mutex
	writes []string
	// started reports each held request once it is held; release ends them.
	started chan struct{}
	release chan struct{}
}

func newWriteTrap(t *testing.T) *writeTrap {
	t.Helper()
	trap := &writeTrap{
		MockHandler: handlers.NewMockHandler(t),
		started:     make(chan struct{}),
		release:     make(chan struct{}),
	}
	for method := range reflect.TypeFor[handlers.Handler]().Methods() {
		if method.Name == "SetNext" {
			continue
		}
		matchers := make([]any, method.Type.NumIn())
		for j := range matchers {
			matchers[j] = mock.Anything
		}
		results := make([]any, method.Type.NumOut())
		call := trap.On(method.Name, matchers...).Maybe()
		if strings.HasPrefix(method.Name, "Get") || strings.HasPrefix(method.Name, "List") || strings.HasPrefix(method.Name, "Watch") {
			results[len(results)-1] = k8serrors.NewNotFound(schema.GroupResource{Resource: method.Name}, "")
			call.Return(results...)
			if method.Name == "GetInstance" {
				call.Run(func(args mock.Arguments) {
					if args.String(3) == heldInstance {
						trap.started <- struct{}{}
						<-trap.release
					}
				})
			}
			continue
		}
		name := method.Name
		call.Return(results...).Run(func(args mock.Arguments) {
			write := name
			if handlers.IsAuthorizationDryRun(args.Get(0).(context.Context)) { //nolint:forcetypeassert // every handler method takes the context first
				write += " (authorization dry run)"
			}
			trap.mu.Lock()
			defer trap.mu.Unlock()
			trap.writes = append(trap.writes, write)
		})
	}
	return trap
}

func (trap *writeTrap) reached() []string {
	trap.mu.Lock()
	defer trap.mu.Unlock()
	return slices.Clone(trap.writes)
}

// preflightFixture is the API with its middlewares in production order, the
// real RBAC and preflight handlers, and a writeTrap after them.
type preflightFixture struct {
	echo    *echo.Echo
	metrics *apiMetrics
	trap    *writeTrap
}

// preflightSpec is the API spec and its request validator, built once: a
// validator builds a router for every operation, which is slow under -race.
var preflightSpec = sync.OnceValues(func() (*openapi3.T, echo.MiddlewareFunc) { //nolint:gochecknoglobals // a cache shared by the tests
	swagger, err := api.GetSpec()
	if err != nil {
		panic(err)
	}
	return swagger, requestValidator(swagger)
})

func newPreflightFixture(t *testing.T, limit int) *preflightFixture {
	t.Helper()

	swagger, validator := preflightSpec()

	rbacConfigMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
		Data:       map[string]string{"enabled": "true", "policy.csv": preflightPolicy},
	}
	client := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(rbacConfigMap).Build()
	kc := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(client)
	authorizer, err := rbac.NewAuthorizer(t.Context(), kc, zap.NewNop().Sugar())
	require.NoError(t, err)

	log := zap.NewNop().Sugar()
	f := &preflightFixture{echo: echo.New(), metrics: newAPIMetrics(), trap: newWriteTrap(t)}
	s := &EverestServer{l: log, handler: newHandlerChain(rbachandler.New(log, authorizer), preflight.New(), f.trap)}
	f.echo.HTTPErrorHandler = everestErrorHandler(f.echo.DefaultHTTPErrorHandler)
	index := newOperationIndex(swagger, "/v1")
	g := f.echo.Group("/v1",
		validator,
		authenticateTestUser,
		pinPolicySnapshot(authorizer, zap.NewNop().Sugar()),
		countDenials(f.metrics, index),
		limitInFlightPerCaller(inflight.New(limit), index, []string{reviewOperation}, f.metrics),
		dryRun(swagger, "/v1"),
	)
	api.RegisterHandlers(g, s)
	return f
}

func (f *preflightFixture) serve(ctx context.Context, user, method, target, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set(echo.HeaderContentType, contentType)
	}
	req.Header.Set(testUserHeader, user)
	rec := httptest.NewRecorder()
	f.echo.ServeHTTP(rec, req)
	return rec
}

// causeFields returns the fields of the causes of the 403 rec.
func causeFields(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var body struct {
		Causes []struct {
			Field string `json:"field"`
		} `json:"causes"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	fields := make([]string, 0, len(body.Causes))
	for _, cause := range body.Causes {
		fields = append(fields, cause.Field)
	}
	return fields
}

// apiWrite is a write the API spec declares.
type apiWrite struct {
	operation   string
	method      string
	target      string
	contentType string
	// partial is a body the operation's schema rejects for missing a
	// required property, or "" if no body can.
	partial string
}

// apiWrites returns every write of the API: every operation but a GET that
// takes the caller's credentials.
func apiWrites(t *testing.T) []apiWrite {
	t.Helper()

	swagger, _ := preflightSpec()

	params := strings.NewReplacer("{cluster}", "main", "{namespace}", "ns")
	var writes []apiWrite
	for path, item := range swagger.Paths.Map() {
		for method, op := range item.Operations() {
			if method == http.MethodGet || (op.Security != nil && len(*op.Security) == 0) {
				continue
			}
			w := apiWrite{
				operation: op.OperationID,
				method:    method,
				target:    "/v1" + pathParam.ReplaceAllString(params.Replace(path), "x"),
			}
			if op.RequestBody != nil {
				for contentType, content := range op.RequestBody.Value.Content {
					w.contentType = contentType
					if partial := missingRequired(content.Schema.Value, make(map[*openapi3.Schema]bool)); partial != nil {
						body, err := json.Marshal(partial)
						require.NoError(t, err)
						w.partial = string(body)
					}
				}
			}
			writes = append(writes, w)
		}
	}
	require.NotEmpty(t, writes)
	return writes
}

// missingRequired returns the smallest object schema rejects for missing a
// required property, or nil if schema requires none.
func missingRequired(schema *openapi3.Schema, seen map[*openapi3.Schema]bool) map[string]any {
	if seen[schema] {
		return nil
	}
	seen[schema] = true
	if len(schema.Required) > 0 {
		return make(map[string]any)
	}
	names := make([]string, 0, len(schema.Properties))
	for name := range schema.Properties {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		property := schema.Properties[name].Value
		if property == nil || !property.Type.Is(openapi3.TypeObject) {
			continue
		}
		if inner := missingRequired(property, seen); inner != nil {
			return map[string]any{name: inner}
		}
	}
	return nil
}

// TestAuthorizationDryRunOfEveryWrite sends every write of the API as an
// authorization dry run with an empty body: it is authorized and answered
// 204, or fails on a read, and never reaches a handler after the preflight
// handler.
func TestAuthorizationDryRunOfEveryWrite(t *testing.T) {
	t.Parallel()

	for _, w := range apiWrites(t) {
		t.Run(w.operation, func(t *testing.T) {
			t.Parallel()

			f := newPreflightFixture(t, 8)
			body := ""
			if w.contentType != "" {
				body = "{}"
			}
			rec := f.serve(t.Context(), "alice", w.method, w.target+"?dryRun=Authorization", w.contentType, body)

			assert.Empty(t, f.trap.reached(), "a write ran")
			if w.method == http.MethodPost {
				// A create reads nothing to be authorized, so it is
				// authorized unless the empty body lacks a field its check
				// is keyed on, such as the instance a restore targets.
				if rec.Code == http.StatusForbidden {
					assert.NotContains(t, causeFields(t, rec), "", "only a missing body field may deny alice: %s", rec.Body.String())
					return
				}
				assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
				assert.Empty(t, rec.Body.String())
				return
			}
			// An update or delete reads the stored object first, which
			// the trap answers not found.
			assert.Contains(t, []int{http.StatusNoContent, http.StatusNotFound, http.StatusForbidden}, rec.Code, rec.Body.String())
		})
	}
}

// TestNoWriteRunsWithRelaxedValidation sends every write whose body can miss
// a required property with such a body: only an authorization dry run is
// validated with `required` relaxed, and it never writes; the write itself
// and its dryRun=All are rejected before they reach a handler.
func TestNoWriteRunsWithRelaxedValidation(t *testing.T) {
	t.Parallel()

	tested := 0
	for _, w := range apiWrites(t) {
		if w.partial == "" {
			continue
		}
		tested++
		for _, query := range []string{"", "?dryRun=All", "?dryRun=Authorization", "?dryRun=All&dryRun=Authorization"} {
			t.Run(w.operation+query, func(t *testing.T) {
				t.Parallel()

				f := newPreflightFixture(t, 8)
				rec := f.serve(t.Context(), "alice", w.method, w.target+query, w.contentType, w.partial)

				assert.Empty(t, f.trap.reached(), "a write ran")
				if query == "?dryRun=Authorization" {
					assert.NotEqual(t, http.StatusBadRequest, rec.Code, rec.Body.String())
					return
				}
				assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			})
		}
	}
	// Creates of instances, backups, restores and presets at least.
	assert.GreaterOrEqual(t, tested, 4, "writes whose body can miss a required property")
}

// TestAuthorizationDryRunDenied checks a denied authorization dry run is
// answered with every cause, as the write would be, and counted as a
// preflight denial.
func TestAuthorizationDryRunDenied(t *testing.T) {
	t.Parallel()

	const instances = "/v1/clusters/main/namespaces/ns/instances"
	// A partial instance: no provider, no components.
	const partial = `{"metadata": {"name": "db"}, "spec": {"userSecretRef": {"name": "creds"},` +
		` "monitoring": {"destinations": [{"destinationRef": {"name": "pmm"}}]}}}`

	tests := []struct {
		name   string
		user   string
		target string
		body   string
		// wantCode is the answer; wantCauses the fields of its causes, and
		// wantSeries the denials counted, as code,operation,prechecked,preflight.
		wantCode   int
		wantCauses []string
		wantSeries []string
	}{
		{
			name:       "no create grant",
			user:       "bob",
			target:     instances + "?dryRun=Authorization",
			body:       `{"metadata": {"name": "db"}}`,
			wantCode:   http.StatusForbidden,
			wantCauses: []string{""},
			wantSeries: []string{"MissingPermission,createInstance,none,true"},
		},
		{
			name:       "every reference the partial body names",
			user:       "carol",
			target:     instances + "?dryRun=Authorization",
			body:       partial,
			wantCode:   http.StatusForbidden,
			wantCauses: []string{"spec.monitoring.destinations[0].destinationRef.name", "spec.userSecretRef.name"},
			wantSeries: []string{"ReferenceNotPermitted,createInstance,none,true"},
		},
		{
			// read returns no Secret data, so the dry run, like the write,
			// needs use on the user secret.
			name:       "a readable user secret still needs use",
			user:       "dave",
			target:     instances + "?dryRun=Authorization",
			body:       partial,
			wantCode:   http.StatusForbidden,
			wantCauses: []string{"spec.userSecretRef.name"},
			wantSeries: []string{"ReferenceNotPermitted,createInstance,none,true"},
		},
		{
			name:     "the same body is not a valid write",
			user:     "carol",
			target:   instances + "?dryRun=All",
			body:     partial,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "authorized",
			user:     "alice",
			target:   instances + "?dryRun=Authorization",
			body:     partial,
			wantCode: http.StatusNoContent,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newPreflightFixture(t, 8)
			rec := f.serve(t.Context(), tt.user, http.MethodPost, tt.target, echo.MIMEApplicationJSON, tt.body)

			require.Equal(t, tt.wantCode, rec.Code, rec.Body.String())
			assert.Empty(t, f.trap.reached(), "a write ran")
			if tt.wantCauses != nil {
				assert.ElementsMatch(t, tt.wantCauses, causeFields(t, rec))
			}
			assert.Equal(t, len(tt.wantSeries), testutil.CollectAndCount(f.metrics.denials))
			for _, series := range tt.wantSeries {
				labels := strings.Split(series, ",")
				assert.InDelta(t, 1, testutil.ToFloat64(f.metrics.denials.WithLabelValues(labels...)), 0, series)
			}
		})
	}
}

// TestAuthorizationDryRunSharesReviewLimit holds one request of alice's in
// flight, at a limit of one: her next review or authorization dry run is
// refused, as on the routes the API serves them on, while her writes and
// bob's requests are not.
func TestAuthorizationDryRunSharesReviewLimit(t *testing.T) {
	t.Parallel()

	const (
		instance = "/v1/clusters/main/namespaces/ns/instances/" + heldInstance
		reviews  = "/v1/self-access-reviews"
		create   = "/v1/clusters/main/namespaces/ns/instances"
		review   = `{"items": [{"id": "a", "operation": "listInstances"}]}`
	)
	type request struct {
		user, method, target, body string
	}
	// held is an authorization dry run of an update, held while the RBAC
	// handler reads the instance it changes.
	held := request{user: "alice", method: http.MethodPut, target: instance + "?dryRun=Authorization", body: `{}`}

	tests := []struct {
		name          string
		next          request
		wantCode      int
		wantThrottled string
	}{
		{
			name:          "a review",
			next:          request{user: "alice", method: http.MethodPost, target: reviews, body: review},
			wantCode:      http.StatusTooManyRequests,
			wantThrottled: reviewOperation,
		},
		{
			name:          "another authorization dry run",
			next:          request{user: "alice", method: http.MethodPost, target: create + "?dryRun=Authorization", body: `{}`},
			wantCode:      http.StatusTooManyRequests,
			wantThrottled: "createInstance",
		},
		{
			name:     "a dry run of the write",
			next:     request{user: "alice", method: http.MethodDelete, target: create + "/db?dryRun=All"},
			wantCode: http.StatusNoContent,
		},
		{
			name:     "another user",
			next:     request{user: "bob", method: http.MethodPost, target: create + "?dryRun=Authorization", body: `{}`},
			wantCode: http.StatusForbidden,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newPreflightFixture(t, 1)
			done := make(chan *httptest.ResponseRecorder)
			go func() {
				done <- f.serve(context.WithoutCancel(t.Context()), held.user, held.method, held.target, echo.MIMEApplicationJSON, held.body)
			}()
			<-f.trap.started

			rec := f.serve(t.Context(), tt.next.user, tt.next.method, tt.next.target, echo.MIMEApplicationJSON, tt.next.body)
			close(f.trap.release)
			heldRec := <-done

			assert.Equal(t, tt.wantCode, rec.Code, rec.Body.String())
			assert.Equal(t, http.StatusNotFound, heldRec.Code, "the held request: %s", heldRec.Body.String())
			if tt.wantThrottled == "" {
				assert.Equal(t, 0, testutil.CollectAndCount(f.metrics.throttled))
				return
			}
			assert.Equal(t, "1", rec.Header().Get("Retry-After"))
			assert.InDelta(t, 1, testutil.ToFloat64(f.metrics.throttled.WithLabelValues(tt.wantThrottled)), 0)
		})
	}
}

func TestRelaxRequired(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)
	instance := swagger.Paths.Find("/clusters/{cluster}/namespaces/{namespace}/instances").Post.RequestBody.Value.Content.Get("application/json").Schema.Value
	required := slices.Clone(instance.Required)
	require.NotEmpty(t, required, "the instance schema must require something for this test")

	relaxed := relaxRequired(swagger)
	relaxedInstance := relaxed.Paths.Find("/clusters/{cluster}/namespaces/{namespace}/instances").Post.RequestBody.Value.Content.Get("application/json").Schema.Value

	assert.Empty(t, relaxedInstance.Required)
	assert.Equal(t, required, instance.Required, "the spec itself is not changed")
	empty := make(map[string]any)
	require.NoError(t, relaxedInstance.VisitJSON(empty))
	require.Error(t, instance.VisitJSON(empty))
	assert.Error(t, relaxedInstance.VisitJSON(map[string]any{"metadata": "not an object"}), "types are still checked")
}

// TestServerChainStopsAuthorizationDryRuns checks the handler chain the
// server builds: an authorization dry run stops after RBAC, and the same
// write otherwise reaches Kubernetes.
func TestServerChainStopsAuthorizationDryRuns(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		ctx         func(context.Context) context.Context
		wantDeleted bool
	}{
		{name: "authorization dry run", ctx: handlers.WithAuthorizationDryRun},
		{name: "write", ctx: func(ctx context.Context) context.Context { return ctx }, wantDeleted: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rbacConfigMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
				Data:       map[string]string{"enabled": "true", "policy.csv": preflightPolicy},
			}
			settings := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "ns",
					Name:      "settings",
					Labels:    map[string]string{common.OpenEverestManagedLabel: "true"},
				},
			}
			client := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(rbacConfigMap, settings).Build()
			log := zap.NewNop().Sugar()
			kc := kubernetes.NewEmpty(log, "test-ns").WithKubernetesClient(client)
			authorizer, err := rbac.NewAuthorizer(t.Context(), kc, log)
			require.NoError(t, err)
			e := &EverestServer{l: log, authorizer: authorizer}
			require.NoError(t, e.setupHandlers(log, kc))

			claims := jwt.MapClaims{"sub": "alice", "iss": session.SessionManagerClaimsIssuer}
			require.NoError(t, e.handler.DeleteConfigMap(tt.ctx(withToken(t.Context(), claims)), "main", "ns", "settings"))

			err = client.Get(t.Context(), ctrlclient.ObjectKeyFromObject(settings), &corev1.ConfigMap{})
			if tt.wantDeleted {
				assert.True(t, k8serrors.IsNotFound(err), "the write must reach Kubernetes: %v", err)
				return
			}
			assert.NoError(t, err, "an authorization dry run must not reach Kubernetes")
		})
	}
}

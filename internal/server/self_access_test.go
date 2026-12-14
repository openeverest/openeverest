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
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	apicommon "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	k8shandler "github.com/openeverest/openeverest/v2/internal/server/handlers/k8s"
	rbachandler "github.com/openeverest/openeverest/v2/internal/server/handlers/rbac"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// reviewBody returns a review request with n items, the first expanded of
// which set expand.
func reviewBody(n, expanded int) string {
	items := make([]string, 0, n)
	for i := range n {
		expand := ""
		if i < expanded {
			expand = `, "expand": "namespace"`
		}
		items = append(items, fmt.Sprintf(`{"id": "%d", "operation": "listInstances", "params": {"cluster": "main"}%s}`, i, expand))
	}
	return `{"items": [` + strings.Join(items, ",") + `]}`
}

// newReviewServer returns an echo server that answers reviews through the
// OpenAPI validator and the handler chain, RBAC included, for alice, who
// holds policy, on a cluster holding objects.
func newReviewServer(t *testing.T, policy string, objects ...ctrlclient.Object) *echo.Echo {
	t.Helper()
	swagger, err := api.GetSpec()
	require.NoError(t, err)

	log := zap.NewNop().Sugar()
	kc := kubernetes.NewEmpty(log, "test-ns").WithKubernetesClient(fakeclient.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
			Data:       map[string]string{"enabled": "true", "policy.csv": policy},
		}).
		WithObjects(objects...).
		Build(),
	)
	authorizer, err := rbac.NewAuthorizer(t.Context(), kc, log)
	require.NoError(t, err)

	s := &EverestServer{l: log, handler: newHandlerChain(rbachandler.New(log, authorizer), valhandler.New(log, nil), k8shandler.New(log, kc, ""))}
	e := echo.New()
	e.HTTPErrorHandler = everestErrorHandler(e.DefaultHTTPErrorHandler)
	signedIn := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			token := &jwt.Token{Claims: jwt.MapClaims{"sub": "alice", "iss": "test"}}
			ctx := context.WithValue(c.Request().Context(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
	v1 := e.Group("/v1", signedIn, requestValidator(swagger))
	v1.POST("/self-access-reviews", func(c echo.Context) error {
		return s.CreateSelfAccessReview(c, api.CreateSelfAccessReviewParams{})
	})
	v1.GET("/clusters/:cluster/namespaces", func(c echo.Context) error {
		return s.ListNamespaces(c, c.Param("cluster"))
	})
	return e
}

func postReview(t *testing.T, e *echo.Echo, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/self-access-reviews", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

// TestCreateSelfAccessReview checks that a malformed review request is
// answered 400, and any other 200 with every item answered.
func TestCreateSelfAccessReview(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		body     string
		wantCode int
		// wantError is part of the message of the error.
		wantError string
		wantItems int
	}{
		{
			name:      "within the caps",
			body:      reviewBody(256, 4),
			wantCode:  http.StatusOK,
			wantItems: 256,
		},
		{
			name:      "an unknown operation is not malformed",
			body:      `{"items": [{"id": "a", "operation": "noSuchOperation", "params": {"anything": "x"}, "expand": "galaxy"}]}`,
			wantCode:  http.StatusOK,
			wantItems: 1,
		},
		{
			name:     "more than 256 items",
			body:     reviewBody(257, 0),
			wantCode: http.StatusBadRequest,
		},
		{
			name:      "more than 4 items set expand",
			body:      reviewBody(5, 5),
			wantCode:  http.StatusBadRequest,
			wantError: "5 items set expand, at most 4 may",
		},
		{
			name:      "an ID used twice",
			body:      `{"items": [{"id": "a", "operation": "listInstances"}, {"id": "a", "operation": "listClusters"}]}`,
			wantCode:  http.StatusBadRequest,
			wantError: `id \"a\" is used by an earlier item`,
		},
		{
			name:     "an item without an operation",
			body:     `{"items": [{"id": "a"}]}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "no items",
			body:     `{}`,
			wantCode: http.StatusBadRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := postReview(t, newReviewServer(t, ""), tt.body)
			assert.Equal(t, tt.wantCode, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tt.wantError)
			if tt.wantCode != http.StatusOK {
				return
			}
			var got api.SelfAccessReview
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Len(t, got.Items, tt.wantItems)
		})
	}
}

// TestCreateSelfAccessReview_Answers checks the answers a request gets
// through the whole chain, as JSON.
func TestCreateSelfAccessReview_Answers(t *testing.T) {
	t.Parallel()

	// The create items are the example of the endpoint's description.
	policy := `p, role:dev, instances, create, prod/dev/*
p, role:dev, backups, create, prod/dev/team-*
p, role:dev, backups, delete, prod/dev/db1
g, alice, role:dev`
	body := `{"items": [
		{"id": "create", "operation": "createInstance", "params": {"cluster": "prod", "namespace": "dev"}},
		{"id": "named", "operation": "createInstance", "params": {"cluster": "prod", "namespace": "dev", "name": "team-a"}},
		{"id": "form", "operation": "createInstance", "params": {"cluster": "prod", "namespace": "dev", "name": "db1"}},
		{"id": "row", "operation": "deleteBackup", "params": {"cluster": "prod", "namespace": "dev", "backup": "nightly-1", "instance": "db2"}},
		{"id": "mine", "operation": "deleteBackup", "params": {"cluster": "prod", "namespace": "dev", "backup": "nightly-2", "instance": "db1"}},
		{"id": "external", "operation": "deleteBackup", "params": {"cluster": "prod", "namespace": "dev", "backup": "imported", "storage": "s3"}},
		{"id": "plugin", "operation": "noSuchOperation", "params": {"cluster": "prod"}}
	]}`
	rec := postReview(t, newReviewServer(t, policy), body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	want := `{"items": [
		{"id": "create", "scope": "all", "create": {"mode": "full", "names": "any"}, "conditions": [
			{"reason": "MissingPermission", "message": "missing backups:create:prod/dev/*", "field": "spec.backup.storages", "scope": "some",
				"required": [{"resource": "backups", "action": "create", "cluster": "prod", "namespace": "dev", "name": "*"}]},
			{"reason": "MissingPermission", "message": "missing backups:create:prod/dev/*", "field": "spec.backup.volumeSnapshot", "scope": "some",
				"required": [{"resource": "backups", "action": "create", "cluster": "prod", "namespace": "dev", "name": "*"}]},
			{"reason": "MissingPermission", "message": "missing restores:create:prod/dev/*", "field": "spec.dataSource", "scope": "none",
				"required": [{"resource": "restores", "action": "create", "cluster": "prod", "namespace": "dev", "name": "*"}]}
		]},
		{"id": "named", "decision": "conditional", "conditions": [
			{"reason": "MissingPermission", "message": "missing restores:create:prod/dev/team-a", "field": "spec.dataSource",
				"required": [{"resource": "restores", "action": "create", "cluster": "prod", "namespace": "dev", "name": "team-a"}]}
		]},
		{"id": "form", "decision": "conditional", "conditions": [
			{"reason": "MissingPermission", "message": "missing backups:create:prod/dev/db1", "field": "spec.backup.storages",
				"required": [{"resource": "backups", "action": "create", "cluster": "prod", "namespace": "dev", "name": "db1"}]},
			{"reason": "MissingPermission", "message": "missing backups:create:prod/dev/db1", "field": "spec.backup.volumeSnapshot",
				"required": [{"resource": "backups", "action": "create", "cluster": "prod", "namespace": "dev", "name": "db1"}]},
			{"reason": "MissingPermission", "message": "missing restores:create:prod/dev/db1", "field": "spec.dataSource",
				"required": [{"resource": "restores", "action": "create", "cluster": "prod", "namespace": "dev", "name": "db1"}]}
		]},
		{"id": "row", "decision": "denied", "reasons": [
			{"reason": "MissingPermission", "message": "missing backups:delete:prod/dev/db2",
				"required": [{"resource": "backups", "action": "delete", "cluster": "prod", "namespace": "dev", "name": "db2"}]}
		]},
		{"id": "mine", "decision": "allowed"},
		{"id": "external", "scope": "some"},
		{"id": "plugin", "decision": "error", "error": {"reason": "InvalidRequest", "field": "operation", "message": "unknown operation \"noSuchOperation\""}}
	]}`
	assert.JSONEq(t, want, rec.Body.String())
}

// TestCreateSelfAccessReview_PresetCopy checks the answers to copies of
// presets through the whole chain, which reads the presets from the
// cluster.
func TestCreateSelfAccessReview_PresetCopy(t *testing.T) {
	t.Parallel()

	policy := `p, role:preset, instances, create-from-preset, main/presets/*
p, role:preset, instance-presets, read, main/presets/small
p, role:preset, instance-presets, read, main/presets/gone
g, alice, role:preset`
	preset := func(name string) *corev1alpha1.InstancePreset {
		return &corev1alpha1.InstancePreset{
			ObjectMeta: metav1.ObjectMeta{Namespace: "presets", Name: name},
			Spec: corev1alpha1.InstancePresetSpec{InstanceSpec: corev1alpha1.InstanceSpec{
				ProviderRef: apicommon.ObjectRef{Name: "mysql"},
			}},
		}
	}
	body := `{"items": [
		{"id": "card", "operation": "createInstance", "params": {"cluster": "main", "namespace": "presets", "name": "db1", "instancePreset": "small"}},
		{"id": "gone", "operation": "createInstance", "params": {"cluster": "main", "namespace": "presets", "name": "db1", "instancePreset": "gone"}},
		{"id": "hidden", "operation": "createInstance", "params": {"cluster": "main", "namespace": "presets", "name": "db1", "instancePreset": "large"}}
	]}`
	rec := postReview(t, newReviewServer(t, policy, preset("small"), preset("large")), body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	want := `{"items": [
		{"id": "card", "decision": "conditional", "conditions": [
			{"reason": "MissingPermission", "message": "missing instances:create:main/presets/db1",
				"required": [{"resource": "instances", "action": "create", "cluster": "main", "namespace": "presets", "name": "db1"}]}
		]},
		{"id": "gone", "decision": "denied", "reasons": [
			{"reason": "NotFoundOrDenied", "message": "not found, or not permitted", "field": "metadata.annotations[openeverest.io/instance-preset]"}
		]},
		{"id": "hidden", "decision": "denied", "reasons": [
			{"reason": "ReferenceNotPermitted", "message": "missing instance-presets:read:main/presets/large", "field": "metadata.annotations[openeverest.io/instance-preset]",
				"required": [{"resource": "instance-presets", "action": "read", "cluster": "main", "namespace": "presets", "name": "large"}]}
		]}
	]}`
	assert.JSONEq(t, want, rec.Body.String())
}

// reviewJourneyObjects are the main cluster of the journeys, the one
// newReviewServer serves: the namespaces default, team-a, team-b and
// empty; default holds alice's my-db and another instance, team-a the
// instance preset small, and team-b an instance.
func reviewJourneyObjects() []ctrlclient.Object {
	namespace := func(name string) ctrlclient.Object {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	}
	spec := corev1alpha1.InstanceSpec{ProviderRef: apicommon.ObjectRef{Name: "mysql"}, Version: "8.0"}
	instance := func(namespace, name string) ctrlclient.Object {
		return &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: spec}
	}
	return []ctrlclient.Object{
		namespace("default"), namespace("team-a"), namespace("team-b"), namespace("empty"),
		instance("default", "my-db"), instance("default", "other-db"), instance("team-b", "db1"),
		&corev1alpha1.InstancePreset{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "small"},
			Spec:       corev1alpha1.InstancePresetSpec{InstanceSpec: spec},
		},
	}
}

// listJourneyNamespaces returns the namespaces of the main cluster the
// caller of e may read, as the UI lists them.
func listJourneyNamespaces(t *testing.T, e *echo.Echo) []string {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/main/namespaces", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var namespaces []string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &namespaces))
	slices.Sort(namespaces)
	return namespaces
}

// reviewEach asks item, with namespace bound to each of namespaces, and
// returns the answers by namespace.
func reviewEach(t *testing.T, e *echo.Echo, operation string, params map[string]string, namespaces []string) map[string]api.SelfAccessReviewAnswer {
	t.Helper()
	items := make([]api.SelfAccessReviewItem, 0, len(namespaces))
	for _, namespace := range namespaces {
		p := maps.Clone(params)
		p["namespace"] = namespace
		items = append(items, api.SelfAccessReviewItem{Id: namespace, Operation: operation, Params: &p})
	}
	body, err := json.Marshal(api.SelfAccessReviewRequest{Items: items})
	require.NoError(t, err)
	rec := postReview(t, e, string(body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got api.SelfAccessReview
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	out := make(map[string]api.SelfAccessReviewAnswer, len(got.Items))
	for _, answer := range got.Items {
		out[answer.Id] = answer
	}
	return out
}

// The single-instance user of spec 013 §4.9, with namespaces:read on her
// instance's namespace, finds it: the UI lists the namespaces she may
// read and asks about each (openeverest#3819).
func TestCreateSelfAccessReview_SingleInstanceJourney(t *testing.T) {
	t.Parallel()

	policy := `p, alice, clusters, read, main
p, alice, namespaces, read, main/default
p, alice, instances, read, main/default/my-db
p, alice, instances, read-connection, main/default/my-db`
	e := newReviewServer(t, policy, reviewJourneyObjects()...)

	namespaces := listJourneyNamespaces(t, e)
	assert.Equal(t, []string{"default"}, namespaces)

	list := reviewEach(t, e, "listInstances", map[string]string{"cluster": "main"}, namespaces)
	// A list is a scope over its rows: some, as she may read one of them.
	assert.Equal(t, api.SelfAccessReviewAnswerScopeSome, deref(list["default"].Scope), "%+v", list["default"].Error)

	create := reviewEach(t, e, "createInstance", map[string]string{"cluster": "main"}, namespaces)
	assert.Equal(t, &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModeNone}, create["default"].Create, "she may create nothing")
}

// The preset-only deployer of spec 013 §4.9, with namespaces:read, reaches
// the exact-preset flow: where it may read a preset the create mode is
// presetOnly, and its copy of the preset is conditional (openeverest#3819).
func TestCreateSelfAccessReview_PresetOnlyJourney(t *testing.T) {
	t.Parallel()

	policy := `p, role:deployer, clusters, read, *
p, role:deployer, namespaces, read, */*
p, role:deployer, instance-presets, read, */*/*
p, role:deployer, instances, read, */*/*
p, role:deployer, instances, create-from-preset, */*/*
g, alice, role:deployer`
	e := newReviewServer(t, policy, reviewJourneyObjects()...)

	namespaces := listJourneyNamespaces(t, e)
	assert.Equal(t, []string{"default", "empty", "team-a", "team-b"}, namespaces)

	create := reviewEach(t, e, "createInstance", map[string]string{"cluster": "main"}, namespaces)
	presetOnly := &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModePresetOnly, Names: journeyNames(api.SelfAccessReviewCreateNamesAny)}
	assert.Equal(t, presetOnly, create["team-a"].Create, "a namespace with a preset it may read")
	assert.Equal(t, api.SelfAccessReviewAnswerScopeNone, deref(create["team-a"].Scope), "it may create no instance of its own")
	for _, namespace := range []string{"default", "empty", "team-b"} {
		assert.Equal(t, &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModeNone}, create[namespace].Create, namespace)
	}

	body := `{"items": [{"id": "copy", "operation": "createInstance", "params": {"cluster": "main", "namespace": "team-a", "name": "db2", "instancePreset": "small"}}]}`
	rec := postReview(t, e, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got api.SelfAccessReview
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Items, 1)
	assert.Equal(t, api.SelfAccessReviewAnswerDecisionConditional, deref(got.Items[0].Decision), "an exact copy, which an edit would need create for: %+v", got.Items[0].Error)
}

// expand is reserved: a client lists the namespaces it may read instead.
func TestCreateSelfAccessReview_ExpandIsReserved(t *testing.T) {
	t.Parallel()

	body := `{"items": [{"id": "x", "operation": "listInstances", "params": {"cluster": "main"}, "expand": "namespace"}]}`
	rec := postReview(t, newReviewServer(t, "p, alice, namespaces, read, main/*"), body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got api.SelfAccessReview
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Items, 1)
	require.NotNil(t, got.Items[0].Error)
	assert.Equal(t, "InvalidRequest", got.Items[0].Error.Reason)
	assert.Equal(t, "expand", deref(got.Items[0].Error.Field))
}

// journeyNames returns a pointer to v, as a create mode holds it.
//
//nolint:modernize // go-consistent reads new(v) as a zero-value allocation
func journeyNames(v api.SelfAccessReviewCreateNames) *api.SelfAccessReviewCreateNames {
	return &v
}

// deref returns *p, or the zero value when p is nil.
func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

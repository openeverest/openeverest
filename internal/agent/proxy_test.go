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

package agent

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

func TestProxy(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/apis/core.openeverest.io/v1alpha1/instances", r.URL.Path)
		assert.Equal(t, "Bearer spoke-service-account", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Impersonate-User"))
		assert.Empty(t, r.Header.Get("X-Forwarded-Authorization"))
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(upstream.Close)

	proxy, err := NewProxy(
		&rest.Config{Host: upstream.URL, BearerToken: "spoke-service-account"},
		"hub-agent-token",
	)
	require.NoError(t, err)

	t.Run("rejects unauthenticated requests", func(t *testing.T) {
		t.Parallel()

		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, httptest.NewRequestWithContext(
			t.Context(),
			http.MethodGet,
			"/apis/core.openeverest.io/v1alpha1/instances",
			nil,
		))
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("rejects non Kubernetes paths", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/execute", nil)
		req.Header.Set("Authorization", "Bearer hub-agent-token")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		require.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("rejects interactive Kubernetes subresources", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPost,
			"/api/v1/namespaces/default/pods/example/exec",
			nil,
		)
		req.Header.Set("Authorization", "Bearer hub-agent-token")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		require.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("replaces hub identity with spoke credentials", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodGet,
			"/apis/core.openeverest.io/v1alpha1/instances",
			nil,
		)
		req.Header.Set("Authorization", "Bearer hub-agent-token")
		req.Header.Set("Impersonate-User", "attacker")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		require.Equal(t, http.StatusNoContent, rec.Code)
	})
}

func TestProxyRequiresBearerToken(t *testing.T) {
	t.Parallel()

	_, err := NewProxy(&rest.Config{Host: "https://example.test"}, "")
	require.ErrorIs(t, err, errMissingBearerToken)
}

func TestServiceTarget(t *testing.T) {
	t.Parallel()

	target, upstreamPath, ok := serviceTarget(ServicePath("everest-system", "plugin-hub", 8080) + "/api/summary")
	require.True(t, ok)
	require.Equal(t, "plugin-hub.everest-system.svc.cluster.local:8080", target.Host)
	require.Equal(t, "/api/summary", upstreamPath)

	_, upstreamPath, ok = serviceTarget(ServicePath("everest-system", "plugin-hub", 8080))
	require.True(t, ok)
	require.Equal(t, "/", upstreamPath)

	for _, invalid := range []string{
		"/everest/services/ns/name",
		"/everest/services/ns/name/notaport/x",
		"/everest/services//name/80/x",
		"/everest/other/ns/name/80",
	} {
		_, _, ok := serviceTarget(invalid)
		require.False(t, ok, invalid)
	}
	require.False(t, isServicePath("/everest/services/ns/name/80/../../x"))
}

func TestServiceProxyAuthentication(t *testing.T) {
	t.Parallel()

	proxy, err := NewProxy(&rest.Config{Host: "http://127.0.0.1:1"}, "hub-agent-token")
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, ServicePath("ns", "svc", 80)+"/x", nil)
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestServiceProxyRewrite(t *testing.T) {
	t.Parallel()

	in := httptest.NewRequestWithContext(t.Context(), http.MethodGet, ServicePath("ns", "svc", 80)+"/api/summary", nil)
	in.Header.Set("Authorization", "Bearer hub-agent-token")
	in.Header.Set(UserAuthorizationHeader, "Bearer user-jwt")
	out := in.Clone(in.Context())

	newServiceProxy().Rewrite(&httputil.ProxyRequest{In: in, Out: out})

	require.Equal(t, "svc.ns.svc.cluster.local:80", out.URL.Host)
	require.Equal(t, "/api/summary", out.URL.Path)
	require.Equal(t, "Bearer user-jwt", out.Header.Get("Authorization"))
	require.Empty(t, out.Header.Get(UserAuthorizationHeader))
}

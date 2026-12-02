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
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	echojwt "github.com/labstack/echo-jwt/v4"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	pluginv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

type pluginTestConnector struct {
	kubernetes.KubernetesConnector

	plugin *pluginv1alpha1.Plugin
	err    error
}

func (k *pluginTestConnector) GetPlugin(_ context.Context, _ ctrlclient.ObjectKey) (*pluginv1alpha1.Plugin, error) {
	return k.plugin, k.err
}

func pluginTestRouter(t *testing.T, plugin *pluginv1alpha1.Plugin, policy string) (*echo.Echo, string) {
	t.Helper()
	enforcer, err := rbac.NewIOReaderEnforcer(strings.NewReader(policy))
	require.NoError(t, err)
	key := []byte("test-signing-key")
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "alice", "groups": []string{"team"},
	})
	signed, err := token.SignedString(key)
	require.NoError(t, err)
	jwtMW := echojwt.WithConfig(echojwt.Config{
		SigningKey: key,
		ContextKey: common.UserCtxKey,
		SuccessHandler: func(c echo.Context) {
			ctx := context.WithValue(c.Request().Context(), common.UserCtxKey, c.Get(common.UserCtxKey)) //nolint:staticcheck // matches the production JWT middleware
			c.SetRequest(c.Request().WithContext(ctx))
		},
	})
	blocklist := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if c.Request().Header.Get("X-Revoked") != "" {
				return echo.NewHTTPError(http.StatusUnauthorized)
			}
			return next(c)
		}
	}
	e := echo.New()
	registerPluginRoutes(e, jwtMW, blocklist, &pluginProxy{
		kubeConnector: &pluginTestConnector{plugin: plugin},
		enforcer:      enforcer,
		log:           zap.NewNop().Sugar(),
	})
	return e, signed
}

func testPlugin(backendURL string) *pluginv1alpha1.Plugin {
	return &pluginv1alpha1.Plugin{
		Spec: pluginv1alpha1.PluginSpec{
			Enabled:  true,
			Frontend: &pluginv1alpha1.PluginFrontend{BundlePath: "/dist/main.js"},
			Backend:  &pluginv1alpha1.PluginBackend{ExternalURL: backendURL},
		},
	}
}

func TestPluginProxyAuthorization(t *testing.T) {
	t.Parallel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(backend.Close)

	const usePolicy = "p, alice, plugins, use, prod/demo\n"
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, path := range []string{"/v1/clusters/prod/plugins/demo", "/v1/clusters/prod/plugins/demo/api/items"} {
			t.Run(method+" "+path, func(t *testing.T) {
				t.Parallel()
				for _, tc := range []struct {
					name   string
					policy string
					token  bool
					status int
				}{
					{"no token", usePolicy, false, http.StatusUnauthorized},
					{"use", usePolicy, true, http.StatusNoContent},
					{"wrong cluster", "p, alice, plugins, use, stage/demo\n", true, http.StatusForbidden},
					{"wrong plugin", "p, alice, plugins, use, prod/other\n", true, http.StatusForbidden},
					{"read only", "p, alice, plugins, read, prod/demo\n", true, http.StatusForbidden},
					{"wildcard action", "p, alice, plugins, *, prod/demo\n", true, http.StatusNoContent},
					{"wildcard resources", "p, alice, *, *, */*\n", true, http.StatusNoContent},
					{"group", "p, team, plugins, use, prod/demo\n", true, http.StatusNoContent},
					{"admin", "g, alice, role:admin\n", true, http.StatusNoContent},
				} {
					t.Run(tc.name, func(t *testing.T) {
						t.Parallel()
						e, token := pluginTestRouter(t, testPlugin(backend.URL), tc.policy)
						req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
						if tc.token {
							req.Header.Set("Authorization", "Bearer "+token)
						}
						rec := httptest.NewRecorder()
						e.ServeHTTP(rec, req)
						assert.Equal(t, tc.status, rec.Code, rec.Body.String())
					})
				}
			})
		}
	}
}

func TestPluginProxyDoesNotForwardCredentials(t *testing.T) {
	t.Parallel()
	requests := make(chan *http.Request, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Clone(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()
	e, token := pluginTestRouter(t, testPlugin(backend.URL), "p, alice, plugins, use, prod/demo\n")
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req := httptest.NewRequestWithContext(t.Context(), method, "/v1/clusters/prod/plugins/demo/api/data?filter=ok", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Add("Cookie", "session=secret")
		req.Header.Add("Cookie", "other=secret")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusNoContent, rec.Code, method)
		got := <-requests
		assert.Equal(t, method, got.Method)
		assert.Equal(t, "/api/data", got.URL.Path)
		assert.Equal(t, "filter=ok", got.URL.RawQuery)
		assert.Empty(t, got.Header.Values("Authorization"))
		assert.Empty(t, got.Header.Values("Cookie"))
	}
}

func TestPluginPublicBundle(t *testing.T) {
	t.Parallel()
	requests := make(chan *http.Request, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Clone(r.Context())
		w.Header().Set("Set-Cookie", "injected=1")
		w.Header().Set("Location", "https://example.com/")
		_, _ = w.Write([]byte("export default 1"))
	}))
	defer backend.Close()
	e, token := pluginTestRouter(t, testPlugin(backend.URL), "p, alice, plugins, use, prod/demo\n")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/prod/plugins/demo/assets/bundle.js?secret=ignored", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("X-Caller", "secret")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "export default 1", rec.Body.String())
	assert.Empty(t, rec.Header().Get("Set-Cookie"))
	assert.Empty(t, rec.Header().Get("Location"))
	got := <-requests
	assert.Equal(t, "/dist/main.js", got.URL.Path)
	assert.Empty(t, got.URL.RawQuery)
	assert.Empty(t, got.Header.Get("Authorization"))
	assert.Empty(t, got.Header.Get("Cookie"))
	assert.Empty(t, got.Header.Get("X-Caller"))

	for _, path := range []string{"/api/data", "/main.js", "/assets/other.js", "/assets/bundle.js/extra"} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/prod/plugins/demo"+path, nil))
		assert.Equal(t, http.StatusUnauthorized, rec.Code, path)
	}
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clusters/prod/plugins/demo/assets/bundle.js", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/prod/plugins/demo/api/data", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Revoked", "true")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestPluginBundleFailsClosed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mutate func(*pluginv1alpha1.Plugin)
		status int
	}{
		{"disabled", func(p *pluginv1alpha1.Plugin) { p.Spec.Enabled = false }, http.StatusNotFound},
		{"no frontend", func(p *pluginv1alpha1.Plugin) { p.Spec.Frontend = nil }, http.StatusNotFound},
		{"path traversal", func(p *pluginv1alpha1.Plugin) { p.Spec.Frontend.BundlePath = "/dist/../api" }, http.StatusInternalServerError},
		{"query", func(p *pluginv1alpha1.Plugin) { p.Spec.Frontend.BundlePath = "/main.js?token=secret" }, http.StatusInternalServerError},
		{"encoded path", func(p *pluginv1alpha1.Plugin) { p.Spec.Frontend.BundlePath = "/%2e%2e/api" }, http.StatusInternalServerError},
		{"credentials", func(p *pluginv1alpha1.Plugin) {
			p.Spec.Backend.CredentialsSecretRef = &commonv1alpha1.SecretRef{Name: "credential"}
		}, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plugin := testPlugin("http://127.0.0.1:1")
			tc.mutate(plugin)
			e, token := pluginTestRouter(t, plugin, "p, alice, plugins, use, prod/demo\n")
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/prod/plugins/demo/assets/bundle.js", nil))
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.name == "credentials" {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/prod/plugins/demo/api", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				rec = httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
			}
		})
	}
}

func TestPluginBundleRejectsRedirect(t *testing.T) {
	t.Parallel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://example.com")
		w.WriteHeader(http.StatusFound)
	}))
	defer backend.Close()
	e, _ := pluginTestRouter(t, testPlugin(backend.URL), "")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/prod/plugins/demo/assets/bundle.js", nil))
	assert.Equal(t, http.StatusBadGateway, rec.Code)
}

func TestPluginBundleSizeLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		size   int
		status int
	}{
		{"at limit", 32 << 20, http.StatusOK},
		{"over limit", (32 << 20) + 1, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(strings.Repeat("x", tc.size)))
			}))
			defer backend.Close()
			e, _ := pluginTestRouter(t, testPlugin(backend.URL), "")
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/prod/plugins/demo/assets/bundle.js", nil))
			assert.Equal(t, tc.status, rec.Code)
			if tc.status == http.StatusOK {
				assert.Len(t, rec.Body.Bytes(), tc.size)
			}
		})
	}
}

func TestPluginLookupFailureIsNotNotFound(t *testing.T) {
	t.Parallel()
	e, _ := pluginTestRouter(t, testPlugin("http://127.0.0.1:1"), "")
	pp := &pluginProxy{kubeConnector: &pluginTestConnector{err: errors.New("unavailable")}, log: zap.NewNop().Sugar()}
	e.GET("/lookup/:name", pp.bundleHandler)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/lookup/demo", nil))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

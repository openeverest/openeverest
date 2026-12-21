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
	"crypto/rand"
	"crypto/rsa"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	pluginv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

const testPluginBase = "/v1/clusters/main/plugins/sql-explorer"

// recordedRequest is what the plugin backend saw.
type recordedRequest struct {
	method        string
	path          string
	escapedPath   string
	query         string
	authorization string
	cookie        string
	forwardedFor  string
	header        http.Header
}

// pluginBackend is an httptest plugin backend that records every request.
type pluginBackend struct {
	*httptest.Server

	mu       sync.Mutex
	requests []recordedRequest
}

func newPluginBackend(t *testing.T) *pluginBackend {
	t.Helper()
	b := &pluginBackend{}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.requests = append(b.requests, recordedRequest{
			method:        r.Method,
			path:          r.URL.Path,
			escapedPath:   r.URL.EscapedPath(),
			query:         r.URL.RawQuery,
			authorization: r.Header.Get("Authorization"),
			cookie:        r.Header.Get("Cookie"),
			forwardedFor:  r.Header.Get("X-Forwarded-For"),
			header:        r.Header.Clone(),
		})
		http.SetCookie(w, &http.Cookie{Name: "plugin_session", Value: "planted", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *pluginBackend) received() []recordedRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.requests)
}

// fakeJWT stands in for the JWT middleware: the bearer token is the subject.
func fakeJWT(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		sub, ok := strings.CutPrefix(c.Request().Header.Get("Authorization"), "Bearer ")
		if !ok || sub == "" {
			return echo.NewHTTPError(http.StatusUnauthorized, "missing or malformed jwt")
		}
		token := &jwt.Token{Claims: jwt.MapClaims{
			"sub": sub,
			"iss": "test",
			"jti": sub + "-session",
			"exp": float64(time.Now().Add(time.Hour).Unix()),
		}}
		ctx := context.WithValue(c.Request().Context(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key
		c.SetRequest(c.Request().WithContext(ctx))
		return next(c)
	}
}

func newTestPluginServer(t *testing.T, backendURL, policy string, mutate ...func(*pluginv1alpha1.Plugin)) *echo.Echo {
	t.Helper()
	return newTestPluginServerWithAuthorizer(t, backendURL, policy, behindFakeJWT, mutate...)
}

// behindFakeJWT serves the proxy with the policy's Authorizer behind fakeJWT.
//
//nolint:ireturn // it hands the Authorizer it was given back to the test server.
func behindFakeJWT(a rbac.Authorizer) (rbac.Authorizer, []echo.MiddlewareFunc) {
	return a, []echo.MiddlewareFunc{fakeJWT}
}

// newTestPluginServerWithAuthorizer is newTestPluginServer with the
// Authorizer and the authentication middleware setup returns for the
// policy's Authorizer.
func newTestPluginServerWithAuthorizer(
	t *testing.T,
	backendURL, policy string,
	setup func(rbac.Authorizer) (rbac.Authorizer, []echo.MiddlewareFunc),
	mutate ...func(*pluginv1alpha1.Plugin),
) *echo.Echo {
	t.Helper()

	plugin := &pluginv1alpha1.Plugin{
		ObjectMeta: metav1.ObjectMeta{Name: "sql-explorer", UID: "sql-explorer-uid"},
		Spec: pluginv1alpha1.PluginSpec{
			DisplayName: "SQL Explorer",
			Enabled:     true,
			Icon:        "icon.svg",
			Frontend: &pluginv1alpha1.PluginFrontend{
				BundlePath: "/dist/bundle.js",
				ExtensionPoints: []pluginv1alpha1.PluginExtensionPoint{
					{Type: "route", Icon: testPluginBase + "/route-icon.png"},
					{Type: "sidebarItem", Icon: "https://cdn.example.com/icon.png"},
				},
			},
			Backend: &pluginv1alpha1.PluginBackend{ExternalURL: backendURL},
		},
	}
	for _, m := range mutate {
		m(plugin)
	}
	rbacConfigMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
		Data:       map[string]string{"enabled": "true", "policy.csv": policy},
	}
	client := fakeclient.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(plugin, rbacConfigMap).
		Build()
	kc := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(client)

	policyAuthorizer, err := rbac.NewAuthorizer(t.Context(), kc, zap.NewNop().Sugar())
	require.NoError(t, err)
	authorizer, authMW := setup(policyAuthorizer)

	e := echo.New()
	require.NoError(t, configureProxyTrust(e, nil))
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tokens := plugintoken.NewServiceWithKey(key)
	registerPluginProxyRoutes(e, &pluginProxy{kubeConnector: kc, authorizer: authorizer, tokens: tokens}, authMW...)
	return e
}

func serve(t *testing.T, e *echo.Echo, method, target string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	maps.Copy(req.Header, header)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func bearer(sub string) http.Header {
	return http.Header{"Authorization": {"Bearer " + sub}}
}

func TestPluginProxy_EveryMethodNeedsPluginsUse(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user
p, role:all-main, plugins, *, main/*
g, dana, role:all-main
p, role:reader, plugins, read, main/sql-explorer
g, bob, role:reader
p, role:staging, plugins, use, staging/sql-explorer
g, carol, role:staging`

	methods := []string{
		http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
	}
	subjects := []struct {
		subject string
		want    int
	}{
		{subject: "alice", want: http.StatusOK},          // plugins:use on main/sql-explorer
		{subject: "dana", want: http.StatusOK},           // plugins:* on main/*
		{subject: "bob", want: http.StatusForbidden},     // plugins:read does not imply use
		{subject: "carol", want: http.StatusForbidden},   // use on another cluster
		{subject: "mallory", want: http.StatusForbidden}, // no grant at all
	}
	paths := []struct {
		target      string
		backendPath string
	}{
		{target: testPluginBase, backendPath: "/"},
		{target: testPluginBase + "/api/query", backendPath: "/api/query"},
	}

	for _, method := range methods {
		for _, s := range subjects {
			for _, p := range paths {
				t.Run(method+" "+s.subject+" "+p.target, func(t *testing.T) {
					t.Parallel()
					backend := newPluginBackend(t)
					e := newTestPluginServer(t, backend.URL, policy)

					rec := serve(t, e, method, p.target, bearer(s.subject))

					assert.Equal(t, s.want, rec.Code)
					if s.want != http.StatusOK {
						assert.Empty(t, backend.received(), "a denied request must not reach the backend")
						return
					}
					got := backend.received()
					require.Len(t, got, 1)
					assert.Equal(t, method, got[0].method)
					assert.Equal(t, p.backendPath, got[0].path)
				})
			}
		}
	}
}

func TestPluginProxy_OnlyDeclaredAssetsAreServedWithoutToken(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc     string
		method   string
		target   string
		header   http.Header
		want     int
		wantPath string
	}{
		{desc: "bundle", method: http.MethodGet, target: testPluginBase + "/dist/bundle.js", want: http.StatusOK, wantPath: "/dist/bundle.js"},
		{desc: "bundle HEAD", method: http.MethodHead, target: testPluginBase + "/dist/bundle.js", want: http.StatusOK, wantPath: "/dist/bundle.js"},
		{desc: "bundle query is dropped", method: http.MethodGet, target: testPluginBase + "/dist/bundle.js?debug=1", want: http.StatusOK, wantPath: "/dist/bundle.js"},
		{desc: "relative plugin icon", method: http.MethodGet, target: testPluginBase + "/icon.svg", want: http.StatusOK, wantPath: "/icon.svg"},
		{desc: "already-resolved extension point icon", method: http.MethodGet, target: testPluginBase + "/route-icon.png", want: http.StatusOK, wantPath: "/route-icon.png"},
		{desc: "backend GET", method: http.MethodGet, target: testPluginBase + "/api/query", want: http.StatusUnauthorized},
		{desc: "plugin root", method: http.MethodGet, target: testPluginBase, want: http.StatusUnauthorized},
		{desc: "default bundle path not declared", method: http.MethodGet, target: testPluginBase + "/main.js", want: http.StatusUnauthorized},
		{desc: "dot-dot past the bundle", method: http.MethodGet, target: testPluginBase + "/dist/bundle.js/../../api/query", want: http.StatusUnauthorized},
		{desc: "escaped slash in the bundle path", method: http.MethodGet, target: testPluginBase + "/dist%2Fbundle.js", want: http.StatusUnauthorized},
		{desc: "escaped dot in the bundle path", method: http.MethodGet, target: testPluginBase + "/dist/bundle%2Ejs", want: http.StatusUnauthorized},
		{desc: "upgrade on the bundle", method: http.MethodGet, target: testPluginBase + "/dist/bundle.js", header: http.Header{"Connection": {"Upgrade"}, "Upgrade": {"websocket"}}, want: http.StatusUnauthorized},
		{desc: "POST to the bundle", method: http.MethodPost, target: testPluginBase + "/dist/bundle.js", want: http.StatusUnauthorized},
		{desc: "unknown plugin", method: http.MethodGet, target: "/v1/clusters/main/plugins/unknown/main.js", want: http.StatusUnauthorized},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, "")

			rec := serve(t, e, tc.method, tc.target, tc.header)

			assert.Equal(t, tc.want, rec.Code)
			got := backend.received()
			if tc.want != http.StatusOK {
				assert.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			assert.Equal(t, tc.wantPath, got[0].path)
			assert.Empty(t, got[0].query)
		})
	}
}

func TestPluginProxy_HubCatalogIconsAreServedWithoutToken(t *testing.T) {
	t.Parallel()

	const (
		hubBase = "/v1/clusters/main/plugins/plugin-hub"
		key     = "3f2a8c1d9e4b7a6052c1f8e3d4a9b0c7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a2b1"
	)
	asHub := func(p *pluginv1alpha1.Plugin) { p.Name = pluginHubName }

	testCases := []struct {
		desc     string
		method   string
		target   string
		mutate   []func(*pluginv1alpha1.Plugin)
		want     int
		wantPath string
	}{
		{desc: "icon", method: http.MethodGet, target: hubBase + "/api/icon/" + key, mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusOK, wantPath: "/api/icon/" + key},
		{desc: "icon HEAD", method: http.MethodHead, target: hubBase + "/api/icon/" + key, mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusOK, wantPath: "/api/icon/" + key},
		{desc: "icon query is dropped", method: http.MethodGet, target: hubBase + "/api/icon/" + key + "?url=https://example.com", mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusOK, wantPath: "/api/icon/" + key},
		{desc: "catalog summary", method: http.MethodGet, target: hubBase + "/api/summary", mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "icon without key", method: http.MethodGet, target: hubBase + "/api/icon/", mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "short key", method: http.MethodGet, target: hubBase + "/api/icon/" + key[1:], mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "upper-case key", method: http.MethodGet, target: hubBase + "/api/icon/" + strings.ToUpper(key), mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "sub-path after the key", method: http.MethodGet, target: hubBase + "/api/icon/" + key + "/x", mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "dot-dot to the summary", method: http.MethodGet, target: hubBase + "/api/icon/../summary", mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "dot-dot after the key", method: http.MethodGet, target: hubBase + "/api/icon/" + key + "/../../summary", mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "escaped slash", method: http.MethodGet, target: hubBase + "/api/icon%2F" + key, mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "POST to an icon", method: http.MethodPost, target: hubBase + "/api/icon/" + key, mutate: []func(*pluginv1alpha1.Plugin){asHub}, want: http.StatusUnauthorized},
		{desc: "disabled hub", method: http.MethodGet, target: hubBase + "/api/icon/" + key, mutate: []func(*pluginv1alpha1.Plugin){asHub, func(p *pluginv1alpha1.Plugin) { p.Spec.Enabled = false }}, want: http.StatusUnauthorized},
		{desc: "icon path on another plugin", method: http.MethodGet, target: testPluginBase + "/api/icon/" + key, want: http.StatusUnauthorized},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, "", tc.mutate...)

			rec := serve(t, e, tc.method, tc.target, nil)

			assert.Equal(t, tc.want, rec.Code)
			got := backend.received()
			if tc.want != http.StatusOK {
				assert.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			assert.Equal(t, tc.wantPath, got[0].path)
			assert.Empty(t, got[0].query)
			assert.Empty(t, got[0].authorization)
		})
	}
}

func TestPluginProxy_CallerCredentialsNeverReachBackend(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user`

	testCases := []struct {
		desc   string
		method string
		target string
	}{
		{desc: "authenticated GET", method: http.MethodGet, target: testPluginBase + "/api/query"},
		{desc: "authenticated POST", method: http.MethodPost, target: testPluginBase + "/api/query"},
		{desc: "declared asset", method: http.MethodGet, target: testPluginBase + "/dist/bundle.js"},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, policy)

			header := bearer("alice")
			header.Set("Cookie", "everest_session=secret")
			rec := serve(t, e, tc.method, tc.target, header)

			require.Equal(t, http.StatusOK, rec.Code)
			got := backend.received()
			require.Len(t, got, 1)
			assert.Empty(t, got[0].authorization)
			assert.Empty(t, got[0].cookie)
		})
	}
}

func TestPluginProxy_BackendResponseCannotSetCookies(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user`

	for _, target := range []string{testPluginBase + "/api/query", testPluginBase + "/dist/bundle.js"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, policy)

			rec := serve(t, e, http.MethodGet, target, bearer("alice"))

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Empty(t, rec.Header().Values("Set-Cookie"))
		})
	}
}

func TestPluginProxy_ForwardsResolvedClientIP(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user`

	// httptest requests come from 192.0.2.1, a public address that the
	// default proxy trust does not cover.
	testCases := []struct {
		desc           string
		trustedProxies []string
		want           string
	}{
		{desc: "untrusted peer cannot spoof the client", want: "192.0.2.1"},
		{desc: "trusted proxy names the client", trustedProxies: []string{"192.0.2.0/24"}, want: "203.0.113.10"},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, policy)
			require.NoError(t, configureProxyTrust(e, tc.trustedProxies))

			header := bearer("alice")
			header.Set("X-Forwarded-For", "203.0.113.10")
			rec := serve(t, e, http.MethodGet, testPluginBase+"/api/query", header)

			require.Equal(t, http.StatusOK, rec.Code)
			got := backend.received()
			require.Len(t, got, 1)
			assert.Equal(t, tc.want, got[0].forwardedFor)
		})
	}
}

func TestPluginProxy_UnusableBackendIsNeverProxied(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user`

	testCases := []struct {
		desc       string
		backend    func(url string) *pluginv1alpha1.PluginBackend
		wantAuthed int
	}{
		{
			desc: "credentials Secret",
			backend: func(url string) *pluginv1alpha1.PluginBackend {
				return &pluginv1alpha1.PluginBackend{
					ExternalURL:          url,
					CredentialsSecretRef: &commonv1alpha1.SecretRef{Name: "token"},
				}
			},
			wantAuthed: http.StatusServiceUnavailable,
		},
		{
			desc: "user info in the URL",
			backend: func(url string) *pluginv1alpha1.PluginBackend {
				return &pluginv1alpha1.PluginBackend{ExternalURL: strings.Replace(url, "http://", "http://user:pass@", 1)}
			},
			wantAuthed: http.StatusInternalServerError,
		},
		{
			desc: "non-HTTP scheme",
			backend: func(url string) *pluginv1alpha1.PluginBackend {
				return &pluginv1alpha1.PluginBackend{ExternalURL: strings.Replace(url, "http://", "ftp://", 1)}
			},
			wantAuthed: http.StatusInternalServerError,
		},
		{
			desc: "no host",
			backend: func(string) *pluginv1alpha1.PluginBackend {
				return &pluginv1alpha1.PluginBackend{ExternalURL: "http:///path"}
			},
			wantAuthed: http.StatusInternalServerError,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, policy, func(p *pluginv1alpha1.Plugin) {
				p.Spec.Backend = tc.backend(backend.URL)
			})

			authed := serve(t, e, http.MethodGet, testPluginBase+"/api/query", bearer("alice"))
			assert.Equal(t, tc.wantAuthed, authed.Code)

			// Without a token, even the declared bundle gets 401, so the
			// plugin's state is not disclosed.
			public := serve(t, e, http.MethodGet, testPluginBase+"/dist/bundle.js", nil)
			assert.Equal(t, http.StatusUnauthorized, public.Code)

			assert.Empty(t, backend.received())
		})
	}
}

func TestPluginProxy_OnlyTheServedCluster(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user
p, role:staging, plugins, use, staging/sql-explorer
g, carol, role:staging`

	testCases := []struct {
		desc    string
		subject string
		target  string
	}{
		// Every cluster's plugin requests reach this server's backend, so a
		// grant on another cluster must not open it.
		{desc: "grant on another cluster", subject: "carol", target: "/v1/clusters/staging/plugins/sql-explorer/api/query"},
		{desc: "served cluster spelled escaped", subject: "alice", target: "/v1/clusters/%6Dain/plugins/sql-explorer/api/query"},
		{desc: "declared asset on another cluster", target: "/v1/clusters/staging/plugins/sql-explorer/dist/bundle.js"},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, policy)

			var header http.Header
			if tc.subject != "" {
				header = bearer(tc.subject)
			}
			rec := serve(t, e, http.MethodGet, tc.target, header)

			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.Empty(t, backend.received())
		})
	}
}

func TestPluginProxy_BackendPath(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user`

	testCases := []struct {
		desc            string
		basePath        string
		target          string
		wantEscapedPath string
	}{
		{desc: "plain", target: testPluginBase + "/api/query", wantEscapedPath: "/api/query"},
		{desc: "escaped slash stays escaped", target: testPluginBase + "/files/a%2Fb", wantEscapedPath: "/files/a%2Fb"},
		{desc: "escaped dot-dot is not collapsed", target: testPluginBase + "/a%2F..%2F..%2Fx", wantEscapedPath: "/a%2F..%2F..%2Fx"},
		{desc: "backend URL path is kept", basePath: "/base", target: testPluginBase + "/api/query", wantEscapedPath: "/base/api/query"},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			backend := newPluginBackend(t)
			e := newTestPluginServer(t, backend.URL, policy, func(p *pluginv1alpha1.Plugin) {
				p.Spec.Backend.ExternalURL += tc.basePath
			})

			rec := serve(t, e, http.MethodGet, tc.target, bearer("alice"))

			require.Equal(t, http.StatusOK, rec.Code)
			got := backend.received()
			require.Len(t, got, 1)
			assert.Equal(t, tc.wantEscapedPath, got[0].escapedPath)
		})
	}
}

func TestPluginProxy_CallerForwardingHeadersAreDropped(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user`

	testCases := []struct {
		desc           string
		trustedProxies []string
		wantProto      string
	}{
		{desc: "untrusted peer", wantProto: "http"},
		{desc: "trusted proxy names the scheme", trustedProxies: []string{"192.0.2.0/24"}, wantProto: "https"},
	}
	for _, tc := range testCases {
		for _, target := range []string{testPluginBase + "/api/query", testPluginBase + "/dist/bundle.js"} {
			t.Run(tc.desc+" "+target, func(t *testing.T) {
				t.Parallel()
				backend := newPluginBackend(t)
				e := newTestPluginServer(t, backend.URL, policy)
				require.NoError(t, configureProxyTrust(e, tc.trustedProxies))

				header := bearer("alice")
				header.Set("X-Forwarded-Proto", "https")
				header.Set("X-Forwarded-Prefix", "/evil")
				header.Set("X-Forwarded-Port", "8443")
				header.Set("X-Real-IP", "6.6.6.6")
				header.Set("Forwarded", "for=6.6.6.6")
				rec := serve(t, e, http.MethodGet, target, header)

				require.Equal(t, http.StatusOK, rec.Code)
				got := backend.received()
				require.Len(t, got, 1)
				assert.Equal(t, tc.wantProto, got[0].header.Get("X-Forwarded-Proto"))
				for _, name := range []string{"X-Forwarded-Prefix", "X-Forwarded-Port", "X-Real-IP", "Forwarded"} {
					assert.Empty(t, got[0].header.Get(name), name)
				}
			})
		}
	}
}

// fixedRevisionAuthorizer is an Authorizer that answers revision for every
// user.
type fixedRevisionAuthorizer struct {
	rbac.Authorizer

	revision rbac.Revision
}

func (a fixedRevisionAuthorizer) Revision(context.Context, rbac.User) (rbac.Revision, error) {
	return a.revision, nil
}

// A plugin backend must not make clients revalidate their access decisions,
// and a proxied response carries none of the server's revision either. The
// proxy's own responses are the server's, and carry it.
func TestPluginProxy_AuthzRevisionIsNeverProxied(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, use, main/sql-explorer
g, alice, role:user`

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(authzRevisionHeader, "forged")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)
	e := newTestPluginServerWithAuthorizer(t, backend.URL, policy, func(a rbac.Authorizer) (rbac.Authorizer, []echo.MiddlewareFunc) {
		a = fixedRevisionAuthorizer{Authorizer: a, revision: "server"}
		return a, []echo.MiddlewareFunc{fakeJWT, pinPolicySnapshot(a, zap.NewNop().Sugar())}
	})

	for name, tc := range map[string]struct {
		target, subject string
		code            int
		revision        []string
	}{
		"proxied request": {
			target: testPluginBase + "/api/query", subject: "alice", code: http.StatusOK,
		},
		"proxied asset with a token": {
			target: testPluginBase + "/dist/bundle.js", subject: "alice", code: http.StatusOK,
		},
		"proxied asset without a token": {
			target: testPluginBase + "/dist/bundle.js", code: http.StatusOK,
		},
		"denied by the proxy": {
			target: testPluginBase + "/api/query", subject: "bob", code: http.StatusForbidden, revision: []string{"server"},
		},
		"unauthenticated": {
			target: testPluginBase + "/api/query", code: http.StatusUnauthorized,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var header http.Header
			if tc.subject != "" {
				header = bearer(tc.subject)
			}

			rec := serve(t, e, http.MethodGet, tc.target, header)

			require.Equal(t, tc.code, rec.Code, rec.Body.String())
			assert.Equal(t, tc.revision, rec.Header().Values(authzRevisionHeader))
		})
	}
}

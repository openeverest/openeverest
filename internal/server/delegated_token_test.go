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
	"k8s.io/apimachinery/pkg/types"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/api/v2/contract"
	pluginv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const (
	testPluginPath = "/v1/clusters/main/plugins/sql-explorer"
	// testInstancesRoute is a resource API route, which plugin tokens may
	// call, and testInstancesPath a request for it.
	testInstancesRoute = "/v1/clusters/:cluster/namespaces/:namespace/instances"
	testInstancesPath  = "/v1/clusters/main/namespaces/ns/instances"
)

type delegationFixture struct {
	key    *rsa.PrivateKey
	tokens *plugintoken.Service
	kc     kubernetes.KubernetesConnector
}

func newDelegationFixture(t *testing.T, policy string, plugins ...*pluginv1alpha1.Plugin) *delegationFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	builder := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
		Data:       map[string]string{"enabled": "true", "policy.csv": policy},
	})
	for _, p := range plugins {
		builder = builder.WithObjects(p)
	}
	kc := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(builder.Build())
	return &delegationFixture{key: key, tokens: plugintoken.NewServiceWithKey(key), kc: kc}
}

// pluginState returns the state of a plugin that is enabled or not.
func pluginState(enabled bool) pluginv1alpha1.PluginState {
	if enabled {
		return pluginv1alpha1.PluginStateEnabled
	}
	return pluginv1alpha1.PluginStateDisabled
}

func testPlugin(name string, enabled bool, backendURL string) *pluginv1alpha1.Plugin {
	return &pluginv1alpha1.Plugin{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name + "-uid")},
		Spec: pluginv1alpha1.PluginSpec{
			DisplayName: name,
			State:       pluginState(enabled),
			Backend:     &pluginv1alpha1.PluginBackend{ExternalURL: backendURL},
			Access: &pluginv1alpha1.PluginAccess{Delegated: &pluginv1alpha1.PluginDelegatedAccess{
				Permissions: []pluginv1alpha1.PluginPermission{{Verb: "read", Resource: "instances"}},
			}},
		},
	}
}

// withVerifiedToken stands in for the JWT middleware: it parses the bearer
// token with the fixture's key and stores it as the verified token.
func (f *delegationFixture) withVerifiedToken(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		raw, ok := strings.CutPrefix(c.Request().Header.Get("Authorization"), "Bearer ")
		if !ok {
			return echo.NewHTTPError(http.StatusUnauthorized, "missing jwt")
		}
		token, err := session.ParseAccessToken(raw, func(*jwt.Token) (any, error) {
			return f.key.Public(), nil
		})
		if err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid jwt")
		}
		ctx := context.WithValue(c.Request().Context(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key
		c.SetRequest(c.Request().WithContext(ctx))
		return next(c)
	}
}

// sign signs claims as an Everest session token would be: an SSO session
// when they name an OIDC issuer, and a password session otherwise.
func (f *delegationFixture) sign(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	kind := session.KindSession
	if _, ok := claims[session.OIDCIssuerClaim]; ok {
		kind = session.KindSSO
	}
	return f.signKind(t, kind, claims)
}

// signKind signs claims as a token of kind, issued for the API unless the
// claims say otherwise.
func (f *delegationFixture) signKind(t *testing.T, kind session.TokenKind, claims jwt.MapClaims) string {
	t.Helper()
	if _, ok := claims["iss"]; !ok {
		claims["iss"] = session.SessionManagerClaimsIssuer
	}
	if _, ok := claims["aud"]; !ok {
		claims["aud"] = []string{session.APIAudience}
	}
	raw, err := session.Sign(f.key, kind, claims)
	require.NoError(t, err)
	return raw
}

// userToken returns the verified session token of claims, as the JWT
// middleware stores it.
func userToken(t *testing.T, f *delegationFixture, claims jwt.MapClaims) *jwt.Token {
	t.Helper()
	token, err := session.ParseAccessToken(f.sign(t, claims), func(*jwt.Token) (any, error) { return f.key.Public(), nil })
	require.NoError(t, err)
	return token
}

func sessionClaims(extra jwt.MapClaims) jwt.MapClaims {
	claims := jwt.MapClaims{
		"sub": "alice:login",
		"jti": "session-jti",
		"exp": float64(time.Now().Add(time.Hour).Unix()),
	}
	maps.Copy(claims, extra)
	return claims
}

func (f *delegationFixture) delegated(t *testing.T, plugin string, mutate ...func(jwt.MapClaims)) string {
	t.Helper()
	raw, err := f.tokens.MintDelegated(userToken(t, f, sessionClaims(jwt.MapClaims{"groups": []any{"dba"}})), plugintoken.PluginRef{
		Cluster: common.LocalClusterName,
		Name:    plugin,
		UID:     plugin + "-uid",
	})
	require.NoError(t, err)
	if len(mutate) == 0 {
		return raw
	}
	claims := jwt.MapClaims{}
	_, err = jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return f.key.Public(), nil })
	require.NoError(t, err)
	for _, m := range mutate {
		m(claims)
	}
	return f.signKind(t, session.KindDelegated, claims)
}

func TestDelegatedTokenMiddleware(t *testing.T) {
	t.Parallel()

	f := newDelegationFixture(t, "",
		testPlugin("sql-explorer", true, "http://backend.invalid"),
		testPlugin("disabled", false, "http://backend.invalid"),
	)

	testCases := []struct {
		desc       string
		token      func(t *testing.T) string
		want       int
		wantGroups []string
		wantActor  string
	}{
		{
			desc: "session token passes untouched",
			token: func(t *testing.T) string {
				t.Helper()
				return f.sign(t, sessionClaims(jwt.MapClaims{"groups": []any{"dba"}}))
			},
			want:       http.StatusOK,
			wantGroups: []string{"dba"},
		},
		{
			desc:       "delegated token: groups unsealed",
			token:      func(t *testing.T) string { t.Helper(); return f.delegated(t, "sql-explorer") },
			want:       http.StatusOK,
			wantGroups: []string{"dba"},
			wantActor:  "plugin:main/sql-explorer",
		},
		{
			desc: "delegated token: plain groups claim is not trusted",
			token: func(t *testing.T) string {
				t.Helper()
				return f.delegated(t, "sql-explorer", func(c jwt.MapClaims) {
					delete(c, plugintoken.SealedGroupsClaim)
					c["groups"] = []any{"role:admin"}
				})
			},
			want:      http.StatusOK,
			wantActor: "plugin:main/sql-explorer",
		},
		{
			desc: "wrong audience",
			token: func(t *testing.T) string {
				t.Helper()
				return f.delegated(t, "sql-explorer", func(c jwt.MapClaims) { c["aud"] = []any{"sql-explorer"} })
			},
			want: http.StatusUnauthorized,
		},
		{
			desc:  "unknown plugin",
			token: func(t *testing.T) string { t.Helper(); return f.delegated(t, "gone") },
			want:  http.StatusUnauthorized,
		},
		{
			desc:  "disabled plugin",
			token: func(t *testing.T) string { t.Helper(); return f.delegated(t, "disabled") },
			want:  http.StatusUnauthorized,
		},
		{
			desc: "replaced plugin",
			token: func(t *testing.T) string {
				t.Helper()
				return f.delegated(t, "sql-explorer", func(c jwt.MapClaims) {
					c[plugintoken.ActClaim] = map[string]any{"sub": "plugin:main/sql-explorer", plugintoken.PluginUIDClaim: "old-uid"}
				})
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "plugin in another cluster",
			token: func(t *testing.T) string {
				t.Helper()
				return f.delegated(t, "sql-explorer", func(c jwt.MapClaims) {
					c[plugintoken.ActClaim] = map[string]any{"sub": "plugin:prod/sql-explorer", plugintoken.PluginUIDClaim: "sql-explorer-uid"}
				})
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "untyped actor",
			token: func(t *testing.T) string {
				t.Helper()
				return f.delegated(t, "sql-explorer", func(c jwt.MapClaims) { delete(c, plugintoken.PrincipalTypeClaim) })
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "delegated claims in a session token",
			token: func(t *testing.T) string {
				t.Helper()
				claims := jwt.MapClaims{}
				_, err := jwt.ParseWithClaims(f.delegated(t, "sql-explorer"), claims, func(*jwt.Token) (any, error) { return f.key.Public(), nil })
				require.NoError(t, err)
				return f.signKind(t, session.KindSession, claims)
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "session claims in a delegated token",
			token: func(t *testing.T) string {
				t.Helper()
				return f.signKind(t, session.KindDelegated, sessionClaims(nil))
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "session token without an audience",
			token: func(t *testing.T) string {
				t.Helper()
				return f.signKind(t, session.KindSession, sessionClaims(jwt.MapClaims{"aud": nil}))
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "reserved user subject",
			token: func(t *testing.T) string {
				t.Helper()
				return f.sign(t, sessionClaims(jwt.MapClaims{"sub": "plugin:main/audit", "oidc_issuer": "https://idp.example.com"}))
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "actor that is not a plugin",
			token: func(t *testing.T) string {
				t.Helper()
				return f.delegated(t, "sql-explorer", func(c jwt.MapClaims) {
					c[plugintoken.ActClaim] = map[string]any{"sub": "bob", plugintoken.PluginUIDClaim: "sql-explorer-uid"}
				})
			},
			want: http.StatusUnauthorized,
		},
		{
			desc: "tampered sealed groups",
			token: func(t *testing.T) string {
				t.Helper()
				return f.delegated(t, "sql-explorer", func(c jwt.MapClaims) { c[plugintoken.SealedGroupsClaim] = "AAAA" })
			},
			want: http.StatusUnauthorized,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			var got rbac.User
			e := echo.New()
			e.GET(testInstancesRoute, func(c echo.Context) error {
				user, err := rbac.GetUser(c.Request().Context())
				require.NoError(t, err)
				got = user
				return c.NoContent(http.StatusOK)
			},
				f.withVerifiedToken,
				delegatedTokenMiddleware(zap.NewNop().Sugar(), f.tokens, f.kc, "/v1"),
			)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, testInstancesPath, nil)
			req.Header.Set("Authorization", "Bearer "+tc.token(t))
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			require.Equal(t, tc.want, rec.Code)
			if tc.want != http.StatusOK {
				return
			}
			assert.Equal(t, "alice", got.Subject)
			assert.Equal(t, tc.wantGroups, got.Groups)
			assert.Equal(t, tc.wantActor, got.Actor)
		})
	}
}

func TestDelegatedTokenMiddleware_NoTokenPassesThrough(t *testing.T) {
	t.Parallel()
	f := newDelegationFixture(t, "")
	e := echo.New()
	e.GET("/v1/version", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, delegatedTokenMiddleware(zap.NewNop().Sugar(), f.tokens, f.kc, "/v1"))

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/version", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
}

// headerBackend records the OpenEverest-Delegated-Token header of every
// request, and every reserved header it carries.
type headerBackend struct {
	*httptest.Server

	mu       sync.Mutex
	tokens   []string
	reserved []http.Header
}

func newHeaderBackend(t *testing.T) *headerBackend {
	t.Helper()
	b := &headerBackend{}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.tokens = append(b.tokens, r.Header.Get(delegatedTokenHeader)) //nolint:canonicalheader // the contract spells it OpenEverest-
		reserved := http.Header{}
		for name, values := range r.Header {
			if contract.IsReservedHeader(name) {
				reserved[name] = values
			}
		}
		b.reserved = append(b.reserved, reserved)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *headerBackend) received() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.tokens...)
}

// receivedReserved returns the reserved headers of every request.
func (b *headerBackend) receivedReserved() []http.Header {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]http.Header(nil), b.reserved...)
}

// forgeReservedHeaders sets on req the headers a caller could forge to pass
// as the proxy: the current delegated token header, in two spellings, and
// the names earlier releases and plugin backends used.
func forgeReservedHeaders(req *http.Request) {
	req.Header.Set(delegatedTokenHeader, "forged-by-the-caller") //nolint:canonicalheader // the contract spells it OpenEverest-
	req.Header["openeverest-delegated-token"] = []string{"forged-lowercase"}
	req.Header.Set("X-Everest-User", "forged-legacy-user")
	req.Header.Set("Everest-Anything", "forged-anything")
	req.Header.Set("X-Openeverest-Anything", "forged-x-anything")
}

func TestPluginProxy_MintsDelegatedToken(t *testing.T) {
	t.Parallel()

	const policy = `p, role:user, plugins, *, main/sql-explorer
g, alice, role:user`

	setup := func(t *testing.T) (*delegationFixture, *headerBackend, *echo.Echo) {
		t.Helper()
		backend := newHeaderBackend(t)
		f := newDelegationFixture(t, policy, testPlugin("sql-explorer", true, backend.URL))
		authorizer, err := rbac.NewAuthorizer(t.Context(), f.kc, zap.NewNop().Sugar())
		require.NoError(t, err)
		pp := &pluginProxy{kubeConnector: f.kc, authorizer: authorizer, tokens: f.tokens}

		e := echo.New()
		registerPluginProxyRoutes(e, pp, f.withVerifiedToken)
		return f, backend, e
	}

	t.Run("authenticated request carries a delegated token", func(t *testing.T) {
		t.Parallel()
		f, backend, e := setup(t)
		userSession := f.sign(t, sessionClaims(jwt.MapClaims{"groups": []any{"dba"}}))

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, testPluginPath+"/api/query", nil)
		req.Header.Set("Authorization", "Bearer "+userSession)
		forgeReservedHeaders(req)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		got := backend.received()
		require.Len(t, got, 1)
		require.NotEqual(t, "forged-by-the-caller", got[0])
		reserved := backend.receivedReserved()
		require.Len(t, reserved, 1)
		assert.Equal(t, http.Header{"Openeverest-Delegated-Token": {got[0]}}, reserved[0],
			"the backend gets the minted token and no other reserved header")
		require.NotEqual(t, userSession, got[0], "the session token must never be the delegated token")

		delegated, err := session.Parse(got[0], func(*jwt.Token) (any, error) { return f.key.Public(), nil }, session.KindDelegated)
		require.NoError(t, err)
		claims, ok := delegated.Claims.(jwt.MapClaims)
		require.True(t, ok)
		assert.Equal(t, "alice:login", claims["sub"])
		actor, ok := plugintoken.DelegatedActor(claims)
		assert.True(t, ok)
		assert.Equal(t, plugintoken.PluginRef{Cluster: "main", Name: "sql-explorer", UID: "sql-explorer-uid"}, actor)
		assert.Equal(t, "session-jti", claims[plugintoken.ParentJTIClaim])
		assert.NotContains(t, claims, "permissions")
		aud, err := claims.GetAudience()
		require.NoError(t, err)
		assert.Equal(t, jwt.ClaimStrings{session.APIAudience}, aud)
	})

	t.Run("declared asset request carries none", func(t *testing.T) {
		t.Parallel()
		_, backend, e := setup(t)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, testPluginPath+"/main.js", nil)
		forgeReservedHeaders(req)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, []string{""}, backend.received())
		assert.Equal(t, []http.Header{{}}, backend.receivedReserved())
	})

	t.Run("delegated token cannot use the proxy", func(t *testing.T) {
		t.Parallel()
		f, backend, e := setup(t)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, testPluginPath+"/api/query", nil)
		req.Header.Set("Authorization", "Bearer "+f.delegated(t, "sql-explorer"))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Empty(t, backend.received())
	})

	t.Run("workload token cannot use the proxy", func(t *testing.T) {
		t.Parallel()
		f, backend, e := setup(t)
		workload, _, err := f.tokens.MintWorkload(
			plugintoken.PluginRef{Cluster: common.LocalClusterName, Name: "audit", UID: "audit-uid"},
			testWorkloadBinding(),
			time.Now().Add(time.Hour),
		)
		require.NoError(t, err)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, testPluginPath+"/api/query", nil)
		req.Header.Set("Authorization", "Bearer "+workload)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Empty(t, backend.received())
	})
}

// The API enforces what the plugin declares now, not what it declared when
// the token was minted, so narrowing a plugin applies to issued tokens.
func TestDelegatedTokenMiddleware_UsesCurrentDeclaration(t *testing.T) {
	t.Parallel()
	f := newDelegationFixture(t, "", testPlugin("sql-explorer", true, "http://backend.invalid"))
	stale := f.delegated(t, "sql-explorer", func(c jwt.MapClaims) {
		c["permissions"] = []any{map[string]any{"verb": "*", "resource": "*"}}
	})

	var got rbac.User
	e := echo.New()
	e.GET(testInstancesRoute, func(c echo.Context) error {
		user, err := rbac.GetUser(c.Request().Context())
		require.NoError(t, err)
		got = user
		return c.NoContent(http.StatusOK)
	},
		f.withVerifiedToken,
		delegatedTokenMiddleware(zap.NewNop().Sugar(), f.tokens, f.kc, "/v1"),
	)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, testInstancesPath, nil)
	req.Header.Set("Authorization", "Bearer "+stale)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []plugintoken.Permission{{Verb: "read", Resource: "instances"}}, got.ActorPermissions)
}

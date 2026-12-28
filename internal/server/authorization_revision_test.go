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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	k8shandler "github.com/openeverest/openeverest/v2/internal/server/handlers/k8s"
	"github.com/openeverest/openeverest/v2/internal/server/handlers/preflight"
	rbachandler "github.com/openeverest/openeverest/v2/internal/server/handlers/rbac"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const revisionPath = "/v1/authorization/revision"

// revisionAccounts is the account store of the revision tests: every
// account exists, and none changed its password.
type revisionAccounts struct {
	accounts.Interface
}

func (revisionAccounts) Get(context.Context, string) (*accounts.Account, error) {
	return &accounts.Account{}, nil
}

// jtiBlocklist blocks the tokens whose IDs it holds.
type jtiBlocklist map[string]bool

func (jtiBlocklist) Block(context.Context, *jwt.Token) error {
	return nil
}

func (b jtiBlocklist) IsBlocked(_ context.Context, token *jwt.Token) (bool, error) {
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return false, errors.New("unexpected claims")
	}
	jti, _ := claims["jti"].(string)
	return b[jti], nil
}

// revisionServer serves the API through the OpenAPI validator, the token
// checks, the policy pinning and the handler chain, RBAC included, with no
// grant for alice. Its managed cluster is unreachable: every call to it
// fails, and is counted.
type revisionServer struct {
	e           *echo.Echo
	f           *delegationFixture
	authorizer  rbac.Authorizer
	clusterHits *atomic.Int64
}

func newRevisionServer(t *testing.T, policy string, opts ...rbac.AuthorizerOption) *revisionServer {
	t.Helper()
	log := zap.NewNop().Sugar()
	f := newDelegationFixture(t, policy, testPlugin("sql-explorer", true, "http://backend.invalid"))
	authorizer, err := rbac.NewAuthorizer(t.Context(), f.kc, log, opts...)
	require.NoError(t, err)

	hits := &atomic.Int64{}
	errUnreachable := errors.New("dial tcp 10.0.0.1:6443: connect: connection refused")
	unreachable := kubernetes.NewEmpty(log, "test-ns").WithKubernetesClient(fakeclient.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, ctrlclient.WithWatch, ctrlclient.ObjectKey, ctrlclient.Object, ...ctrlclient.GetOption) error {
				hits.Add(1)
				return errUnreachable
			},
			List: func(context.Context, ctrlclient.WithWatch, ctrlclient.ObjectList, ...ctrlclient.ListOption) error {
				hits.Add(1)
				return errUnreachable
			},
		}).
		Build(),
	)
	s := &EverestServer{l: log, handler: newHandlerChain(
		rbachandler.New(log, authorizer), preflight.New(), valhandler.New(log, unreachable), k8shandler.New(log, unreachable, ""),
	)}

	mgr := &session.Manager{Blocklist: jtiBlocklist{"revoked-jti": true}}
	session.WithAccountManager(revisionAccounts{})(mgr)
	blocklist, err := mgr.BlocklistMiddleWare(newSkipperFunc)
	require.NoError(t, err)
	swagger, err := api.GetSpec()
	require.NoError(t, err)

	e := echo.New()
	e.HTTPErrorHandler = everestErrorHandler(e.DefaultHTTPErrorHandler)
	v1 := e.Group("/v1",
		requestValidator(swagger),
		f.withVerifiedToken,
		blocklist,
		delegatedTokenMiddleware(log, f.tokens, f.kc, "/v1"),
		pinPolicySnapshot(authorizer, log),
	)
	api.RegisterHandlers(v1, s)
	return &revisionServer{e: e, f: f, authorizer: authorizer, clusterHits: hits}
}

// userToken returns a session token of alice with the ID jti.
func (s *revisionServer) userToken(t *testing.T, jti string) string {
	t.Helper()
	return s.f.sign(t, sessionClaims(jwt.MapClaims{"jti": jti}))
}

// delegatedToken returns a token of the sql-explorer plugin acting for
// alice, of the session with the ID jti.
func (s *revisionServer) delegatedToken(t *testing.T, jti string) string {
	t.Helper()
	raw, err := s.f.tokens.MintDelegated(userToken(t, s.f, sessionClaims(jwt.MapClaims{"jti": jti})), plugintoken.PluginRef{
		Cluster: common.LocalClusterName,
		Name:    "sql-explorer",
		UID:     "sql-explorer-uid",
	})
	require.NoError(t, err)
	return raw
}

// get sends GET target with token, when set, and the headers.
func (s *revisionServer) get(t *testing.T, target, token string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if token != "" {
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	s.e.ServeHTTP(rec, req)
	return rec
}

// revisionOf returns the revision of a 200 answer, after checking its
// headers carry it.
func revisionOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got api.AuthorizationRevision
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.Revision, rec.Body.String())
	require.NotEmpty(t, *got.Revision)
	assertRevisionHeaders(t, rec, *got.Revision)
	return *got.Revision
}

// assertRevisionHeaders checks rec carries the headers of an answer with
// revision, or with none when it is empty.
func assertRevisionHeaders(t *testing.T, rec *httptest.ResponseRecorder, revision string) {
	t.Helper()
	if revision == "" {
		assert.Empty(t, rec.Header().Values(authzRevisionHeader))
		assert.Empty(t, rec.Header().Values(headerETag))
	} else {
		assert.Equal(t, []string{revision}, rec.Header().Values(authzRevisionHeader))
		assert.Equal(t, []string{`"` + revision + `"`}, rec.Header().Values(headerETag))
	}
	assert.Equal(t, "private, no-cache", rec.Header().Get(echo.HeaderCacheControl))
	assert.Contains(t, rec.Header().Values(echo.HeaderVary), echo.HeaderAuthorization)
}

func TestGetAuthorizationRevision(t *testing.T) {
	t.Parallel()

	key := bytes.Repeat([]byte{0x5a}, 32)
	s := newRevisionServer(t, "", rbac.WithRevisionKey(key))

	t.Run("a caller with no grants", func(t *testing.T) {
		t.Parallel()
		got := revisionOf(t, s.get(t, revisionPath, s.userToken(t, "session-jti")))

		user := rbac.User{Subject: "alice", Kind: rbac.PrincipalUser, Issuer: session.SessionManagerClaimsIssuer, Groups: []string{}}
		want, err := s.authorizer.Revision(t.Context(), user)
		require.NoError(t, err)
		assert.Equal(t, string(want), got)
	})

	t.Run("a delegated token has its own revision", func(t *testing.T) {
		t.Parallel()
		user := revisionOf(t, s.get(t, revisionPath, s.userToken(t, "session-jti")))
		delegated := revisionOf(t, s.get(t, revisionPath, s.delegatedToken(t, "session-jti")))
		assert.NotEqual(t, user, delegated)
	})

	t.Run("conditional", func(t *testing.T) {
		t.Parallel()
		token := s.userToken(t, "session-jti")
		revision := revisionOf(t, s.get(t, revisionPath, token))
		etag := `"` + revision + `"`

		for name, ifNoneMatch := range map[string]string{
			"the current entity tag":        etag,
			"the current, weak":             "W/" + etag,
			"a list holding it":             `"stale", ` + etag,
			"a list holding it, weak":       `W/"stale",W/` + etag,
			"any":                           "*",
			"the current, among whitespace": "  " + etag + "  ",
		} {
			t.Run("304 on "+name, func(t *testing.T) {
				t.Parallel()
				rec := s.get(t, revisionPath, token, "If-None-Match", ifNoneMatch)
				require.Equal(t, http.StatusNotModified, rec.Code, rec.Body.String())
				assert.Empty(t, rec.Body.String())
				assertRevisionHeaders(t, rec, revision)
			})
		}
		for name, ifNoneMatch := range map[string]string{
			"a stale entity tag":            `"stale"`,
			"a list of stale ones":          `"stale", W/"older"`,
			"the revision unquoted":         revision,
			"another token's entity tag":    `"` + revisionOf(t, s.get(t, revisionPath, s.delegatedToken(t, "session-jti"))) + `"`,
			"an unterminated entity tag":    `"` + revision,
			"a malformed list holding it":   `stale, ` + etag,
			"the current in a longer value": `"x` + revision + `"`,
		} {
			t.Run("200 on "+name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, revision, revisionOf(t, s.get(t, revisionPath, token, "If-None-Match", ifNoneMatch)))
			})
		}
	})

	t.Run("401", func(t *testing.T) {
		t.Parallel()
		for name, token := range map[string]string{
			"no token":                            "",
			"a malformed token":                   "not-a-jwt",
			"a revoked token":                     s.userToken(t, "revoked-jti"),
			"a delegated token of a revoked user": s.delegatedToken(t, "revoked-jti"),
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				rec := s.get(t, revisionPath, token)
				assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
				assert.Empty(t, rec.Header().Values(authzRevisionHeader))
				assert.Empty(t, rec.Header().Values(headerETag))
			})
		}
	})
}

// The revision is answered while the managed cluster is unreachable, and
// without contacting it.
func TestGetAuthorizationRevisionWithAnUnreachableCluster(t *testing.T) {
	t.Parallel()

	s := newRevisionServer(t, "p, alice, namespaces, read, */*", rbac.WithRevisionKey(bytes.Repeat([]byte{0x5a}, 32)))
	token := s.userToken(t, "session-jti")

	rec := s.get(t, "/v1/clusters/"+common.LocalClusterName+"/namespaces", token)
	require.Equal(t, http.StatusInternalServerError, rec.Code, "the cluster must be unreachable: %s", rec.Body.String())
	hits := s.clusterHits.Load()
	require.Positive(t, hits)

	revisionOf(t, s.get(t, revisionPath, token))
	assert.Equal(t, hits, s.clusterHits.Load(), "the revision must not contact the cluster")
}

// A server that computes no revision answers {}, with no revision header
// and no entity tag, and so no If-None-Match but * matches it.
func TestGetAuthorizationRevisionWithoutRevisions(t *testing.T) {
	t.Parallel()

	s := newRevisionServer(t, "")
	token := s.userToken(t, "session-jti")

	rec := s.get(t, revisionPath, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{}`, rec.Body.String())
	assertRevisionHeaders(t, rec, "")

	rec = s.get(t, revisionPath, token, "If-None-Match", `"stale"`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{}`, rec.Body.String())

	rec = s.get(t, revisionPath, token, "If-None-Match", "*")
	assert.Equal(t, http.StatusNotModified, rec.Code, rec.Body.String())
	assertRevisionHeaders(t, rec, "")
}

// A policy reload while the revision is answered doesn't change it: the
// body and the header are both from the policy the request pinned.
func TestGetAuthorizationRevisionIsFromThePinnedPolicy(t *testing.T) {
	t.Parallel()

	authorizer := &revisionAuthorizer{}
	next := &handlers.MockHandler{}
	next.On("GetAuthorizationRevision", mock.Anything).
		Run(func(mock.Arguments) { authorizer.reload() }).
		Return(func(context.Context) *api.AuthorizationRevision { return &api.AuthorizationRevision{} }, nil)
	chain := newHandlerChain(rbachandler.New(zap.NewNop().Sugar(), authorizer), next)
	s := &EverestServer{l: zap.NewNop().Sugar(), handler: chain}
	e := newRevisionTestServer(authorizer, func(c echo.Context) error {
		return s.GetAuthorizationRevision(c, api.GetAuthorizationRevisionParams{})
	})

	rec := serveRevisionTest(t, e, "/", "alice")
	assert.JSONEq(t, `{"revision": "alice@0"}`, rec.Body.String())
	assertRevisionHeaders(t, rec, "alice@0")

	rec = serveRevisionTest(t, e, "/", "alice")
	assert.JSONEq(t, `{"revision": "alice@1"}`, rec.Body.String(), "the next request pins the reloaded policy")
	assertRevisionHeaders(t, rec, "alice@1")
}

// A revision that fails is a 500 with no revision.
func TestGetAuthorizationRevisionFails(t *testing.T) {
	t.Parallel()

	authorizer := &revisionAuthorizer{err: errors.New("boom")}
	next := &handlers.MockHandler{}
	next.On("GetAuthorizationRevision", mock.Anything).Return(&api.AuthorizationRevision{}, nil)
	s := &EverestServer{l: zap.NewNop().Sugar(), handler: newHandlerChain(rbachandler.New(zap.NewNop().Sugar(), authorizer), next)}
	e := newRevisionTestServer(authorizer, func(c echo.Context) error {
		return s.GetAuthorizationRevision(c, api.GetAuthorizationRevisionParams{})
	})

	rec := serveRevisionTest(t, e, "/", "alice")
	assert.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Header().Values(authzRevisionHeader))
	assert.Empty(t, rec.Header().Values(headerETag))
}

func TestNoneMatch(t *testing.T) {
	t.Parallel()

	const etag = `"abc"`
	for _, tc := range []struct {
		field string
		etag  string
		want  bool
	}{
		{field: `"abc"`, etag: etag, want: true},
		{field: `W/"abc"`, etag: etag, want: true},
		{field: `"abc"`, etag: `W/"abc"`, want: true},
		{field: `"x", "abc"`, etag: etag, want: true},
		{field: `"x","abc"`, etag: etag, want: true},
		{field: `W/"x" ,W/"abc"`, etag: etag, want: true},
		{field: `, ,"abc",`, etag: etag, want: true},
		{field: `"a,b", "abc"`, etag: etag, want: true},
		{field: "*", etag: etag, want: true},
		{field: " * ", etag: etag, want: true},
		{field: "*", etag: "", want: true},
		{field: `"abc"`, etag: "", want: false},
		{field: "", etag: etag, want: false},
		{field: `"x"`, etag: etag, want: false},
		{field: `"ab"`, etag: etag, want: false},
		{field: `"abcd"`, etag: etag, want: false},
		{field: "abc", etag: etag, want: false},
		{field: `w/"abc"`, etag: etag, want: false},
		{field: `"abc`, etag: etag, want: false},
		{field: `x, "abc"`, etag: etag, want: false},
		{field: `*, "abc"`, etag: etag, want: false},
		{field: `"a,b"`, etag: `"a"`, want: false},
	} {
		assert.Equal(t, tc.want, noneMatch(tc.field, tc.etag), "If-None-Match: %s, ETag: %s", tc.field, tc.etag)
	}
}

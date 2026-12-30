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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	commonv1 "github.com/openeverest/openeverest/api/v2/common/v1"
	pluginv1 "github.com/openeverest/openeverest/api/v2/extensions/v1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/config"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/session"
)

const (
	testWorkloadAudience = "openeverest-workload:openeverest-system"
	testWorkloadNS       = "everest-plugins"
	testWorkloadSA       = "audit"
	testWorkloadPod      = "audit-7d9c"
)

func testWorkloadBinding() plugintoken.WorkloadBinding {
	return plugintoken.WorkloadBinding{
		Namespace:         testWorkloadNS,
		ServiceAccount:    testWorkloadSA,
		ServiceAccountUID: "sa-uid",
		Pod:               testWorkloadPod,
		PodUID:            "pod-uid",
	}
}

func workloadPlugin(name, uid string, enabled bool, serviceAccount string) *pluginv1.Plugin {
	return &pluginv1.Plugin{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)},
		Spec: pluginv1.PluginSpec{
			DisplayName: name,
			State:       pluginState(enabled),
			Access: &pluginv1.PluginAccess{
				// A delegated declaration that must never grant the workload anything.
				Delegated: &pluginv1.PluginDelegatedAccess{
					Permissions: []pluginv1.PluginPermission{{Verb: "read", Resource: "namespaces"}},
				},
				Workload: &pluginv1.PluginWorkloadAccess{
					ServiceAccountRef: commonv1.NamespacedObjectRef{Namespace: testWorkloadNS, Name: serviceAccount},
					Permissions: []pluginv1.PluginPermission{
						{Verb: "read", Resource: "instances"},
						{Verb: "read-events", Resource: "instances"},
					},
				},
			},
		},
	}
}

func workloadServiceAccount(uid string) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: testWorkloadNS, Name: testWorkloadSA, UID: types.UID(uid)}}
}

func workloadPod(uid, serviceAccount string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: testWorkloadNS, Name: testWorkloadPod, UID: types.UID(uid)},
		Spec:       corev1.PodSpec{ServiceAccountName: serviceAccount},
	}
}

// workloadFixture is a cluster with the audit plugin's daemon: its Plugin,
// ServiceAccount and pod, and a TokenReview that authenticates the tokens
// the fixture projects.
type workloadFixture struct {
	key    *rsa.PrivateKey
	tokens *plugintoken.Service
	client ctrlclient.Client
	kc     kubernetes.KubernetesConnector

	mu sync.Mutex
	// review answers a TokenReview.
	review func(spec authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error)
	// reviews counts the TokenReviews.
	reviews atomic.Int32
	// failGets makes every Get and List fail.
	failGets atomic.Bool
}

func newWorkloadFixture(t *testing.T, objects ...ctrlclient.Object) *workloadFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	f := &workloadFixture{key: key, tokens: plugintoken.NewServiceWithKey(key)}
	f.review = f.authenticate(testWorkloadBinding())

	if objects == nil {
		objects = []ctrlclient.Object{
			workloadPlugin("audit", "audit-uid", true, testWorkloadSA),
			workloadServiceAccount("sa-uid"),
			workloadPod("pod-uid", testWorkloadSA),
		}
	}
	objects = append(objects, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
		Data:       map[string]string{"enabled": "true", "policy.csv": ""},
	})
	f.client = fakeclient.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(objects...).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c ctrlclient.WithWatch, obj ctrlclient.Object, opts ...ctrlclient.CreateOption) error {
				review, ok := obj.(*authenticationv1.TokenReview)
				if !ok {
					return c.Create(ctx, obj, opts...)
				}
				f.reviews.Add(1)
				f.mu.Lock()
				answer := f.review
				f.mu.Unlock()
				status, err := answer(review.Spec)
				review.Status = status
				return err
			},
			Get: func(ctx context.Context, c ctrlclient.WithWatch, key ctrlclient.ObjectKey, obj ctrlclient.Object, opts ...ctrlclient.GetOption) error {
				if f.failGets.Load() {
					return errors.New("the API server is unavailable")
				}
				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c ctrlclient.WithWatch, list ctrlclient.ObjectList, opts ...ctrlclient.ListOption) error {
				if f.failGets.Load() {
					return errors.New("the API server is unavailable")
				}
				return c.List(ctx, list, opts...)
			},
		}).
		Build()
	f.kc = kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(f.client)
	return f
}

// setReview replaces how the fixture answers TokenReviews.
func (f *workloadFixture) setReview(review func(authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.review = review
}

// authenticate returns a TokenReview that authenticates any token for the
// requested audiences as a pod-bound token of b.
func (f *workloadFixture) authenticate(b plugintoken.WorkloadBinding) func(authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error) {
	return func(spec authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error) {
		return authenticationv1.TokenReviewStatus{
			Authenticated: true,
			Audiences:     spec.Audiences,
			User: authenticationv1.UserInfo{
				Username: serviceAccountUserPrefix + b.Namespace + ":" + b.ServiceAccount,
				UID:      b.ServiceAccountUID,
				Extra: map[string]authenticationv1.ExtraValue{
					podNameExtra: {b.Pod},
					podUIDExtra:  {b.PodUID},
				},
			},
		}, nil
	}
}

// projected returns a projected ServiceAccount token for audiences that
// expires at expires. Its signature does not matter: the fixture's
// TokenReview stands in for the Kubernetes API that would verify it.
func projected(t *testing.T, expires time.Time, audiences ...string) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss": "https://kubernetes.default.svc.cluster.local",
		"sub": serviceAccountUserPrefix + testWorkloadNS + ":" + testWorkloadSA,
		"aud": audiences,
		"exp": expires.Unix(),
		"jti": rand.Text(),
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("kubernetes"))
	require.NoError(t, err)
	return raw
}

func validProjected(t *testing.T) string {
	t.Helper()
	return projected(t, time.Now().Add(time.Hour), testWorkloadAudience)
}

func TestVerifyWorkloadToken(t *testing.T) {
	t.Parallel()

	identity, err := verifyWorkloadToken(t.Context(), newWorkloadFixture(t).kc, testWorkloadAudience, validProjected(t))
	require.NoError(t, err)
	assert.Equal(t, plugintoken.PluginRef{Cluster: common.LocalClusterName, Name: "audit", UID: "audit-uid"}, identity.plugin)
	assert.Equal(t, testWorkloadBinding(), identity.binding)
}

// Every way a projected token can fail to identify exactly one plugin
// denies the exchange.
func TestVerifyWorkloadToken_FailsClosed(t *testing.T) {
	t.Parallel()

	// The objects are built per test: the fake client takes ownership.
	deleting := func() ctrlclient.Object {
		p := workloadPlugin("audit", "audit-uid", true, testWorkloadSA)
		p.DeletionTimestamp = &metav1.Time{Time: time.Now()}
		p.Finalizers = []string{"test"}
		return p
	}
	terminating := func() ctrlclient.Object {
		p := workloadPod("pod-uid", testWorkloadSA)
		p.DeletionTimestamp = &metav1.Time{Time: time.Now()}
		p.Finalizers = []string{"test"}
		return p
	}
	noWorkload := func() ctrlclient.Object {
		p := workloadPlugin("audit", "audit-uid", true, testWorkloadSA)
		p.Spec.Access.Workload = nil
		return p
	}
	plugin := func() ctrlclient.Object { return workloadPlugin("audit", "audit-uid", true, testWorkloadSA) }
	sa := func() ctrlclient.Object { return workloadServiceAccount("sa-uid") }
	pod := func() ctrlclient.Object { return workloadPod("pod-uid", testWorkloadSA) }
	cluster := func(objects ...func() ctrlclient.Object) func() []ctrlclient.Object {
		return func() []ctrlclient.Object {
			out := make([]ctrlclient.Object, 0, len(objects))
			for _, o := range objects {
				out = append(out, o())
			}
			return out
		}
	}
	object := func(o ctrlclient.Object) func() ctrlclient.Object {
		return func() ctrlclient.Object { return o.DeepCopyObject().(ctrlclient.Object) } //nolint:forcetypeassert // a copy of an object
	}
	review := func(mutate func(*authenticationv1.TokenReviewStatus)) func(f *workloadFixture) {
		return func(f *workloadFixture) {
			authenticate := f.authenticate(testWorkloadBinding())
			f.setReview(func(spec authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error) {
				status, err := authenticate(spec)
				mutate(&status)
				return status, err
			})
		}
	}

	testCases := []struct {
		desc    string
		objects func() []ctrlclient.Object
		setup   func(f *workloadFixture)
		token   func(t *testing.T) string
		// internal is a failure to verify rather than a rejection.
		internal bool
	}{
		{
			desc: "TokenReview fails",
			setup: func(f *workloadFixture) {
				f.setReview(func(authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error) {
					return authenticationv1.TokenReviewStatus{}, errors.New("tokenreviews.authentication.k8s.io is forbidden")
				})
			},
			internal: true,
		},
		{
			desc:  "TokenReview reports an error",
			setup: review(func(s *authenticationv1.TokenReviewStatus) { s.Authenticated = false; s.Error = "token has expired" }),
		},
		{
			desc:  "not authenticated",
			setup: review(func(s *authenticationv1.TokenReviewStatus) { s.Authenticated = false }),
		},
		{
			desc:  "wrong audience",
			setup: review(func(s *authenticationv1.TokenReviewStatus) { s.Audiences = []string{"https://kubernetes.default.svc"} }),
		},
		{
			desc: "token also for the Kubernetes API",
			token: func(t *testing.T) string {
				t.Helper()
				return projected(t, time.Now().Add(time.Hour), testWorkloadAudience, "https://kubernetes.default.svc")
			},
		},
		{
			desc:  "token for another audience",
			token: func(t *testing.T) string { t.Helper(); return projected(t, time.Now().Add(time.Hour), "vault") },
		},
		{
			desc: "token without an expiry",
			token: func(t *testing.T) string {
				t.Helper()
				raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"aud": []string{testWorkloadAudience}}).SignedString([]byte("k"))
				require.NoError(t, err)
				return raw
			},
		},
		{
			desc:  "not a ServiceAccount",
			setup: review(func(s *authenticationv1.TokenReviewStatus) { s.User.Username = "alice" }),
		},
		{
			desc:  "no ServiceAccount UID",
			setup: review(func(s *authenticationv1.TokenReviewStatus) { s.User.UID = "" }),
		},
		{
			desc:  "not bound to a pod",
			setup: review(func(s *authenticationv1.TokenReviewStatus) { s.User.Extra = nil }),
		},
		{
			desc:  "bound to a pod without its UID",
			setup: review(func(s *authenticationv1.TokenReviewStatus) { delete(s.User.Extra, podUIDExtra) }),
		},
		{
			desc: "two pod names",
			setup: review(func(s *authenticationv1.TokenReviewStatus) {
				s.User.Extra[podNameExtra] = authenticationv1.ExtraValue{testWorkloadPod, "other"}
			}),
		},
		{desc: "no plugin names the ServiceAccount", objects: cluster(sa, pod)},
		{desc: "the plugin has no workload", objects: cluster(noWorkload, sa, pod)},
		{desc: "the plugin names another ServiceAccount", objects: cluster(object(workloadPlugin("audit", "audit-uid", true, "other")), sa, pod)},
		{desc: "the plugin is disabled", objects: cluster(object(workloadPlugin("audit", "audit-uid", false, testWorkloadSA)), sa, pod)},
		{desc: "the plugin is being deleted", objects: cluster(deleting, sa, pod)},
		{desc: "two plugins name the ServiceAccount", objects: cluster(plugin, object(workloadPlugin("audit-2", "audit-2-uid", true, testWorkloadSA)), sa, pod)},
		{desc: "the ServiceAccount was deleted", objects: cluster(plugin, pod)},
		{desc: "the ServiceAccount was replaced", objects: cluster(plugin, object(workloadServiceAccount("new-sa-uid")), pod)},
		{desc: "the pod was deleted", objects: cluster(plugin, sa)},
		{desc: "the pod was replaced", objects: cluster(plugin, sa, object(workloadPod("new-pod-uid", testWorkloadSA)))},
		{desc: "the pod runs as another ServiceAccount", objects: cluster(plugin, sa, object(workloadPod("pod-uid", "default")))},
		{desc: "the pod is being deleted", objects: cluster(plugin, sa, terminating)},
		{
			desc:     "the objects cannot be read",
			setup:    func(f *workloadFixture) { f.failGets.Store(true) },
			internal: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			var objects []ctrlclient.Object
			if tc.objects != nil {
				objects = tc.objects()
			}
			f := newWorkloadFixture(t, objects...)
			if tc.setup != nil {
				tc.setup(f)
			}
			token := validProjected(t)
			if tc.token != nil {
				token = tc.token(t)
			}

			_, err := verifyWorkloadToken(t.Context(), f.kc, testWorkloadAudience, token)
			require.Error(t, err)
			assert.Equal(t, !tc.internal, errors.Is(err, errWorkloadTokenRejected), "%v", err)
			assert.NotContains(t, err.Error(), token, "the token is never in an error")
		})
	}
}

func TestVerifyWorkloadToken_ReviewsForTheConfiguredAudience(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)
	var got []string
	authenticate := f.authenticate(testWorkloadBinding())
	f.setReview(func(spec authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error) {
		got = spec.Audiences
		return authenticate(spec)
	})

	_, err := verifyWorkloadToken(t.Context(), f.kc, testWorkloadAudience, validProjected(t))
	require.NoError(t, err)
	assert.Equal(t, []string{testWorkloadAudience}, got)
}

// workloadServer returns an API server for f with only what the token
// endpoint uses. OIDC is not configured.
func (f *workloadFixture) workloadServer() *EverestServer {
	return &EverestServer{
		config:                &config.EverestConfig{WorkloadTokenAudience: testWorkloadAudience, AccessTokenTTL: 15 * time.Minute},
		l:                     zap.NewNop().Sugar(),
		kubeConnector:         f.kc,
		pluginTokens:          f.tokens,
		attemptsStore:         newGrantRateLimiter(5),
		ssoAttemptsStore:      newGrantRateLimiter(10),
		workloadAttemptsStore: newGrantRateLimiter(10),
	}
}

// exchange posts a token-exchange request to srv.
func exchange(t *testing.T, srv *EverestServer, tokenType api.AuthTokenRequestSubjectTokenType, subjectToken string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(api.AuthTokenRequest{ //nolint:gosec // a test request with no password
		GrantType:        api.AuthTokenRequestGrantTypeTokenExchange,
		SubjectToken:     &subjectToken,
		SubjectTokenType: &tokenType,
	})
	require.NoError(t, err)
	e := echo.New()
	e.POST("/v1/auth/token", srv.CreateAuthToken)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/auth/token", strings.NewReader(string(body)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

// exchanged returns the access token of a successful exchange and its
// verified claims.
func (f *workloadFixture) exchanged(t *testing.T, rec *httptest.ResponseRecorder) (string, int, jwt.MapClaims) {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.NotContains(t, resp, "refresh_token", "a workload exchange never issues a refresh token")
	assert.Equal(t, "Bearer", resp["token_type"])
	accessToken, ok := resp["access_token"].(string)
	require.True(t, ok)
	expiresIn, ok := resp["expires_in"].(float64)
	require.True(t, ok)

	token, err := session.ParseAccessToken(accessToken, func(*jwt.Token) (any, error) { return f.key.Public(), nil })
	require.NoError(t, err)
	claims, ok := token.Claims.(jwt.MapClaims)
	require.True(t, ok)
	return accessToken, int(expiresIn), claims
}

func TestWorkloadTokenExchange(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)

	rec := exchange(t, f.workloadServer(), api.AuthTokenRequestSubjectTokenTypeJwt, validProjected(t))
	_, expiresIn, claims := f.exchanged(t, rec)

	assert.Equal(t, session.SessionManagerClaimsIssuer, claims["iss"])
	assert.Equal(t, []any{session.APIAudience}, claims["aud"])
	assert.Equal(t, plugintoken.PrincipalTypePlugin, claims[plugintoken.PrincipalTypeClaim])
	assert.Equal(t, "plugin:main/audit", claims["sub"])
	assert.Equal(t, "audit-uid", claims[plugintoken.PluginUIDClaim])
	ref, binding, ok := plugintoken.WorkloadPrincipal(claims)
	require.True(t, ok)
	assert.Equal(t, plugintoken.PluginRef{Cluster: "main", Name: "audit", UID: "audit-uid"}, ref)
	assert.Equal(t, testWorkloadBinding(), binding)
	assert.NotEmpty(t, claims["jti"])
	assert.NotEmpty(t, claims["iat"])
	assert.LessOrEqual(t, expiresIn, int(plugintoken.WorkloadTTL.Seconds()))
	assert.Greater(t, expiresIn, int(plugintoken.WorkloadTTL.Seconds())-5)
}

func TestWorkloadTokenExchange_NeverOutlivesTheProjectedToken(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)
	source := time.Now().Add(2 * time.Minute)

	rec := exchange(t, f.workloadServer(), api.AuthTokenRequestSubjectTokenTypeJwt, projected(t, source, testWorkloadAudience))
	_, expiresIn, claims := f.exchanged(t, rec)

	exp, err := claims.GetExpirationTime()
	require.NoError(t, err)
	assert.False(t, exp.After(source))
	assert.LessOrEqual(t, expiresIn, 120)
}

func TestWorkloadTokenExchange_Rejections(t *testing.T) {
	t.Parallel()

	t.Run("an invalid projected token", func(t *testing.T) {
		t.Parallel()
		f := newWorkloadFixture(t)
		f.setReview(func(authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error) {
			return authenticationv1.TokenReviewStatus{Error: "invalid bearer token"}, nil
		})
		rec := exchange(t, f.workloadServer(), api.AuthTokenRequestSubjectTokenTypeJwt, validProjected(t))
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "never tried as an ID token")
		assert.Contains(t, rec.Body.String(), `whose only audience is \"`+testWorkloadAudience+`\"`,
			"the 401 names the audience the plugin's chart must project its token with")
	})

	t.Run("a failed TokenReview", func(t *testing.T) {
		t.Parallel()
		f := newWorkloadFixture(t)
		f.setReview(func(authenticationv1.TokenReviewSpec) (authenticationv1.TokenReviewStatus, error) {
			return authenticationv1.TokenReviewStatus{}, errors.New("connection refused")
		})
		rec := exchange(t, f.workloadServer(), api.AuthTokenRequestSubjectTokenTypeJwt, validProjected(t))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.NotContains(t, rec.Body.String(), "access_token")
	})

	t.Run("a projected token sent as an ID token", func(t *testing.T) {
		t.Parallel()
		f := newWorkloadFixture(t)
		rec := exchange(t, f.workloadServer(), api.AuthTokenRequestSubjectTokenTypeIdToken, validProjected(t))
		assert.Equal(t, http.StatusBadRequest, rec.Code, "OIDC is not configured")
		assert.Zero(t, f.reviews.Load(), "an ID token is never sent to TokenReview")
	})

	t.Run("no subject token", func(t *testing.T) {
		t.Parallel()
		f := newWorkloadFixture(t)
		rec := exchange(t, f.workloadServer(), api.AuthTokenRequestSubjectTokenTypeJwt, "")
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

// The workload exchange has its own rate limit: an exhausted SSO limit does
// not stop it, and its own does.
func TestWorkloadTokenExchange_OwnRateLimit(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)

	srv := f.workloadServer()
	srv.ssoAttemptsStore = newGrantRateLimiter(0)
	rec := exchange(t, srv, api.AuthTokenRequestSubjectTokenTypeJwt, validProjected(t))
	assert.Equal(t, http.StatusOK, rec.Code)

	srv = f.workloadServer()
	srv.workloadAttemptsStore = newGrantRateLimiter(0)
	rec = exchange(t, srv, api.AuthTokenRequestSubjectTokenTypeJwt, validProjected(t))
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, int32(1), f.reviews.Load(), "a limited request is never reviewed")
}

// Kubernetes rotates the projected token; each exchange of the current one
// issues a fresh, independent access token.
func TestWorkloadTokenExchange_SourceTokenRotation(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)
	srv := f.workloadServer()

	first, _, firstClaims := f.exchanged(t, exchange(t, srv, api.AuthTokenRequestSubjectTokenTypeJwt, validProjected(t)))
	second, _, secondClaims := f.exchanged(t, exchange(t, srv, api.AuthTokenRequestSubjectTokenTypeJwt, validProjected(t)))

	assert.NotEqual(t, first, second)
	assert.NotEqual(t, firstClaims["jti"], secondClaims["jti"])
	for _, token := range []string{first, second} {
		assert.Equal(t, http.StatusOK, f.status(t, token, testInstancesRoute, testInstancesPath))
	}
}

// call sends a request with token through the JWT stand-in and the principal
// middleware, to a handler for route that answers 200. It returns the
// response and the principal the handler saw.
func (f *workloadFixture) call(t *testing.T, token, route, path string) (*httptest.ResponseRecorder, rbac.User) {
	t.Helper()
	var user rbac.User
	e := echo.New()
	e.GET(route, func(c echo.Context) error {
		got, err := rbac.GetUser(c.Request().Context())
		if err != nil {
			return err
		}
		user = got
		return c.NoContent(http.StatusOK)
	},
		(&delegationFixture{key: f.key}).withVerifiedToken,
		delegatedTokenMiddleware(zap.NewNop().Sugar(), f.tokens, f.kc, "/v1"),
	)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec, user
}

// status returns the status of a call.
func (f *workloadFixture) status(t *testing.T, token, route, path string) int {
	t.Helper()
	rec, _ := f.call(t, token, route, path)
	return rec.Code
}

func (f *workloadFixture) mint(t *testing.T) string {
	t.Helper()
	raw, _, err := f.tokens.MintWorkload(
		plugintoken.PluginRef{Cluster: common.LocalClusterName, Name: "audit", UID: "audit-uid"},
		testWorkloadBinding(),
		time.Now().Add(time.Hour),
	)
	require.NoError(t, err)
	return raw
}

func TestWorkloadTokenAdmission(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)

	rec, user := f.call(t, f.mint(t), testInstancesRoute, testInstancesPath)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "plugin:main/audit", user.Subject)
	assert.Equal(t, rbac.PrincipalWorkload, user.Kind)
	assert.Empty(t, user.Groups)
	assert.Empty(t, user.ActorPermissions, "the delegated declaration is never the workload's")
	require.NotNil(t, user.Workload)
	assert.Equal(t, "audit-uid", user.Workload.Plugin.UID)
	assert.Equal(t, []plugintoken.Permission{{Verb: "read", Resource: "instances"}, {Verb: "read-events", Resource: "instances"}}, user.Workload.Permissions)
}

// An issued workload token is checked against its Plugin as it is now on
// every request.
func TestWorkloadTokenAdmission_LivePluginChecks(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc   string
		change func(t *testing.T, c ctrlclient.Client, p *pluginv1.Plugin)
	}{
		{desc: "disabled", change: func(t *testing.T, c ctrlclient.Client, p *pluginv1.Plugin) {
			t.Helper()
			p.Spec.State = pluginv1.PluginStateDisabled
			require.NoError(t, c.Update(t.Context(), p))
		}},
		{desc: "deleted", change: func(t *testing.T, c ctrlclient.Client, p *pluginv1.Plugin) {
			t.Helper()
			require.NoError(t, c.Delete(t.Context(), p))
		}},
		{desc: "recreated", change: func(t *testing.T, c ctrlclient.Client, p *pluginv1.Plugin) {
			t.Helper()
			require.NoError(t, c.Delete(t.Context(), p))
			require.NoError(t, c.Create(t.Context(), workloadPlugin("audit", "new-audit-uid", true, testWorkloadSA)))
		}},
		{desc: "rebound to another ServiceAccount", change: func(t *testing.T, c ctrlclient.Client, p *pluginv1.Plugin) {
			t.Helper()
			p.Spec.Access.Workload.ServiceAccountRef.Name = "other"
			require.NoError(t, c.Update(t.Context(), p))
		}},
		{desc: "workload removed", change: func(t *testing.T, c ctrlclient.Client, p *pluginv1.Plugin) {
			t.Helper()
			p.Spec.Access.Workload = nil
			require.NoError(t, c.Update(t.Context(), p))
		}},
		{desc: "being deleted", change: func(t *testing.T, c ctrlclient.Client, p *pluginv1.Plugin) {
			t.Helper()
			p.Finalizers = []string{"test"}
			require.NoError(t, c.Update(t.Context(), p))
			require.NoError(t, c.Delete(t.Context(), p))
		}},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			f := newWorkloadFixture(t)
			token := f.mint(t)
			require.Equal(t, http.StatusOK, f.status(t, token, testInstancesRoute, testInstancesPath))

			p := &pluginv1.Plugin{}
			require.NoError(t, f.client.Get(t.Context(), types.NamespacedName{Name: "audit"}, p))
			tc.change(t, f.client, p)

			assert.Equal(t, http.StatusUnauthorized, f.status(t, token, testInstancesRoute, testInstancesPath))
		})
	}
}

func TestWorkloadTokenAdmission_UsesCurrentDeclaration(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)
	token := f.mint(t)

	p := &pluginv1.Plugin{}
	require.NoError(t, f.client.Get(t.Context(), types.NamespacedName{Name: "audit"}, p))
	p.Spec.Access.Workload.Permissions = []pluginv1.PluginPermission{{Verb: "read", Resource: "providers"}}
	require.NoError(t, f.client.Update(t.Context(), p))

	rec, user := f.call(t, token, testInstancesRoute, testInstancesPath)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, user.Workload)
	assert.Equal(t, []plugintoken.Permission{{Verb: "read", Resource: "providers"}}, user.Workload.Permissions)
}

func TestWorkloadTokenAdmission_Rejections(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t)
	resign := func(t *testing.T, mutate func(jwt.MapClaims)) string {
		t.Helper()
		claims := jwt.MapClaims{}
		_, err := jwt.ParseWithClaims(f.mint(t), claims, func(*jwt.Token) (any, error) { return f.key.Public(), nil })
		require.NoError(t, err)
		mutate(claims)
		raw, err := session.Sign(f.key, session.KindWorkload, claims)
		require.NoError(t, err)
		return raw
	}

	testCases := []struct {
		desc  string
		token func(t *testing.T) string
	}{
		{desc: "another plugin UID", token: func(t *testing.T) string {
			t.Helper()
			return resign(t, func(c jwt.MapClaims) { c[plugintoken.PluginUIDClaim] = "old-uid" })
		}},
		{desc: "another cluster", token: func(t *testing.T) string {
			t.Helper()
			return resign(t, func(c jwt.MapClaims) { c["sub"] = "plugin:prod/audit" })
		}},
		{desc: "another ServiceAccount", token: func(t *testing.T) string {
			t.Helper()
			return resign(t, func(c jwt.MapClaims) {
				c[plugintoken.WorkloadClaim].(map[string]any)["service_account"] = "other" //nolint:forcetypeassert // minted above
			})
		}},
		{desc: "not issued for the API", token: func(t *testing.T) string {
			t.Helper()
			return resign(t, func(c jwt.MapClaims) { c["aud"] = []string{"audit"} })
		}},
		{desc: "with groups", token: func(t *testing.T) string {
			t.Helper()
			return resign(t, func(c jwt.MapClaims) { c["groups"] = []string{"role:admin"} })
		}},
		{desc: "an unknown plugin", token: func(t *testing.T) string {
			t.Helper()
			return resign(t, func(c jwt.MapClaims) { c["sub"] = "plugin:main/gone" })
		}},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, http.StatusUnauthorized, f.status(t, tc.token(t), testInstancesRoute, testInstancesPath))
		})
	}

	t.Run("the Plugin cannot be read", func(t *testing.T) {
		t.Parallel()
		f := newWorkloadFixture(t)
		token := f.mint(t)
		f.failGets.Store(true)
		assert.Equal(t, http.StatusInternalServerError, f.status(t, token, testInstancesRoute, testInstancesPath))
	})
}

// Plugin tokens call only the resource API, /version, /settings and what
// tells them their own access: never account, credential or policy
// management, whatever route serves it.
func TestPluginTokenEligibility(t *testing.T) {
	t.Parallel()
	f := newWorkloadFixture(t, workloadPlugin("audit", "audit-uid", true, testWorkloadSA), testPlugin("sql-explorer", true, "http://backend.invalid"))
	delegated := (&delegationFixture{key: f.key, tokens: f.tokens}).delegated(t, "sql-explorer")
	workload := f.mint(t)

	testCases := []struct {
		route, path string
		want        int
	}{
		{route: testInstancesRoute, path: testInstancesPath, want: http.StatusOK},
		{route: "/v1/clusters/:cluster/plugin-context", path: "/v1/clusters/main/plugin-context", want: http.StatusOK},
		{route: "/v1/clusters/:cluster/events", path: "/v1/clusters/main/events", want: http.StatusOK},
		{route: "/v1/version", path: "/v1/version", want: http.StatusOK},
		{route: "/v1/self-access-reviews", path: "/v1/self-access-reviews", want: http.StatusOK},
		{route: "/v1/authorization/revision", path: "/v1/authorization/revision", want: http.StatusOK},
		{route: "/v1/whoami", path: "/v1/whoami", want: http.StatusForbidden},
		{route: "/v1/accounts/:name", path: "/v1/accounts/admin", want: http.StatusForbidden},
		{route: "/v1/profile/tokens", path: "/v1/profile/tokens", want: http.StatusForbidden},
		{route: "/v1/rbac/policy", path: "/v1/rbac/policy", want: http.StatusForbidden},
	}
	for _, tc := range testCases {
		for name, token := range map[string]string{"delegated": delegated, "workload": workload} {
			t.Run(name+" "+tc.path, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, tc.want, f.status(t, token, tc.route, tc.path))
			})
		}
	}
}

func TestCheckWorkloadTokenAudience(t *testing.T) { //nolint:paralleltest // replaces serviceAccountTokenFile
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	original := serviceAccountTokenFile
	serviceAccountTokenFile = tokenFile
	t.Cleanup(func() { serviceAccountTokenFile = original })

	require.NoError(t, checkWorkloadTokenAudience(zap.NewNop().Sugar(), testWorkloadAudience), "no token file outside a cluster")

	own := projected(t, time.Now().Add(time.Hour), "https://kubernetes.default.svc.cluster.local", "k3s")
	require.NoError(t, os.WriteFile(tokenFile, []byte(own+"\n"), 0o600))
	require.NoError(t, checkWorkloadTokenAudience(zap.NewNop().Sugar(), testWorkloadAudience))
	require.Error(t, checkWorkloadTokenAudience(zap.NewNop().Sugar(), "k3s"), "an audience the Kubernetes API accepts")

	require.NoError(t, os.WriteFile(tokenFile, []byte("not a token"), 0o600))
	require.Error(t, checkWorkloadTokenAudience(zap.NewNop().Sugar(), testWorkloadAudience))
}

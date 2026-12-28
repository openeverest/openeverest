// everest
// Copyright (C) 2023 Percona LLC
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

// Package server contains the API server implementation.
package server

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/golang-jwt/jwt/v5"
	echojwt "github.com/labstack/echo-jwt/v4"
	"github.com/labstack/echo/v4"
	echomiddleware "github.com/labstack/echo/v4/middleware"
	"github.com/unrolled/secure"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientgo "k8s.io/client-go/kubernetes"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/config"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/oidc"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/secretdefinition"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	k8shandler "github.com/openeverest/openeverest/v2/internal/server/handlers/k8s"
	"github.com/openeverest/openeverest/v2/internal/server/handlers/preflight"
	rbachandler "github.com/openeverest/openeverest/v2/internal/server/handlers/rbac"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
	"github.com/openeverest/openeverest/v2/internal/server/inflight"
	"github.com/openeverest/openeverest/v2/internal/session"
	"github.com/openeverest/openeverest/v2/internal/tokenregistry"
	"github.com/openeverest/openeverest/v2/internal/version"
	"github.com/openeverest/openeverest/v2/public"
)

// Timeouts for the plain-HTTP and TLS listeners. WriteTimeout is deliberately left unset:
// GetDatabaseClusterComponentLogs streams a long-lived response that a server-wide write
// deadline would cut off.
const (
	httpReadHeaderTimeout = 5 * time.Second
	httpReadTimeout       = 60 * time.Second
	httpIdleTimeout       = 120 * time.Second
)

// EverestServer represents the server struct.
type EverestServer struct {
	config         *config.EverestConfig
	l              *zap.SugaredLogger
	echo           *echo.Echo
	kubeConnector  kubernetes.KubernetesConnector
	kubeStreamer   clientgo.Interface
	sessionMgr     *session.Manager
	tokenRegistry  *tokenregistry.Registry
	attemptsStore  *RateLimiterMemoryStore
	authEventSlots chan struct{}
	// ssoAttemptsStore is separate so SSO renewals neither consume nor penalize password logins.
	ssoAttemptsStore *RateLimiterMemoryStore
	// workloadAttemptsStore limits plugin workload token exchanges, apart from user logins.
	workloadAttemptsStore *RateLimiterMemoryStore
	// pluginTokens mints the delegated user tokens and workload tokens of plugins.
	pluginTokens *plugintoken.Service
	handler      handlers.Handler
	// authorizer is the replica's one Authorizer: the handler chain, the
	// plugin proxy and the event filter all check with it.
	authorizer   rbac.Authorizer
	oidcProvider *oidc.ProviderConfig
	signingKey   *rsa.PrivateKey
	// ssoTokenVerifier validates the ID tokens exchanged for Everest JWTs; nil when OIDC is not configured.
	ssoTokenVerifier *oidc.IDTokenVerifier
	// tokenBlocklist ends event streams whose access token was revoked; it is sessionMgr outside tests.
	tokenBlocklist tokenBlocklist
	// clock times the event streams, so tests can step it.
	clock clock.WithTicker
	// metrics are served by metricsServer, which is nil when disabled.
	metrics       *apiMetrics
	metricsServer *metricsServer
}

var errFailedToReadRequestBody = errors.New("failed to read request body")

func getOIDCProviderConfig(ctx context.Context, kubeClient kubernetes.KubernetesConnector) (*oidc.ProviderConfig, error) {
	settings, err := kubeClient.GetEverestSettings(ctx)
	if client.IgnoreNotFound(err) != nil {
		return nil, errors.Join(err, errors.New("failed to get Everest settings"))
	}

	if settings.OIDCConfigRaw == "" {
		return nil, nil //nolint:nilnil
	}

	oidcConfig, err := settings.OIDCConfig()
	if err != nil {
		return nil, errors.Join(err, errors.New("cannot parse OIDC raw config"))
	}

	oidcProvider, err := oidc.NewProviderConfig(ctx, oidcConfig.IssuerURL)
	if err != nil {
		return nil, errors.Join(err, errors.New("failed to create OIDC provider config"))
	}
	oidcProvider.ClientID = oidcConfig.ClientID

	return &oidcProvider, nil
}

// newSSOTokenVerifier returns nil, disabling only the SSO token exchange, when OIDC is not
// configured or its settings are invalid. Password login must keep working while an
// administrator fixes the OIDC settings.
func newSSOTokenVerifier(ctx context.Context, l *zap.SugaredLogger, provider *oidc.ProviderConfig) *oidc.IDTokenVerifier {
	if provider == nil {
		return nil
	}
	verifier, err := provider.NewIDTokenVerifier(ctx)
	if err != nil {
		l.Errorf("SSO is disabled because the OIDC settings are invalid: %v", err)
		return nil
	}
	return verifier
}

// NewEverestServer creates and configures everest API.
func NewEverestServer(ctx context.Context, c *config.EverestConfig, l *zap.SugaredLogger) (*EverestServer, error) {
	kubeConnector, err := kubernetes.NewInCluster(ctx, l, nil, c.Namespace)
	if err != nil {
		return nil, errors.Join(err, errors.New("failed creating Kubernetes client"))
	}
	signingKey, err := ensureBootstrapSecrets(ctx, kubeConnector, kubeConnector.Namespace())
	if err != nil {
		return nil, errors.Join(err, errors.New("failed ensuring API server secrets"))
	}

	kubeStreamer := clientgo.NewForConfigOrDie(kubeConnector.Config())

	if c.HTTPPort != 0 { //nolint:staticcheck // intentionally reads deprecated HTTPPort for backward compatibility
		l.Warn("HTTP_PORT is deprecated, use PORT instead")
		c.ListenPort = c.HTTPPort //nolint:staticcheck // intentionally reads deprecated HTTPPort for backward compatibility
	}

	echoServer := echo.New()
	if err := configureProxyTrust(echoServer, c.TrustedProxies); err != nil {
		return nil, err
	}
	// Pre() so it also wraps the Pre() middlewares; the bare HTTPError keeps the
	// panic text out of the response body.
	echoServer.Pre(echomiddleware.RecoverWithConfig(echomiddleware.RecoverConfig{
		LogErrorFunc: func(c echo.Context, err error, stack []byte) error {
			l.Errorw("panic recovered while serving request",
				"error", err,
				"method", c.Request().Method,
				"uri", c.Request().RequestURI,
				"stack", string(stack),
			)
			return echo.NewHTTPError(http.StatusInternalServerError)
		},
	}))
	echoServer.Use(echomiddleware.RateLimiter(echomiddleware.NewRateLimiterMemoryStore(rate.Limit(c.APIRequestsRateLimit))))
	store := newGrantRateLimiter(c.LoginRateLimit)
	ssoStore := newGrantRateLimiter(c.SSOTokenExchangeRateLimit)

	metrics := newAPIMetrics()
	// Every login verifies one hash, of its user or a dummy one; computing
	// the dummy hash now keeps its cost out of the first login.
	if _, err := password.DummyHash(); err != nil {
		return nil, fmt.Errorf("failed to compute the dummy password hash: %w", err)
	}
	hasher := password.NewLimiter(metrics.timedHasher(password.Local), c.PasswordHashConcurrency, passwordHashWait)
	sessionManagerClient, err := createSessionManagerClient(ctx, l, kubeConnector.Namespace(), hasher)
	if err != nil {
		return nil, errors.Join(err, errors.New("failed creating session manager client"))
	}
	sessMgr, err := session.New(
		ctx, l, kubeConnector.Namespace(),
		session.WithAccountManager(sessionManagerClient),
		session.WithSigningKey(signingKey),
	)
	if err != nil {
		return nil, errors.Join(err, errors.New("failed to create session manager"))
	}

	oidcProvider, err := getOIDCProviderConfig(ctx, kubeConnector)
	if err != nil {
		return nil, errors.Join(err, errors.New("failed to get OIDC provider config"))
	}

	tokenRegistry, err := tokenregistry.New(ctx, l, kubeConnector, kubeConnector.Namespace())
	if err != nil {
		return nil, errors.Join(err, errors.New("failed to create API token registry"))
	}

	revisionKey, err := sessMgr.DeriveKey(rbac.RevisionKeyInfo)
	if err != nil {
		return nil, fmt.Errorf("failed to derive the authorization revision key: %w", err)
	}
	authorizer, err := rbac.NewAuthorizerWithRefresh(ctx, kubeConnector, l, rbac.WithRevisionKey(revisionKey))
	if err != nil {
		return nil, fmt.Errorf("failed to create RBAC authorizer: %w", err)
	}

	if err := checkWorkloadTokenAudience(l, c.WorkloadTokenAudience); err != nil {
		return nil, err
	}
	pluginTokens := plugintoken.NewServiceWithKey(signingKey)

	e := &EverestServer{
		config:                c,
		l:                     l,
		echo:                  echoServer,
		kubeConnector:         kubeConnector,
		kubeStreamer:          kubeStreamer,
		sessionMgr:            sessMgr,
		tokenBlocklist:        sessMgr,
		clock:                 clock.RealClock{},
		tokenRegistry:         tokenRegistry,
		attemptsStore:         store,
		authEventSlots:        make(chan struct{}, maxConcurrentAuthEventWrites),
		ssoAttemptsStore:      ssoStore,
		authorizer:            authorizer,
		oidcProvider:          oidcProvider,
		signingKey:            signingKey,
		pluginTokens:          pluginTokens,
		workloadAttemptsStore: newGrantRateLimiter(c.WorkloadTokenExchangeRateLimit),
		ssoTokenVerifier:      newSSOTokenVerifier(ctx, l, oidcProvider),
		metrics:               metrics,
	}
	if e.metricsServer, err = newMetricsServer(c, e.metrics.handler(), kubeConnector.Config(), l); err != nil {
		return nil, err
	}
	e.echo.HTTPErrorHandler = e.errorHandlerChain()

	if err := e.setupHandlers(l, kubeConnector, c.VersionServiceURL); err != nil {
		return nil, err
	}

	if err := e.initHTTPServer(ctx); err != nil {
		return e, err
	}
	return e, err
}

// Start starts everest server.
func (e *EverestServer) Start(ctx context.Context) error {
	// Periodically prune expired API token records.
	go e.pruneExpiredTokens(ctx)
	go e.serveMetrics(ctx)

	addr := fmt.Sprintf("0.0.0.0:%d", e.config.ListenPort)
	if e.config.TLSCertsPath != "" {
		return e.startHTTPS(ctx, addr)
	}
	return e.echo.Start(addr)
}

// Shutdown gracefully stops the Everest server.
func (e *EverestServer) Shutdown(ctx context.Context) error {
	if e.metricsServer != nil {
		if err := e.metricsServer.shutdown(ctx); err != nil {
			e.l.Error(fmt.Errorf("could not shut down metrics server: %w", err))
		}
	}
	e.l.Info("Shutting down http server")
	if err := e.echo.Shutdown(ctx); err != nil {
		e.l.Error(errors.Join(err, errors.New("could not shut down http server")))
		return err
	}
	e.l.Info("http server shut down")

	return nil
}

// serveMetrics serves the metrics until the server shuts down, if enabled.
func (e *EverestServer) serveMetrics(ctx context.Context) {
	if e.metricsServer == nil {
		return
	}
	if err := e.metricsServer.serve(ctx); err != nil {
		e.l.Error(fmt.Errorf("metrics server failed: %w", err))
	}
}

// Template is an echo renderer for the embedded UI templates.
type Template struct {
	templates *template.Template
}

// Render renders the named template with the given data into w.
func (t *Template) Render(w io.Writer, name string, data any, _ echo.Context) error {
	return t.templates.ExecuteTemplate(w, name, data)
}

// initHTTPServer configures http server for the current EverestServer instance.
func (e *EverestServer) initHTTPServer(ctx context.Context) error {
	e.echo.Server.ReadHeaderTimeout = httpReadHeaderTimeout
	e.echo.Server.ReadTimeout = httpReadTimeout
	e.echo.Server.IdleTimeout = httpIdleTimeout
	return e.registerRoutes() //nolint:contextcheck // the middlewares use the per-request context by design
}

// registerRoutes registers every route the server serves, with its
// middlewares. Each must be in the requirements table
// (TestEveryRouteIsInTheRequirementsTable).
func (e *EverestServer) registerRoutes() error {
	if err := e.registerUIRoutes(); err != nil {
		return err
	}

	// Middlewares
	e.echo.Use(e.requestLoggerMiddleware())
	e.echo.Pre(echomiddleware.RemoveTrailingSlash())

	// Setup the API handlers.
	swagger, err := api.GetSpec()
	if err != nil {
		return err
	}
	basePath, err := swagger.Servers.BasePath()
	if err != nil {
		return errors.Join(err, errors.New("could not get base path"))
	}

	apiGroup := e.echo.Group(basePath)

	// Use our validation middleware to check all requests against the OpenAPI schema.
	apiGroup.Use(requestValidator(swagger))

	// Setup and use JWT middleware.
	jwtMW, err := e.jwtMiddleWare()
	if err != nil {
		return err
	}
	apiGroup.Use(jwtMW)

	blocklistMW, err := e.sessionMgr.BlocklistMiddleWare(newSkipperFunc) //nolint:contextcheck // the middleware closure uses the per-request context by design, not the server init context
	if err != nil {
		return err
	}
	apiGroup.Use(blocklistMW)

	// After authentication and the blocklist, so the token is already verified.
	apiGroup.Use(delegatedTokenMiddleware(e.l, e.pluginTokens, e.kubeConnector, basePath))

	// Every RBAC check of a request answers from the policy pinned here, and
	// every response from here on carries the caller's revision in it.
	pinPolicy := pinPolicySnapshot(e.authorizer, e.l)
	apiGroup.Use(pinPolicy)

	// After the delegated token is admitted, so the caller is known. Reviews and authorization dry runs
	// share the per-caller limit; event streams have one of their own.
	operations := newOperationIndex(swagger, basePath)
	apiGroup.Use(countDenials(e.metrics, operations))
	reviewLimiter := inflight.New(e.config.ReviewRequestsInFlightPerUser)
	apiGroup.Use(limitInFlightPerCaller(reviewLimiter, operations, []string{reviewOperation}, e.metrics))
	eventStreamLimiter := inflight.New(e.config.EventStreamsPerUser)
	apiGroup.Use(limitEventStreamsPerCaller(eventStreamLimiter, operations, e.metrics))

	// After authentication, so an unauthenticated request gets 401 whatever its dryRun parameter.
	apiGroup.Use(dryRun(swagger, basePath)) //nolint:contextcheck // the middleware uses the per-request context by design

	apiGroup.Use(e.checkOperatorUpgradeState)
	apiGroup.Use(kubernetesWarnings)
	api.RegisterHandlers(apiGroup, e)

	// Setup plugin proxy routes (outside OpenAPI validation).
	pp := &pluginProxy{kubeConnector: e.kubeConnector, authorizer: e.authorizer, tokens: e.pluginTokens}
	registerPluginProxyRoutes(e.echo, pp, jwtMW, blocklistMW, pinPolicy) //nolint:contextcheck // the handlers use the per-request context by design

	return nil
}

// registerUIRoutes registers the routes serving the UI: its index and its
// static files.
func (e *EverestServer) registerUIRoutes() error {
	// Serve the index.html file.
	indexFS := echo.MustSubFS(public.Index, "dist")
	e.echo.Renderer = &Template{
		templates: template.Must(template.ParseFS(indexFS, "index.html")),
	}
	e.echo.GET(
		"/*", func(c echo.Context) error {
			// Embed the CSP nonce into the template. This nonce was auto-generated
			// for this request and stored in the context by the secure middleware.
			// See the securityHeaders middleware for more information.
			return c.Render(
				http.StatusOK, "index.html",
				map[string]any{
					"CSPNonce": secure.CSPNonce(c.Request().Context()),
					// Published so the UI can enforce a plugin's
					// spec.compatibleHostVersions at load time.
					"EverestVersion": version.Version,
				},
			)
		}, e.securityHeaders(),
	)

	// Serve static files.
	fsys, err := fs.Sub(public.Static, "dist")
	if err != nil {
		return errors.Join(err, errors.New("error reading filesystem"))
	}
	staticFilesHandler := http.FileServer(http.FS(fsys))
	e.echo.GET("/static/*", echo.WrapHandler(staticFilesHandler), e.securityHeaders())
	return nil
}

// requestLoggerMiddleware returns a middleware that logs each request,
// preserving the fields previously emitted by echo's default Logger middleware.
func (e *EverestServer) requestLoggerMiddleware() echo.MiddlewareFunc {
	return echomiddleware.RequestLoggerWithConfig(echomiddleware.RequestLoggerConfig{
		Skipper: func(c echo.Context) bool {
			return c.Request().RequestURI == "/healthz"
		},
		LogRequestID:     true,
		LogRemoteIP:      true,
		LogHost:          true,
		LogMethod:        true,
		LogURI:           true,
		LogUserAgent:     true,
		LogStatus:        true,
		LogError:         true,
		LogLatency:       true,
		LogContentLength: true,
		LogResponseSize:  true,
		LogValuesFunc: func(_ echo.Context, v echomiddleware.RequestLoggerValues) error {
			e.l.Infow(
				"request",
				"id", v.RequestID,
				"remote_ip", v.RemoteIP,
				"host", v.Host,
				"method", v.Method,
				"uri", v.URI,
				"user_agent", v.UserAgent,
				"status", v.Status,
				"error", v.Error,
				"latency", v.Latency.Nanoseconds(),
				"latency_human", v.Latency.String(),
				"bytes_in", v.ContentLength,
				"bytes_out", v.ResponseSize,
			)
			return nil
		},
	})
}

func (e *EverestServer) setupHandlers(
	log *zap.SugaredLogger,
	kubeConnector kubernetes.KubernetesConnector,
	vsURL string,
) error {
	k8sH := k8shandler.New(log, kubeConnector, vsURL)
	valH := valhandler.New(log, kubeConnector)
	rbacH := rbachandler.New(log, e.authorizer)
	// RBAC runs first: the validation handler dials request-supplied endpoints with request-supplied credentials.
	// The preflight handler right after it ends an authorization dry run (dryRun=Authorization) once RBAC
	// has authorized the write, so nothing after it runs.
	e.setHandlers(rbacH, preflight.New(), valH, k8sH)
	return nil
}

func (e *EverestServer) setHandlers(hs ...handlers.Handler) {
	e.handler = newHandlerChain(hs...)
}

// newHandlerChain chains the handlers in the order they are provided.
func newHandlerChain(hs ...handlers.Handler) handlers.Handler { //nolint:ireturn
	if len(hs) == 0 {
		panic("expected at least one handler")
	}
	if len(hs) == 1 {
		return hs[0]
	}
	for i := range len(hs) - 1 {
		hs[i].SetNext(hs[i+1])
	}
	return hs[0]
}

// everestJWTKeyFunc accepts only Everest-signed JWTs. Tokens issued by the OIDC provider are
// never accepted as API credentials: they must be exchanged first (see handleTokenExchangeGrant),
// which checks that the provider issued them to the Everest client.
func (e *EverestServer) everestJWTKeyFunc(token *jwt.Token) (any, error) {
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, errors.New("failed to get claims from token")
	}
	issuer, err := claims.GetIssuer()
	if err != nil {
		return nil, errors.Join(err, errors.New("failed to get issuer from claims"))
	}
	if issuer != session.SessionManagerClaimsIssuer {
		return nil, fmt.Errorf("tokens issued by %q are not accepted", issuer)
	}
	return e.sessionMgr.KeyFunc()(token)
}

func (e *EverestServer) jwtMiddleWare() (echo.MiddlewareFunc, error) {
	skipper, err := newSkipperFunc()
	if err != nil {
		return nil, err
	}

	tokenLookup := "header:Authorization:Bearer "
	return echojwt.WithConfig(echojwt.Config{
		Skipper:        skipper,
		TokenLookup:    tokenLookup,
		ParseTokenFunc: parseAccessToken(e.everestJWTKeyFunc),
		ContextKey:     common.UserCtxKey,
		SuccessHandler: func(c echo.Context) {
			// The user key exists only in the echo.Context object.
			// We will copy it to the context.Context as well.
			ctx := c.Request().Context()
			newCtx := context.WithValue(ctx, common.UserCtxKey, c.Get(common.UserCtxKey)) //nolint:staticcheck // common.UserCtxKey is a shared string key read via ctx.Value in internal/common (out of scope); changing its type requires coordinated changes
			newReq := c.Request().WithContext(newCtx)
			c.SetRequest(newReq)
		},
	}), nil
}

// parseAccessToken returns the JWT middleware's token parser. It replaces
// echojwt's default parser, which accepts tokens without an expiry and, with a
// custom KeyFunc, any signing method.
func parseAccessToken(keyFunc jwt.Keyfunc) func(echo.Context, string) (any, error) {
	return func(_ echo.Context, auth string) (any, error) {
		token, err := session.ParseAccessToken(auth, keyFunc)
		if err != nil {
			return nil, &echojwt.TokenError{Token: token, Err: err}
		}
		if !token.Valid {
			return nil, &echojwt.TokenError{Token: token, Err: errors.New("invalid token")}
		}
		return token, nil
	}
}

func newSkipperFunc() (echomiddleware.Skipper, error) {
	swagger, err := api.GetSpec()
	if err != nil {
		return nil, err
	}

	// list of API paths to exclude from security checks.
	// Each item is a string in the format of "<method> <path>"
	// For example: ["GET /v1/settings"]
	excluded := []string{}

	for path, pathItem := range swagger.Paths.Map() {
		for method, operation := range pathItem.Operations() {
			// Check if we have explicitly specified that we don't want any security here?
			if operation.Security != nil && len(*operation.Security) == 0 {
				for _, srv := range swagger.Servers {
					excluded = append(excluded, fmt.Sprintf("%s %s", method, srv.URL+path))
				}
			}
		}
	}

	return func(c echo.Context) bool {
		target := c.Request().Method + " " + c.Path()
		return slices.Contains(excluded, target)
	}, nil
}

func (e *EverestServer) startHTTPS(ctx context.Context, addr string) error {
	// The certwatcher will watch the certificate and key files
	// and reload the certificate if they change.
	watcher, err := certwatcher.New(
		path.Join(e.config.TLSCertsPath, "tls.crt"),
		path.Join(e.config.TLSCertsPath, "tls.key"),
	)
	if err != nil {
		return fmt.Errorf("failed to create cert watcher: %w", err)
	}

	// blocking operation, run in background.
	go func() {
		if err := watcher.Start(ctx); err != nil {
			e.l.Error(errors.Join(err, errors.New("failed to start cert watcher")))
		}
	}()

	e.echo.TLSServer = e.newTLSServer(addr, watcher)
	return e.echo.StartServer(e.echo.TLSServer)
}

func (e *EverestServer) newTLSServer(addr string, watcher *certwatcher.CertWatcher) *http.Server {
	return &http.Server{
		Addr:              addr,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		IdleTimeout:       httpIdleTimeout,
		TLSConfig: &tls.Config{
			// server periodically calls GetCertificate and reloads the certificate.
			GetCertificate: watcher.GetCertificate,
		},
	}
}

// pruneExpiredTokens periodically removes expired records from the API token registry.
func (e *EverestServer) pruneExpiredTokens(ctx context.Context) {
	const pruneInterval = time.Hour
	ticker := time.NewTicker(pruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := e.tokenRegistry.PruneExpired(ctx); err != nil && ctx.Err() == nil {
				e.l.Errorf("failed to prune expired API tokens: %v", err)
			}
		}
	}
}

func (e *EverestServer) getBodyFromContext(ctx echo.Context, into any) error {
	// GetBody creates a copy of the body to avoid "spoiling" the request before proxying
	reader, err := ctx.Request().GetBody()
	if err != nil {
		return err
	}

	decoder := json.NewDecoder(reader)
	if err := decoder.Decode(into); err != nil {
		return errors.Join(err, errors.New("could not decode body"))
	}
	return nil
}

func newGrantRateLimiter(limit int) *RateLimiterMemoryStore {
	return NewRateLimiterMemoryStoreWithConfig(RateLimiterMemoryStoreConfig{
		Rate: rate.Limit(limit),
	})
}

func (e *EverestServer) errorHandlerChain() echo.HTTPErrorHandler {
	h := e.echo.DefaultHTTPErrorHandler
	h = everestErrorHandler(h)
	return h
}

func everestErrorHandler(next echo.HTTPErrorHandler) echo.HTTPErrorHandler {
	return func(err error, c echo.Context) {
		echoErrTarget := &echo.HTTPError{}
		inUseMessage, inUse := inUseDenialMessage(err)
		notWritable, managedElsewhere := secretManagedElsewhere(err)
		switch {
		case errors.As(err, &echoErrTarget):
		case inUse:
			err = &echo.HTTPError{
				Code:    http.StatusConflict,
				Message: apiErrorBody{Message: inUseMessage, Reason: reasonInUse},
			}
		case managedElsewhere:
			err = &echo.HTTPError{
				Code:    http.StatusConflict,
				Message: notWritable,
			}
		case k8serrors.IsNotFound(err):
			statusError := &k8serrors.StatusError{}
			if errors.As(err, &statusError) {
				err = &echo.HTTPError{
					Code:    int(statusError.Status().Code),
					Message: trimWebhookErrorText(statusError.Status().Message),
				}
			}
		case k8serrors.IsForbidden(err):
			statusError := &k8serrors.StatusError{}
			if errors.As(err, &statusError) {
				err = &echo.HTTPError{
					Code:    int(statusError.Status().Code),
					Message: trimStrictDecodingError(trimWebhookErrorText(statusError.Status().Message)),
				}
			}
		case k8serrors.IsInvalid(err):
			statusError := &k8serrors.StatusError{}
			if errors.As(err, &statusError) {
				err = &echo.HTTPError{
					Code: int(statusError.Status().Code),
					Message: apiErrorBody{
						Message: trimStrictDecodingError(trimWebhookErrorText(statusError.Status().Message)),
						Reason:  string(metav1.StatusReasonInvalid),
						Causes:  invalidCauses(statusError.Status().Details),
					},
				}
			}
		case k8serrors.IsAlreadyExists(err):
			var message string

			statusError := &k8serrors.StatusError{}
			if errors.As(err, &statusError) {
				message = trimWebhookErrorText(statusError.Status().Message)
			}

			err = &echo.HTTPError{
				Code: http.StatusConflict,
				Message: apiErrorBody{
					Message: message,
					Reason:  string(metav1.StatusReasonAlreadyExists),
					Field:   "metadata.name",
				},
			}
		case k8serrors.IsConflict(err):
			var message string

			statusError := &k8serrors.StatusError{}
			if errors.As(err, &statusError) {
				message = trimWebhookErrorText(statusError.Status().Message)
			}

			err = &echo.HTTPError{
				Code: http.StatusConflict,
				Message: apiErrorBody{
					Message: message,
					Reason:  string(metav1.StatusReasonConflict),
					Field:   conflictField(message),
				},
			}
		case errors.Is(err, rbachandler.ErrInsufficientPermissions):
			message, causes := rbachandler.Denial(err)
			err = &echo.HTTPError{
				Code: http.StatusForbidden,
				Message: apiErrorBody{
					Message: message,
					Reason:  string(metav1.StatusReasonForbidden),
					Causes:  causes,
				},
			}
		case errors.Is(err, valhandler.ErrInvalidRequest),
			errors.Is(err, k8shandler.ErrInvalidRequest),
			errors.Is(err, errFailedToReadRequestBody):
			err = &echo.HTTPError{
				Code:    http.StatusBadRequest,
				Message: err.Error(),
			}
		case errors.Is(err, k8shandler.ErrNotFound):
			err = &echo.HTTPError{
				Code:    http.StatusNotFound,
				Message: err.Error(),
			}
		default:
			err = &echo.HTTPError{
				Code:    http.StatusInternalServerError,
				Message: err.Error(),
			}
		}
		next(err, c)
	}
}

// apiErrorBody exposes `reason` and the offending `field` beyond the free
// form `message`, so clients can map a failure to a specific input instead
// of only showing a generic notification.
type apiErrorBody struct {
	Message string           `json:"message"`
	Reason  string           `json:"reason,omitempty"`
	Field   string           `json:"field,omitempty"`
	Causes  []handlers.Cause `json:"causes,omitempty"`
}

func invalidCauses(details *metav1.StatusDetails) []handlers.Cause {
	if details == nil {
		return nil
	}
	causes := make([]handlers.Cause, 0, len(details.Causes))
	for _, c := range details.Causes {
		causes = append(causes, handlers.Cause{
			Reason:  string(c.Type),
			Message: trimStrictDecodingError(c.Message),
			Field:   c.Field,
		})
	}
	return causes
}

// conflictField maps a Kubernetes Conflict message to the object field whose
// precondition was violated.
func conflictField(message string) string {
	switch {
	// https://github.com/kubernetes/kubernetes/blob/master/staging/src/k8s.io/apiserver/pkg/registry/rest/delete.go#L86
	case strings.Contains(message, "UID"):
		return "metadata.uid"

		// https://github.com/kubernetes/kubernetes/blob/master/staging/src/k8s.io/apiserver/pkg/registry/generic/registry/store.go#L277
	case strings.Contains(message, "the object has been modified"),
		// https://github.com/kubernetes/kubernetes/blob/master/staging/src/k8s.io/apiserver/pkg/registry/rest/delete.go#L89
		strings.Contains(message, "ResourceVersion"):
		return "metadata.resourceVersion"

	default:
		return ""
	}
}

// trimStrictDecodingError drops the API server's dump of the whole submitted
// object, managedFields included, which buries the fields it is rejecting.
func trimStrictDecodingError(fullText string) string {
	const marker = "strict decoding error: "
	if _, named, found := strings.Cut(fullText, marker); found {
		return marker + named
	}
	return fullText
}

// admissionDenial matches what the API server writes before the message of
// an admission webhook or ValidatingAdmissionPolicy that denied a request,
// including the resource and name it puts first when the denial is Forbidden.
var admissionDenial = regexp.MustCompile(
	`^(?:\S+ "[^"]*" is forbidden: )?(?:admission webhook "[^"]*" denied the request|ValidatingAdmissionPolicy '[^']*'(?: with binding '[^']*')? denied request): `,
)

// trimWebhookErrorText keeps only the message an admission webhook or policy
// gave for denying a request.
func trimWebhookErrorText(fullText string) string {
	return admissionDenial.ReplaceAllString(fullText, "")
}

// reasonInUse is the reason of the 409 answering a deletion refused because
// the object is still in use.
const reasonInUse = "InUse"

// inUsePolicy matches the name of a ValidatingAdmissionPolicy that refuses
// deleting an object still in use: <resource>-in-use.<group>, whatever
// prefix kustomize's namePrefix adds.
var inUsePolicy = regexp.MustCompile(`ValidatingAdmissionPolicy '[^']*-in-use\.[^']*openeverest\.io'`)

// inUseDenialMessage reports whether err is the denial of an in-use policy
// and returns its message. A policy can only deny as Forbidden, which the
// API also answers when the caller lacks a permission; an object in use is a
// conflict with its current state the caller can resolve, hence a 409.
func inUseDenialMessage(err error) (string, bool) {
	statusError := &k8serrors.StatusError{}
	if !errors.As(err, &statusError) || statusError.ErrStatus.Reason != metav1.StatusReasonForbidden ||
		!inUsePolicy.MatchString(statusError.ErrStatus.Message) {
		return "", false
	}
	return trimWebhookErrorText(statusError.ErrStatus.Message), true
}

const (
	// reasonManagedByController is the reason of the 409 answering a change
	// to a Secret that a controller owns.
	reasonManagedByController = "ManagedByController"
	// reasonManagedOutside is the reason of the 409 answering a change to a
	// Secret that was not created through the API.
	reasonManagedOutside = "ManagedOutside"
)

// secretManagedElsewhere reports whether err refuses a write to a Secret
// that something other than the API manages, and returns the body answering
// it. Like a stale resourceVersion, it is a conflict with the Secret's
// current state, so it is a 409; the reason tells them apart.
func secretManagedElsewhere(err error) (apiErrorBody, bool) {
	var byController *secretdefinition.ManagedByControllerError
	switch {
	case errors.As(err, &byController):
		return apiErrorBody{Message: err.Error(), Reason: reasonManagedByController}, true
	case errors.Is(err, secretdefinition.ErrManagedOutside):
		return apiErrorBody{Message: err.Error(), Reason: reasonManagedOutside}, true
	default:
		return apiErrorBody{}, false
	}
}

// createSessionManagerClient creates a k8s client for a session manager,
// hashing passwords with hasher.
func createSessionManagerClient(ctx context.Context, l *zap.SugaredLogger, namespace string, hasher password.Hasher) (accounts.Interface, error) {
	sessionMgrClientCacheOptions := session.ClientCacheOptions(namespace)
	sessionMgrClient, err := kubernetes.NewInCluster(ctx, l, sessionMgrClientCacheOptions, namespace)
	if err != nil {
		return nil, err
	}
	return sessionMgrClient.AccountsWithHasher(hasher), nil
}
